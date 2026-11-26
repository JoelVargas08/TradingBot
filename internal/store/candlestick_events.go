package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"tradingview-bot/internal/candlestickpatterns"
)

const candlestickSchema = `
CREATE TABLE IF NOT EXISTS candlestick_detections (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	detection_key TEXT NOT NULL UNIQUE,
	signal_key    TEXT NOT NULL DEFAULT '',
	strategy_id   TEXT NOT NULL,
	pattern_id    TEXT NOT NULL,
	direction     TEXT NOT NULL,
	symbol        TEXT NOT NULL,
	timeframe     TEXT NOT NULL,
	bar_ts        INTEGER NOT NULL,
	o             REAL NOT NULL,
	h             REAL NOT NULL,
	l             REAL NOT NULL,
	c             REAL NOT NULL,
	params_json   TEXT NOT NULL DEFAULT '{}',
	detected_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cp_detections_bar ON candlestick_detections(strategy_id, symbol, timeframe, bar_ts DESC);
CREATE INDEX IF NOT EXISTS idx_cp_detections_pattern ON candlestick_detections(pattern_id, bar_ts DESC);

CREATE TABLE IF NOT EXISTS candlestick_signals (
	signal_key    TEXT PRIMARY KEY,
	detection_key TEXT NOT NULL DEFAULT '',
	strategy_id   TEXT NOT NULL,
	pattern_id    TEXT NOT NULL,
	direction     TEXT NOT NULL,
	symbol        TEXT NOT NULL,
	timeframe     TEXT NOT NULL,
	bar_ts        INTEGER NOT NULL,
	status        TEXT NOT NULL,
	reason        TEXT NOT NULL DEFAULT '',
	stop_loss     REAL NOT NULL DEFAULT 0,
	take_profit   REAL NOT NULL DEFAULT 0,
	version       TEXT NOT NULL DEFAULT '',
	execution_status TEXT NOT NULL DEFAULT 'pending',
	execution_reason TEXT NOT NULL DEFAULT '',
	position_id   INTEGER NOT NULL DEFAULT 0,
	executed_at   INTEGER NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cp_signals_status ON candlestick_signals(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_cp_signals_pattern ON candlestick_signals(pattern_id, created_at DESC);

CREATE TABLE IF NOT EXISTS candlestick_position_links (
	position_id   INTEGER PRIMARY KEY,
	signal_key    TEXT NOT NULL,
	detection_key TEXT NOT NULL DEFAULT '',
	entry_price   REAL NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cp_links_signal ON candlestick_position_links(signal_key);
`

func migrateCandlestick(db *sql.DB) error {
	if _, err := db.Exec(candlestickSchema); err != nil {
		return fmt.Errorf("migrando persistencia candlestick: %w", err)
	}
	for _, stmt := range []string{
		"ALTER TABLE candlestick_signals ADD COLUMN execution_status TEXT NOT NULL DEFAULT 'pending'",
		"ALTER TABLE candlestick_signals ADD COLUMN execution_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE candlestick_signals ADD COLUMN position_id INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE candlestick_signals ADD COLUMN executed_at INTEGER NOT NULL DEFAULT 0",
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("migrando ejecución candlestick: %w", err)
		}
	}
	return nil
}

