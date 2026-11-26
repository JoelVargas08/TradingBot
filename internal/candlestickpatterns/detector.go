package candlestickpatterns

import (
	"fmt"
	"time"

	"tradingview-bot/internal/domain"
)

type Conflict struct {
	Winner          PatternID
	Loser           PatternID
	WinnerDirection domain.Direction
	LoserDirection  domain.Direction
}

type Result struct {
	Detections      []Detection
	Chosen          *Detection
	Conflicts       []Conflict
	Risk            *RiskPlan
	RejectionReason string
	Version         string
	Bars            int
}

type Detector struct {
	cfg Config
}

func New(cfg Config) (*Detector, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Detector{cfg: cfg}, nil
}

func Default() *Detector {
	detector, err := New(DefaultConfig())
	if err != nil {
		panic(err)
	}
	return detector
}

func (d *Detector) Config() Config {
	return d.cfg
}

func (d *Detector) Evaluate(candles []domain.Kline) (Result, error) {
	result := Result{Version: d.cfg.Version, Bars: len(candles)}
	if len(candles) == 0 {
		result.RejectionReason = "insufficient_data"
		return result, nil
	}
	if lookback := d.cfg.LookbackBars; lookback > 0 && len(candles) > lookback {
		candles = candles[len(candles)-lookback:]
	}
	result.Bars = len(candles)
	idx := len(candles) - 1
	if !candles[idx].Closed {
		result.RejectionReason = "candle_not_closed"
		return result, nil
	}
	bar := candles[idx]
	for _, id := range d.cfg.OrderedPatternIDs() {
		matched, detectionParams := detectPattern(id, idx, candles, d.cfg)
		if !matched {
			continue
		}
		direction := d.cfg.DirectionFor(id, baseDirection(id))
		if detectionParams == nil {
			detectionParams = map[string]float64{}
		}
		detection := Detection{
			ID: id, Direction: direction, BarTS: bar.Start,
			OHLC:   OHLC{Open: bar.Open, High: bar.High, Low: bar.Low, Close: bar.Close},
			Params: detectionParams,
		}
		result.Detections = append(result.Detections, detection)
	}
	if len(result.Detections) == 0 {
		result.RejectionReason = "no_pattern_detected"
		return result, nil
	}
	winner := result.Detections[0]
	result.Chosen = &winner
	for _, other := range result.Detections[1:] {
		result.Conflicts = append(result.Conflicts, Conflict{
			Winner: winner.ID, Loser: other.ID,
			WinnerDirection: winner.Direction, LoserDirection: other.Direction,
		})
	}
	plan, ok, reason := BuildRiskPlan(d.cfg, winner, candles, idx)
	if !ok {
		result.RejectionReason = reason
		return result, nil
	}
	result.Chosen.Params = winner.Params
	result.Risk = &plan
	return result, nil
}

func baseDirection(id PatternID) domain.Direction {
	switch id {
	case DragonflyDoji, BullishHarami, Hammer, BullishKicker, ThreeInsideUp,
		ThreeWhiteSoldiers, ThreeOutsideUp, PiercingLine, BullishAbandonedBaby, MorningStar:
		return domain.DirectionBuy
	default:
		return domain.DirectionSell
	}
}

func (r Result) ToSignalEvent(symbol, timeframe string, now time.Time) (domain.SignalEvent, bool) {
	if r.Chosen == nil || r.Risk == nil || r.RejectionReason != "" {
		return domain.SignalEvent{}, false
	}
	patterns := make([]string, 0, len(r.Detections))
	for _, detection := range r.Detections {
		patterns = append(patterns, string(detection.ID))
	}
	conflicts := make([]string, 0, len(r.Conflicts))
	for _, conflict := range r.Conflicts {
		conflicts = append(conflicts, fmt.Sprintf("%s:%s", conflict.Loser, conflict.LoserDirection))
	}
	event := domain.SignalEvent{
		StrategyID: StrategyID,
		Symbol:     symbol,
		Timeframe:  timeframe,
		Direction:  r.Chosen.Direction,
		Price:      r.Chosen.OHLC.Close,
		BarTS:      r.Chosen.BarTS,
		ReceivedAt: now.UTC(),
		Meta: map[string]any{
			"source":                 StrategyID,
			domain.MetaKeySetup:      string(r.Chosen.ID),
			"pattern_id":             string(r.Chosen.ID),
			"pattern_version":        r.Version,
			"pattern_direction":      string(r.Chosen.Direction),
			"patterns_detected":      patterns,
			"conflict_losers":        conflicts,
			"bar_open":               r.Chosen.OHLC.Open,
			"bar_high":               r.Chosen.OHLC.High,
			"bar_low":                r.Chosen.OHLC.Low,
			"bar_close":              r.Chosen.OHLC.Close,
			"detection_params":       r.Chosen.Params,
			"atr":                    r.Risk.ATR,
			"risk_mode":              r.Risk.StopSource,
			"stop_source":            r.Risk.StopSource,
			domain.MetaKeyStopLoss:   r.Risk.StopLoss,
			domain.MetaKeyTakeProfit: r.Risk.TakeProfit,
		},
	}
	if pct, ok := r.Chosen.Params["stop_loss_pct"]; ok {
		event.Meta[domain.MetaKeyStopLossPct] = pct
	}
	if pct, ok := r.Chosen.Params["take_profit_pct"]; ok {
		event.Meta[domain.MetaKeyTakeProfitPct] = pct
	}
	event.Meta[domain.MetaKeyCandleSignal] = event.IdempotencyKey()
	event.Meta[domain.MetaKeyCandleDetect] = r.Chosen.Key()
	return event, true
}