func (s *Store) RecordCandlestickExecution(ctx context.Context, signalKey, status, reason string, positionID int64) error {
	if signalKey == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE candlestick_signals
		SET execution_status = ?, execution_reason = ?, position_id = ?, executed_at = ?
		WHERE signal_key = ?`, status, reason, positionID, time.Now().UTC().UnixMilli(), signalKey)
	if err != nil {
		return fmt.Errorf("registrando ejecución candlestick: %w", err)
	}
	return nil
}

func (s *Store) RecordDetection(ctx context.Context, symbol, timeframe string, result candlestickpatterns.Result, signalKey, status, reason string) error {
	if len(result.Detections) == 0 {
		return nil
	}
	now := time.Now().UTC().UnixMilli()
	detectionKey := ""
	if result.Chosen != nil {
		detectionKey = result.Chosen.Key()
	}
	if signalKey == "" && result.Chosen != nil {
		signalKey = "rejected|" + detectionKey
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciando transacción candlestick: %w", err)
	}
	defer tx.Rollback()
	for _, detection := range result.Detections {
		params, err := json.Marshal(detection.Params)
		if err != nil {
			return fmt.Errorf("serializando parámetros candlestick: %w", err)
		}
		key := detection.Key()
		keySignal := ""
		if key == detectionKey {
			keySignal = signalKey
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO candlestick_detections
				(detection_key, signal_key, strategy_id, pattern_id, direction, symbol, timeframe,
				 bar_ts, o, h, l, c, params_json, detected_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			key, keySignal, candlestickpatterns.StrategyID, string(detection.ID), string(detection.Direction),
			symbol, timeframe, detection.BarTS.UnixMilli(), detection.OHLC.Open, detection.OHLC.High,
			detection.OHLC.Low, detection.OHLC.Close, string(params), now); err != nil {
			return fmt.Errorf("insertando detección candlestick: %w", err)
		}
	}
	if result.Chosen != nil {
		stop, target := 0.0, 0.0
		if result.Risk != nil {
			stop, target = result.Risk.StopLoss, result.Risk.TakeProfit
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO candlestick_signals
				(signal_key, detection_key, strategy_id, pattern_id, direction, symbol, timeframe,
				 bar_ts, status, reason, stop_loss, take_profit, version, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			signalKey, detectionKey, candlestickpatterns.StrategyID, string(result.Chosen.ID),
			string(result.Chosen.Direction), symbol, timeframe, result.Chosen.BarTS.UnixMilli(),
			status, reason, stop, target, result.Version, now); err != nil {
			return fmt.Errorf("insertando señal candlestick: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("confirmando auditoría candlestick: %w", err)
	}
	return nil
}

func (s *Store) LinkCandlestickPosition(ctx context.Context, positionID int64, signalKey, detectionKey string, entryPrice float64) error {
	if positionID <= 0 || signalKey == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO candlestick_position_links
			(position_id, signal_key, detection_key, entry_price, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		positionID, signalKey, detectionKey, entryPrice, time.Now().UTC().UnixMilli())
	if err != nil {
		return fmt.Errorf("vinculando posición candlestick: %w", err)
	}
	return nil
}

type CandlestickDetectionRow struct {
	ID           int64
	DetectionKey string
	SignalKey    string
	PatternID    string
	Direction    string
	Symbol       string
	Timeframe    string
	BarTS        time.Time
	Open         float64
	High         float64
	Low          float64
	Close        float64
	Params       string
	DetectedAt   time.Time
}

func scanCandlestickDetection(rows *sql.Rows) (CandlestickDetectionRow, error) {
	var row CandlestickDetectionRow
	var barTS, detectedAt int64
	if err := rows.Scan(&row.ID, &row.DetectionKey, &row.SignalKey, &row.PatternID, &row.Direction,
		&row.Symbol, &row.Timeframe, &barTS, &row.Open, &row.High, &row.Low, &row.Close,
		&row.Params, &detectedAt); err != nil {
		return row, err
	}
	row.BarTS = time.UnixMilli(barTS)
	row.DetectedAt = time.UnixMilli(detectedAt)
	return row, nil
}

func (s *Store) RecentCandlestickDetections(ctx context.Context, limit int) ([]CandlestickDetectionRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, detection_key, signal_key, pattern_id, direction, symbol, timeframe,
		       bar_ts, o, h, l, c, params_json, detected_at
		FROM candlestick_detections ORDER BY bar_ts DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("consultando detecciones candlestick: %w", err)
	}
	defer rows.Close()
	var out []CandlestickDetectionRow
	for rows.Next() {
		row, err := scanCandlestickDetection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type CandlestickSignalRow struct {
	SignalKey       string
	DetectionKey    string
	PatternID       string
	Direction       string
	Symbol          string
	Timeframe       string
	BarTS           time.Time
	Status          string
	Reason          string
	StopLoss        float64
	TakeProfit      float64
	Version         string
	ExecutionStatus string
	ExecutionReason string
	PositionID      int64
	ExecutedAt      time.Time
	CreatedAt       time.Time
}

func scanCandlestickSignal(rows *sql.Rows) (CandlestickSignalRow, error) {
	var row CandlestickSignalRow
	var barTS, createdAt, executedAt int64
	if err := rows.Scan(&row.SignalKey, &row.DetectionKey, &row.PatternID, &row.Direction,
		&row.Symbol, &row.Timeframe, &barTS, &row.Status, &row.Reason, &row.StopLoss,
		&row.TakeProfit, &row.Version, &row.ExecutionStatus, &row.ExecutionReason,
		&row.PositionID, &executedAt, &createdAt); err != nil {
		return row, err
	}
	row.BarTS = time.UnixMilli(barTS)
	row.ExecutedAt = time.UnixMilli(executedAt)
	row.CreatedAt = time.UnixMilli(createdAt)
	return row, nil
}

func (s *Store) RecentCandlestickSignals(ctx context.Context, limit int) ([]CandlestickSignalRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT signal_key, detection_key, pattern_id, direction, symbol, timeframe, bar_ts,
		       status, reason, stop_loss, take_profit, version,
		       execution_status, execution_reason, position_id, executed_at, created_at
		FROM candlestick_signals ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("consultando señales candlestick: %w", err)
	}
	defer rows.Close()
	var out []CandlestickSignalRow
	for rows.Next() {
		row, err := scanCandlestickSignal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) CandlestickRejections(ctx context.Context, limit int) ([]CandlestickSignalRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT signal_key, detection_key, pattern_id, direction, symbol, timeframe, bar_ts,
		       status, reason, stop_loss, take_profit, version,
		       execution_status, execution_reason, position_id, executed_at, created_at
		FROM candlestick_signals WHERE status = 'rejected' ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("consultando rechazos candlestick: %w", err)
	}
	defer rows.Close()
	var out []CandlestickSignalRow
	for rows.Next() {
		row, err := scanCandlestickSignal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type CandlestickTradeRow struct {
	PositionID int64
	SignalKey  string
	PatternID  string
	Symbol     string
	Timeframe  string
	Side       string
	Status     string
	EntryTS    time.Time
	ExitTS     time.Time
	EntryPrice float64
	ExitPrice  float64
	StopLoss   float64
	TakeProfit float64
	ExitReason string
	Fees       float64
	Slippage   float64
	NetPnL     float64
}

func (s *Store) CandlestickTrades(ctx context.Context, limit int) ([]CandlestickTradeRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.position_id, l.signal_key, s.pattern_id, p.symbol, p.timeframe, p.side, p.status,
		       p.entry_ts, COALESCE(p.exit_ts, 0), p.entry_price, COALESCE(p.exit_price, 0),
		       COALESCE(p.stop_loss, 0), COALESCE(p.take_profit, 0), COALESCE(p.exit_reason, ''),
		       COALESCE(p.entry_fee + p.exit_fee, 0), COALESCE(p.slippage_entry + p.slippage_exit, 0),
		       COALESCE(p.net_pnl, 0)
		FROM candlestick_position_links l
		JOIN positions p ON p.id = l.position_id
		LEFT JOIN candlestick_signals s ON s.signal_key = l.signal_key
		ORDER BY p.entry_ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("consultando operaciones candlestick: %w", err)
	}
	defer rows.Close()
	var out []CandlestickTradeRow
	for rows.Next() {
		var row CandlestickTradeRow
		var entryTS, exitTS int64
		if err := rows.Scan(&row.PositionID, &row.SignalKey, &row.PatternID, &row.Symbol, &row.Timeframe,
			&row.Side, &row.Status, &entryTS, &exitTS, &row.EntryPrice, &row.ExitPrice,
			&row.StopLoss, &row.TakeProfit, &row.ExitReason, &row.Fees, &row.Slippage, &row.NetPnL); err != nil {
			return nil, err
		}
		row.EntryTS = time.UnixMilli(entryTS)
		if exitTS > 0 {
			row.ExitTS = time.UnixMilli(exitTS)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type CandlestickStats struct {
	Detections   int
	Accepted     int
	Rejected     int
	Trades       int
	Wins         int
	Losses       int
	WinRate      float64
	ProfitFactor float64
	NetPnL       float64
	GrossProfit  float64
	GrossLoss    float64
	AvgWin       float64
	AvgLoss      float64
	DurationMin  float64
}

func (s *Store) CandlestickStats(ctx context.Context) (CandlestickStats, error) {
	var stats CandlestickStats
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM candlestick_detections),
			(SELECT COUNT(*) FROM candlestick_signals WHERE status = 'accepted'),
			(SELECT COUNT(*) FROM candlestick_signals WHERE status = 'rejected'),
			COUNT(*),
			COALESCE(SUM(CASE WHEN p.net_pnl > 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN p.net_pnl <= 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(p.net_pnl), 0),
			COALESCE(SUM(CASE WHEN p.net_pnl > 0 THEN p.net_pnl ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN p.net_pnl < 0 THEN -p.net_pnl ELSE 0 END), 0),
			COALESCE(AVG(CASE WHEN p.net_pnl > 0 THEN p.net_pnl END), 0),
			COALESCE(AVG(CASE WHEN p.net_pnl < 0 THEN p.net_pnl END), 0),
			COALESCE(AVG((p.exit_ts - p.entry_ts) / 60000.0), 0)
		FROM candlestick_position_links l
		JOIN positions p ON p.id = l.position_id
		WHERE p.status = 'closed'`).Scan(&stats.Detections, &stats.Accepted, &stats.Rejected,
		&stats.Trades, &stats.Wins, &stats.Losses, &stats.NetPnL, &stats.GrossProfit,
		&stats.GrossLoss, &stats.AvgWin, &stats.AvgLoss, &stats.DurationMin)
	if err != nil {
		return stats, fmt.Errorf("consultando estadísticas candlestick: %w", err)
	}
	if stats.Trades > 0 {
		stats.WinRate = float64(stats.Wins) / float64(stats.Trades) * 100
	}
	if stats.GrossLoss > 0 {
		stats.ProfitFactor = stats.GrossProfit / stats.GrossLoss
	}
	return stats, nil
}

type CandlestickPatternStat struct {
	PatternID  string
	Detections int
	Accepted   int
	Rejected   int
	Trades     int
	Wins       int
	NetPnL     float64
}

func (s *Store) CandlestickPatternStats(ctx context.Context) ([]CandlestickPatternStat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.pattern_id,
		       COUNT(DISTINCT d.id),
		       COALESCE(SUM(CASE WHEN s.status = 'accepted' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN s.status = 'rejected' THEN 1 ELSE 0 END), 0),
		       COUNT(p.id),
		       COALESCE(SUM(CASE WHEN p.net_pnl > 0 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(p.net_pnl), 0)
		FROM candlestick_detections d
		LEFT JOIN candlestick_signals s ON s.signal_key = d.signal_key
		LEFT JOIN candlestick_position_links l ON l.signal_key = s.signal_key
		LEFT JOIN positions p ON p.id = l.position_id AND p.status = 'closed'
		GROUP BY d.pattern_id ORDER BY d.pattern_id`)
	if err != nil {
		return nil, fmt.Errorf("consultando estadísticas por patrón: %w", err)
	}
	defer rows.Close()
	var out []CandlestickPatternStat
	for rows.Next() {
		var stat CandlestickPatternStat
		if err := rows.Scan(&stat.PatternID, &stat.Detections, &stat.Accepted, &stat.Rejected,
			&stat.Trades, &stat.Wins, &stat.NetPnL); err != nil {
			return nil, err
		}
		out = append(out, stat)
	}
	return out, rows.Err()
}
