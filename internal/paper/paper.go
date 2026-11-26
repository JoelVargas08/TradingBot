package paper

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"tradingview-bot/internal/domain"
	"tradingview-bot/internal/ibeval"
)

// Config define los costes simulados del paper trading.
type Config struct {
	// FeeRate es la comisión por operación (proporción del nocional).
	FeeRate float64
	// SlippageRate es el deslizamiento estimado (proporción del nocional).
	SlippageRate float64
	// PartialCloseFraction es la fracción de la posición que se cierra en el
	// objetivo parcial (máximo/mínimo previo) antes de proteger el resto.
	// Por defecto 0.5 (cerrar el 50%).
	PartialCloseFraction float64
}

func (c Config) withDefaults() Config {
	if c.FeeRate <= 0 {
		c.FeeRate = 0.001
	}
	if c.SlippageRate <= 0 {
		c.SlippageRate = 0.0002
	}
	if c.PartialCloseFraction <= 0 || c.PartialCloseFraction >= 1 {
		c.PartialCloseFraction = 0.5
	}
	return c
}

// Engine es el motor de paper trading: abre/cierra posiciones, vigila
// SL/TP con velas cerradas, actualiza equity intratrade y calcula métricas.
type pendingEntry struct {
	Key           string
	StrategyID    string
	Symbol        string
	Timeframe     string
	Side          domain.Direction
	Price         float64
	StopLoss      float64
	TakeProfit    float64
	PartialTP     float64
	Quantity      float64
	RiskAmount    float64
	BarTS         time.Time
	EvaluationKey string
	SignalKey     string
	OutboxKey     string
}

type orderStore interface {
	SaveOrder(context.Context, domain.Order) error
	ListOrders(context.Context, string) ([]domain.Order, error)
}

type CandlestickLinkRecorder interface {
	LinkCandlestickPosition(context.Context, int64, string, string, float64) error
}

type CandlestickExecutionRecorder interface {
	RecordCandlestickExecution(context.Context, string, string, string, int64) error
}

const pendingOrderStatus = "paper_armed"

func (e *Engine) persistPending(p pendingEntry) {
	os, ok := e.store.(orderStore)
	if !ok {
		return
	}
	err := os.SaveOrder(context.Background(), domain.Order{
		ClientID: p.Key, StrategyID: p.StrategyID, Symbol: p.Symbol, Side: p.Side,
		Quantity: p.Quantity, Price: p.Price, StopLoss: p.StopLoss, TakeProfit: p.TakeProfit,
		PartialTP: p.PartialTP,
		Status:    pendingOrderStatus, Time: p.BarTS, UpdatedAt: time.Now(),
	})
	if err != nil {
		log.Printf("paper: persistiendo límite %s: %v", p.Key, err)
	}
}

func (e *Engine) updatePendingOrder(key, status string) {
	os, ok := e.store.(orderStore)
	if !ok {
		return
	}
	_ = os.SaveOrder(context.Background(), domain.Order{ClientID: key, Status: status, UpdatedAt: time.Now()})
}

func pendingTimeframe(key string) string {
	parts := strings.Split(key, "|")
	if len(parts) >= 3 {
		return parts[2]
	}
	return ""
}

func (e *Engine) recoverPending(ctx context.Context) error {
	os, ok := e.store.(orderStore)
	if !ok {
		return nil
	}
	orders, err := os.ListOrders(ctx, pendingOrderStatus)
	if err != nil {
		return fmt.Errorf("recover: leyendo límites armados: %w", err)
	}
	count := 0
	for _, o := range orders {
		tf := pendingTimeframe(o.ClientID)
		if tf == "" || o.StrategyID == "" || o.Symbol == "" || o.Price <= 0 {
			continue
		}
		p := pendingEntry{
			Key: o.ClientID, StrategyID: o.StrategyID, Symbol: o.Symbol, Timeframe: tf, Side: o.Side,
			Price: o.Price, StopLoss: o.StopLoss, TakeProfit: o.TakeProfit, PartialTP: o.PartialTP,
			Quantity: o.Quantity, RiskAmount: 0, BarTS: o.Time,
		}
		if e.tracer != nil {
			if key, err := e.tracer.EvaluationKeyForOrder(ctx, o.ClientID); err == nil {
				p.EvaluationKey = key
			}
		}
		e.pending[o.ClientID] = append(e.pending[o.ClientID], p)
		count++
	}
	if count > 0 {
		log.Printf("paper recovery: %d límites IB armados restaurados", count)
	}
	return nil
}

type Engine struct {
	store               domain.PositionStore
	candles             domain.CandleStore
	riskCtrl            domain.RiskDecider
	cfg                 Config
	marks               domain.MarkStore
	mu                  sync.Mutex
	entryMu             sync.Mutex
	pending             map[string][]pendingEntry
	entryGate           func() bool
	entryStrategyFilter func(string) bool
	tracer              ibeval.PaperRecorder
	candlestickLinks    CandlestickLinkRecorder
	candlestickExec     CandlestickExecutionRecorder
}

// New crea un Engine que persiste en store y delega la decisión en riskCtrl.
func New(store domain.PositionStore, riskCtrl domain.RiskDecider, cfg Config) *Engine {
	var candles domain.CandleStore
	if cs, ok := store.(domain.CandleStore); ok {
		candles = cs
	}
	return &Engine{
		store:    store,
		candles:  candles,
		riskCtrl: riskCtrl,
		cfg:      cfg.withDefaults(),
		pending:  make(map[string][]pendingEntry),
	}
}

// SetMarkStore enlaza la persistencia de últimos precios (marks) para poder
// valorar el PnL no realizado de todas las posiciones abiertas.
func (e *Engine) SetMarkStore(ms domain.MarkStore) *Engine {
	e.marks = ms
	return e
}

func (e *Engine) SetSessionGate(g interface{ IsActive() bool }) *Engine {
	if g == nil {
		e.entryGate = nil
	} else {
		e.entryGate = g.IsActive
	}
	return e
}

func (e *Engine) SetEntryGate(g func() bool) *Engine {
	e.entryGate = g
	return e
}

func (e *Engine) SetEntryStrategyFilter(f func(string) bool) *Engine {
	e.entryStrategyFilter = f
	return e
}

// SetTracer activa el registro de órdenes/posiciones relacionadas con una
// evaluación IB. Es opcional: sin tracer, la lógica PAPER no cambia.
func (e *Engine) SetTracer(t ibeval.PaperRecorder) *Engine {
	e.tracer = t
	return e
}

func (e *Engine) SetCandlestickLinkRecorder(r CandlestickLinkRecorder) *Engine {
	e.candlestickLinks = r
	return e
}

func (e *Engine) SetCandlestickExecutionRecorder(r CandlestickExecutionRecorder) *Engine {
	e.candlestickExec = r
	return e
}

func candlestickSignalKey(ev domain.SignalEvent) string {
	key, _ := ev.Meta[domain.MetaKeyCandleSignal].(string)
	if key == "" {
		key = ev.IdempotencyKey()
	}
	return key
}

func (e *Engine) recordCandlestickExecution(ctx context.Context, ev domain.SignalEvent, status, reason string, positionID int64) {
	if ev.StrategyID != domain.StrategyCandlestick || e.candlestickExec == nil {
		return
	}
	if err := e.candlestickExec.RecordCandlestickExecution(ctx, candlestickSignalKey(ev), status, reason, positionID); err != nil {
		log.Printf("paper: registrando ejecución candlestick: %v", err)
	}
}

func (e *Engine) linkCandlestick(ctx context.Context, positionID int64, ev domain.SignalEvent, entry float64) {
	if e.candlestickLinks == nil {
		return
	}
	signalKey, _ := ev.Meta[domain.MetaKeyCandleSignal].(string)
	if signalKey == "" {
		return
	}
	detectionKey, _ := ev.Meta[domain.MetaKeyCandleDetect].(string)
	if err := e.candlestickLinks.LinkCandlestickPosition(ctx, positionID, signalKey, detectionKey, entry); err != nil {
		log.Printf("paper: vinculando posición candlestick %d: %v", positionID, err)
	}
}

func (e *Engine) trace(ctx context.Context, ev ibeval.PaperEvent) {
	if e.tracer == nil || ev.EvaluationKey == "" {
		return
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	if err := e.tracer.RecordPaperEvent(ctx, ev); err != nil {
		log.Printf("paper: registrando evento %s: %v", ev.Kind, err)
	}
}

func (e *Engine) traceOrder(ctx context.Context, p pendingEntry, kind string) {
	e.trace(ctx, ibeval.PaperEvent{
		EvaluationKey: p.EvaluationKey, SignalKey: p.SignalKey, OutboxKey: p.OutboxKey,
		Kind: kind, OrderClientID: p.Key, Price: p.Price, Quantity: p.Quantity,
	})
}

func (e *Engine) positionEvaluationKey(ctx context.Context, positionID int64) string {
	if e.tracer == nil {
		return ""
	}
	key, err := e.tracer.EvaluationKeyForPosition(ctx, positionID)
	if err != nil {
		return ""
	}
	return key
}

func (e *Engine) traceClosed(ctx context.Context, positionID int64, kind, reason string, price, qty float64) {
	if e.tracer == nil {
		return
	}
	key := e.positionEvaluationKey(ctx, positionID)
	if key == "" {
		return
	}
	e.trace(ctx, ibeval.PaperEvent{
		EvaluationKey: key, Kind: kind, PositionID: positionID,
		Price: price, Quantity: qty, Detail: map[string]any{"reason": reason},
	})
}

// OnCandle fills the first staged Investing Bulls limit touched by a later
// closed candle. The signal candle is never used retroactively. The store
// currently models one position per strategy/symbol/timeframe, so the first
// filled staged entry represents the paper position and cancels the other.
func (e *Engine) OnCandle(ctx context.Context, k domain.Kline) {
	if !k.Closed {
		return
	}
	if e.entryGate != nil && !e.entryGate() {
		return
	}

	e.mu.Lock()
	var fills []pendingEntry
	for key, entries := range e.pending {
		if len(entries) == 0 {
			delete(e.pending, key)
			continue
		}
		remaining := entries[:0]
		for _, p := range entries {
			if p.Symbol != k.Symbol || p.Timeframe != k.Timeframe || !k.Start.After(p.BarTS) {
				remaining = append(remaining, p)
				continue
			}
			touched := (p.Side == domain.DirectionBuy && k.Low <= p.Price) || (p.Side == domain.DirectionSell && k.High >= p.Price)
			if touched {
				fills = append(fills, p)
			} else {
				remaining = append(remaining, p)
			}
		}
		if len(remaining) == 0 {
			delete(e.pending, key)
		} else {
			e.pending[key] = remaining
		}
	}
	e.mu.Unlock()

	for _, p := range fills {
		ev := domain.SignalEvent{
			StrategyID: p.StrategyID, Symbol: p.Symbol, Timeframe: p.Timeframe,
			Direction: p.Side, Price: p.Price, BarTS: k.Start,
			Meta: limitFillMeta(p),
		}
		positionID, err := e.openPending(ctx, ev, p.Quantity, p.RiskAmount)
		if err != nil {
			log.Printf("paper: limit IB %.8f no ejecutada: %v", p.Price, err)
			continue
		}
		e.traceOrder(ctx, p, "filled")
		e.trace(ctx, ibeval.PaperEvent{
			EvaluationKey: p.EvaluationKey, SignalKey: p.SignalKey, OutboxKey: p.OutboxKey,
			Kind: "opened", PositionID: positionID, Price: p.Price, Quantity: p.Quantity,
			Detail: map[string]any{"reason": "limit_fill"},
		})
		e.updatePendingOrder(p.Key, "filled")
		e.mu.Lock()
		for key, entries := range e.pending {
			filtered := entries[:0]
			for _, other := range entries {
				if other.StrategyID == p.StrategyID && other.Symbol == p.Symbol && other.Timeframe == p.Timeframe && other.Side == p.Side {
					e.updatePendingOrder(other.Key, "cancelled")
					continue
				}
				filtered = append(filtered, other)
			}
			if len(filtered) == 0 {
				delete(e.pending, key)
			} else {
				e.pending[key] = filtered
			}
		}
		e.mu.Unlock()
		log.Printf("paper: limit IB ejecutada %s %s %.8f", p.Symbol, p.Side, p.Price)
		break
	}
}

func (e *Engine) openPending(ctx context.Context, ev domain.SignalEvent, quantity, riskAmount float64) (int64, error) {
	if e.riskCtrl == nil {
		return 0, fmt.Errorf("controlador de riesgo no configurado")
	}
	decision, err := e.riskCtrl.EvaluateSignal(ctx, ev)
	if err != nil {
		return 0, err
	}
	if !decision.Allowed {
		return 0, fmt.Errorf("señal rechazada: %s", decision.Reason)
	}
	if quantity > 0 {
		decision.Quantity = quantity
	}
	if riskAmount > 0 {
		decision.RiskAmount = riskAmount
	}
	id, err := e.store.OpenPosition(ctx, domain.Position{
		SignalKey:  candlestickSignalKey(ev),
		StrategyID: ev.StrategyID, Symbol: ev.Symbol, Timeframe: ev.Timeframe,
		Side: decision.Side, EntryTS: time.Now(), EntryPrice: decision.EntryPrice,
		StopLoss: decision.StopLoss, TakeProfit: decision.TakeProfit,
		PartialTP: metaPartialTP(ev.Meta),
		Quantity:  decision.Quantity, RiskAmount: decision.RiskAmount, Status: domain.PositionOpen,
	})
	if err != nil {
		return 0, fmt.Errorf("abriendo posición límite: %w", err)
	}
	e.linkCandlestick(ctx, id, ev, decision.EntryPrice)
	return id, nil
}

func (e *Engine) reassessStopsForSignalBar(ctx context.Context, ev domain.SignalEvent) {
	if e.candles == nil || ev.BarTS.IsZero() {
		return
	}
	ks, err := e.candles.RecentCandles(ctx, ev.Symbol, ev.Timeframe, 5000)
	if err != nil {
		log.Printf("paper: reevaluando stops de la vela de señal: %v", err)
		return
	}
	for i := range ks {
		k := ks[i]
		if k.Start.Equal(ev.BarTS) && k.Closed {
			e.checkStops(ctx, k, k.Start)
			return
		}
	}
}

// OnSignal aplica el flujo de ejecución paper sobre una señal:
// cierra posiciones contrarias con costes, ignora mismas direcciones,
// evalúa riesgo y abre posición si está permitido.
func (e *Engine) OnSignal(ctx context.Context, ev domain.SignalEvent) error {
	if e.riskCtrl == nil {
		e.recordCandlestickExecution(ctx, ev, "rejected", "risk_controller_missing", 0)
		return fmt.Errorf("controlador de riesgo no configurado")
	}
	if e.entryStrategyFilter != nil && !e.entryStrategyFilter(ev.StrategyID) {
		e.recordCandlestickExecution(ctx, ev, "rejected", "strategy_not_primary", 0)
		return nil
	}
	if e.entryGate != nil && !e.entryGate() {
		e.recordCandlestickExecution(ctx, ev, "rejected", "session_inactive", 0)
		return nil
	}

	e.entryMu.Lock()
	defer e.entryMu.Unlock()

	e.reassessStopsForSignalBar(ctx, ev)

	isCandlestick := ev.StrategyID == domain.StrategyCandlestick
	signalKey := candlestickSignalKey(ev)
	zoneLow, hasLow := paperMetaFloat(ev.Meta, "entry_zone_low")
	zoneHigh, hasHigh := paperMetaFloat(ev.Meta, "entry_zone_high")
	twoLimits := hasLow && hasHigh && zoneLow > 0 && zoneHigh > zoneLow
	evaluationKey := ibeval.MetaString(ev.Meta, ibeval.MetaEvaluationKey)
	outboxKey := ibeval.MetaString(ev.Meta, ibeval.MetaOutboxKey)

	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		e.recordCandlestickExecution(ctx, ev, "rejected", "open_positions_error", 0)
		return fmt.Errorf("listando posiciones abiertas: %w", err)
	}
	for _, p := range open {
		if p.StrategyID != ev.StrategyID || p.Symbol != ev.Symbol || p.Timeframe != ev.Timeframe {
			continue
		}
		if isCandlestick {
			sameSignal := p.SignalKey != "" && p.SignalKey == signalKey
			sameBar := p.SignalKey == "" && p.EntryTS.Equal(ev.BarTS) && p.Side == ev.Direction
			if sameSignal || sameBar {
				e.recordCandlestickExecution(ctx, ev, "duplicate", "position_already_open", p.ID)
				return nil
			}
			continue
		}
		if p.Side == ev.Direction {
			return nil
		}
		exitPrice := ev.Price
		if market, ok := paperMetaFloat(ev.Meta, "signal_market_price"); ok && market > 0 {
			exitPrice = market
		}
		if err := e.closePosition(ctx, p.ID, exitPrice, time.Now(), domain.CloseOptions{Reason: "signal-contrary"}); err != nil {
			return fmt.Errorf("cerrando posición %d (señal contraria): %w", p.ID, err)
		}
		e.traceClosed(ctx, p.ID, "closed", "signal-contrary", exitPrice, p.Quantity)
	}

	key := signalKey
	e.mu.Lock()
	if len(e.pending[key]) > 0 {
		e.mu.Unlock()
		e.recordCandlestickExecution(ctx, ev, "duplicate", "pending_entry_already_armed", 0)
		return nil
	}
	for k, entries := range e.pending {
		if len(entries) == 0 || entries[0].StrategyID != ev.StrategyID || entries[0].Symbol != ev.Symbol || entries[0].Timeframe != ev.Timeframe {
			continue
		}
		if entries[0].Side == ev.Direction {
			e.mu.Unlock()
			return nil
		}
		for _, old := range entries {
			e.updatePendingOrder(old.Key, "cancelled")
		}
		delete(e.pending, k)
	}
	e.mu.Unlock()

	decision, err := e.riskCtrl.EvaluateSignal(ctx, ev)
	if err != nil {
		e.recordCandlestickExecution(ctx, ev, "rejected", "risk_evaluation_error: "+err.Error(), 0)
		return err
	}
	if !decision.Allowed {
		e.recordCandlestickExecution(ctx, ev, "rejected", decision.Reason, 0)
		return fmt.Errorf("señal rechazada: %s", decision.Reason)
	}

	if !twoLimits {
		id, oerr := e.store.OpenPosition(ctx, domain.Position{SignalKey: signalKey, StrategyID: ev.StrategyID, Symbol: ev.Symbol, Timeframe: ev.Timeframe, Side: decision.Side, EntryTS: time.Now(), EntryPrice: decision.EntryPrice, StopLoss: decision.StopLoss, TakeProfit: decision.TakeProfit, PartialTP: metaPartialTP(ev.Meta), Quantity: decision.Quantity, RiskAmount: decision.RiskAmount, Status: domain.PositionOpen})
		if oerr != nil {
			e.recordCandlestickExecution(ctx, ev, "rejected", "open_position_error: "+oerr.Error(), 0)
			return fmt.Errorf("abriendo posición: %w", oerr)
		}
		e.recordCandlestickExecution(ctx, ev, "executed", "market", id)
		e.linkCandlestick(ctx, id, ev, decision.EntryPrice)
		e.trace(ctx, ibeval.PaperEvent{
			EvaluationKey: evaluationKey, SignalKey: signalKey, OutboxKey: outboxKey,
			Kind: "opened", PositionID: id, Price: decision.EntryPrice, Quantity: decision.Quantity,
			Detail: map[string]any{"reason": "market"},
		})
		return nil
	}

	first, second := zoneHigh, zoneLow
	if ev.Direction == domain.DirectionSell {
		first, second = zoneLow, zoneHigh
	}
	halfQty, halfRisk := decision.Quantity/2, decision.RiskAmount/2
	partialTP := metaPartialTP(ev.Meta)
	entries := []pendingEntry{
		{Key: key + "|1", StrategyID: ev.StrategyID, Symbol: ev.Symbol, Timeframe: ev.Timeframe, Side: ev.Direction, Price: first, StopLoss: decision.StopLoss, TakeProfit: decision.TakeProfit, PartialTP: partialTP, Quantity: halfQty, RiskAmount: halfRisk, BarTS: ev.BarTS, EvaluationKey: evaluationKey, SignalKey: signalKey, OutboxKey: outboxKey},
		{Key: key + "|2", StrategyID: ev.StrategyID, Symbol: ev.Symbol, Timeframe: ev.Timeframe, Side: ev.Direction, Price: second, StopLoss: decision.StopLoss, TakeProfit: decision.TakeProfit, PartialTP: partialTP, Quantity: halfQty, RiskAmount: halfRisk, BarTS: ev.BarTS, EvaluationKey: evaluationKey, SignalKey: signalKey, OutboxKey: outboxKey},
	}
	// Both entries remain armed and are filled independently. The first level
	// follows the natural approach into the zone: high boundary for longs,
	// low boundary for shorts.
	e.mu.Lock()
	e.pending[key] = entries
	e.mu.Unlock()
	for _, p := range entries {
		e.persistPending(p)
		e.traceOrder(ctx, p, "armed")
	}
	log.Printf("paper: zona armada %s %s %.8f-%.8f con 2 límites", ev.Symbol, ev.Direction, zoneLow, zoneHigh)
	return nil
}

// Recover reconstruye el equity al arrancar a partir del estado persistido.
func (e *Engine) Recover(ctx context.Context) error {
	if err := e.recoverPending(ctx); err != nil {
		return err
	}
	acc, err := e.store.GetAccount(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recover: leyendo cuenta: %w", err)
	}
	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		return fmt.Errorf("recover: leyendo posiciones abiertas: %w", err)
	}
	prices := make(map[string]float64)
	if e.marks != nil {
		marks, err := e.marks.Marks(ctx)
		if err != nil {
			return fmt.Errorf("recover: leyendo marks: %w", err)
		}
		for _, mk := range marks {
			if mk.Price > 0 {
				prices[markKey(mk.Symbol, mk.Timeframe)] = mk.Price
			}
		}
	}
	unrealized := 0.0
	for _, p := range open {
		price, ok := prices[markKey(p.Symbol, p.Timeframe)]
		if !ok {
			continue
		}
		if p.Side == domain.DirectionBuy {
			unrealized += (price - p.EntryPrice) * p.Quantity
		} else {
			unrealized += (p.EntryPrice - price) * p.Quantity
		}
	}
	acc.UnrealizedPnL = unrealized
	acc.Equity = acc.Balance + unrealized
	if acc.PeakEquity < acc.Equity {
		acc.PeakEquity = acc.Equity
	}
	if acc.PeakEquity > 0 {
		dd := (acc.PeakEquity - acc.Equity) / acc.PeakEquity
		if dd > acc.MaxDrawdown {
			acc.MaxDrawdown = dd
		}
	}
	acc.UpdatedAt = time.Now()
	if err := e.store.UpdateAccount(ctx, acc); err != nil {
		return fmt.Errorf("recover: actualizando cuenta: %w", err)
	}
	log.Printf("paper recovery: %d posiciones abiertas, balance=%.2f equity=%.2f unrealized=%.2f", len(open), acc.Balance, acc.Equity, acc.UnrealizedPnL)
	return nil
}

// ReconcileOpenPositions reevalúa las posiciones que quedaron abiertas
// durante una interrupción usando las velas ya persistidas. Esto evita perder
// un SL/TP ocurrido mientras un runner efímero estaba apagado.
func (e *Engine) ReconcileOpenPositions(ctx context.Context) error {
	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		return fmt.Errorf("reconcile: leyendo posiciones: %w", err)
	}
	for _, p := range open {
		if e.candles == nil {
			return fmt.Errorf("reconcile %d: store no implementa CandleStore", p.ID)
		}
		candles, err := e.candles.RecentCandles(ctx, p.Symbol, p.Timeframe, 5000)
		if err != nil {
			return fmt.Errorf("reconcile %d: leyendo velas: %w", p.ID, err)
		}
		for _, k := range candles {
			if k.Start.Before(p.EntryTS) {
				continue
			}
			// Releer la posición en cada vela: tras un cierre parcial la cantidad y
			// el stop cambian, y usar el snapshot inicial reaplicaría el parcial o
			// evaluaría un stop obsoleto.
			current, err := e.openPositionByID(ctx, p.ID)
			if err != nil {
				break // ya cerrada
			}
			e.checkPosition(ctx, current, k, k.Start)
		}
	}
	if len(open) > 0 {
		log.Printf("paper recovery: reconciliadas %d posiciones abiertas contra velas persistidas", len(open))
	}
	return nil
}

// Close cierra una posición abierta aplicando fees, slippage, PnL bruto/neto,
// R múltiple y duración. El balance solo se actualiza al cerrar.
func (e *Engine) Close(ctx context.Context, id int64, exitPrice float64, exitTS time.Time, reason string) error {
	return e.closePosition(ctx, id, exitPrice, exitTS, domain.CloseOptions{Reason: reason})
}

// closePosition aplica fees/slippage estimados y delega el cierre en el store.
func (e *Engine) closePosition(ctx context.Context, id int64, exitPrice float64, exitTS time.Time, opts domain.CloseOptions) error {
	p, err := e.openPositionByID(ctx, id)
	if err != nil {
		return err
	}
	opts.EntryFee = p.EntryPrice * p.Quantity * e.cfg.FeeRate
	opts.ExitFee = exitPrice * p.Quantity * e.cfg.FeeRate
	opts.SlippageEntry = p.EntryPrice * p.Quantity * e.cfg.SlippageRate
	opts.SlippageExit = exitPrice * p.Quantity * e.cfg.SlippageRate
	_, err = e.store.ClosePosition(ctx, id, exitPrice, exitTS, opts)
	return err
}

// CheckStops revisa una vela cerrada y cierra posiciones cuyo SL/TP se tocó.
func (e *Engine) CheckStops(ctx context.Context, k domain.Kline) {
	if !k.Closed {
		return
	}
	e.checkStops(ctx, k, k.Start)
}

// MonitorCandle recibe cada actualización del feed (abierta o cerrada). Las
// velas abiertas solo vigilan SL/TP con el máximo/mínimo recibido hasta ahora;
// las entradas límite y los marks se evalúan únicamente al cierre para no
// repintar ni anticipar señales.
func (e *Engine) MonitorCandle(ctx context.Context, k domain.Kline) {
	if k.Closed {
		if e.entryGate == nil || e.entryGate() {
			e.fillPending(ctx, k)
		}
		if err := e.MarkPrice(ctx, k); err != nil {
			log.Printf("paper: mark con vela cerrada %s %s: %v", k.Symbol, k.Timeframe, err)
		}
		e.checkStops(ctx, k, k.Start)
		return
	}
	e.checkStops(ctx, k, time.Now().UTC())
}

func (e *Engine) checkStops(ctx context.Context, k domain.Kline, exitTS time.Time) {
	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		log.Printf("paper: leyendo posiciones abiertas: %v", err)
		return
	}
	for _, p := range open {
		if p.Symbol == k.Symbol && p.Timeframe == k.Timeframe {
			e.checkPosition(ctx, p, k, exitTS)
		}
	}
}

func (e *Engine) fillPending(ctx context.Context, k domain.Kline) {
	e.entryMu.Lock()
	defer e.entryMu.Unlock()
	if !k.Closed {
		return
	}
	if e.entryGate != nil && !e.entryGate() {
		return
	}
	e.mu.Lock()
	var touched *pendingEntry
	var touchedKey string
	for key, entries := range e.pending {
		for i := range entries {
			pe := entries[i]
			if pe.Symbol != k.Symbol || pe.Timeframe != k.Timeframe || !k.Start.After(pe.BarTS) {
				continue
			}
			if (pe.Side == domain.DirectionBuy && k.Low <= pe.Price) || (pe.Side == domain.DirectionSell && k.High >= pe.Price) {
				cp := pe
				touched = &cp
				touchedKey = key
				break
			}
		}
		if touched != nil {
			break
		}
	}
	e.mu.Unlock()
	if touched == nil {
		return
	}

	decision, err := e.riskCtrl.EvaluateSignal(ctx, domain.SignalEvent{
		StrategyID: touched.StrategyID, Symbol: touched.Symbol, Timeframe: touched.Timeframe,
		Direction: touched.Side, Price: touched.Price, BarTS: k.Start,
		Meta: limitFillMeta(*touched),
	})
	if err != nil || !decision.Allowed {
		if err != nil {
			log.Printf("paper: límite %.8f rechazado al ejecutar: %v", touched.Price, err)
		} else {
			log.Printf("paper: límite %.8f rechazado al ejecutar: %s", touched.Price, decision.Reason)
		}
		return
	}
	positionID, err := e.store.OpenPosition(ctx, domain.Position{
		StrategyID: touched.StrategyID, Symbol: touched.Symbol, Timeframe: touched.Timeframe, Side: touched.Side,
		EntryTS: k.Start, EntryPrice: touched.Price, StopLoss: touched.StopLoss, TakeProfit: touched.TakeProfit,
		PartialTP: touched.PartialTP, Quantity: touched.Quantity, RiskAmount: touched.RiskAmount, Status: domain.PositionOpen})
	if err != nil {
		log.Printf("paper: ejecutando límite %.8f: %v", touched.Price, err)
		return
	}
	e.traceOrder(ctx, *touched, "filled")
	e.trace(ctx, ibeval.PaperEvent{
		EvaluationKey: touched.EvaluationKey, SignalKey: touched.SignalKey, OutboxKey: touched.OutboxKey,
		Kind: "opened", PositionID: positionID, Price: touched.Price, Quantity: touched.Quantity,
		Detail: map[string]any{"reason": "limit_fill"},
	})

	e.mu.Lock()
	for key, entries := range e.pending {
		filtered := entries[:0]
		for _, pe := range entries {
			if pe.StrategyID == touched.StrategyID && pe.Symbol == touched.Symbol && pe.Timeframe == touched.Timeframe && pe.Side == touched.Side {
				status := "cancelled"
				if pe.Key == touched.Key {
					status = "filled"
				}
				e.updatePendingOrder(pe.Key, status)
				continue
			}
			filtered = append(filtered, pe)
		}
		if len(filtered) == 0 {
			delete(e.pending, key)
		} else {
			e.pending[key] = filtered
		}
	}
	_ = touchedKey
	e.mu.Unlock()
	log.Printf("paper: límite ejecutado %s %s price=%.8f qty=%.8f", touched.Symbol, touched.Side, touched.Price, touched.Quantity)
}

func (e *Engine) CancelPending() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, entries := range e.pending {
		for _, pe := range entries {
			e.updatePendingOrder(pe.Key, "cancelled")
		}
	}
	clear(e.pending)
}

func stopExitPrice(p domain.Position, k domain.Kline) float64 {
	if k.Open > 0 {
		switch p.Side {
		case domain.DirectionBuy:
			if k.Open <= p.StopLoss {
				return k.Open
			}
		case domain.DirectionSell:
			if k.Open >= p.StopLoss {
				return k.Open
			}
		}
	}
	return p.StopLoss
}

func targetExitPrice(p domain.Position, k domain.Kline) float64 {
	if k.Open > 0 {
		switch p.Side {
		case domain.DirectionBuy:
			if k.Open >= p.TakeProfit {
				return k.Open
			}
		case domain.DirectionSell:
			if k.Open <= p.TakeProfit {
				return k.Open
			}
		}
	}
	return p.TakeProfit
}

func (e *Engine) checkPosition(ctx context.Context, p domain.Position, k domain.Kline, exitTS time.Time) {
	if p.Quantity <= 0 {
		return
	}
	var hitStop, hitPartial, hitTarget bool
	switch p.Side {
	case domain.DirectionBuy:
		hitStop = p.StopLoss > 0 && k.Low <= p.StopLoss
		hitPartial = p.PartialTP > 0 && p.PartialQty == 0 && k.High >= p.PartialTP
		hitTarget = p.TakeProfit > 0 && k.High >= p.TakeProfit
	case domain.DirectionSell:
		hitStop = p.StopLoss > 0 && k.High >= p.StopLoss
		hitPartial = p.PartialTP > 0 && p.PartialQty == 0 && k.Low <= p.PartialTP
		hitTarget = p.TakeProfit > 0 && k.Low <= p.TakeProfit
	}

	// El stop manda: en una vela ambigua (toca stop y objetivo) no hay orden
	// intravela conocida, por lo que se cierra el resto al stop. El parcial solo
	// se aplica cuando la vela no alcanza también el stop.
	if hitStop {
		ambiguous := hitPartial || hitTarget
		fill := stopExitPrice(p, k)
		opts := domain.CloseOptions{Reason: "stop", AmbiguousBar: ambiguous}
		if err := e.closePosition(ctx, p.ID, fill, exitTS, opts); err != nil {
			log.Printf("paper: cerrando %d por stop (ambiguo=%v): %v", p.ID, ambiguous, err)
			return
		}
		e.traceClosed(ctx, p.ID, "closed", "stop", fill, p.Quantity)
		log.Printf("paper: posición %d cerrada por stop (SL=%v fill=%v vela O/L/H=%v/%v/%v)", p.ID, p.StopLoss, fill, k.Open, k.Low, k.High)
		return
	}

	// TP parcial: cierra la fracción configurada en el máximo/mínimo previo y
	// protege el resto (breakeven). Prioridad sobre el TP completo para que la
	// primera vez que el precio toca el nivel se cierre solo la mayoría.
	if hitPartial {
		if err := e.applyPartial(ctx, p, k, exitTS); err != nil {
			log.Printf("paper: cierre parcial %d en %.8f: %v", p.ID, p.PartialTP, err)
		}
		return
	}

	if hitTarget {
		fill := targetExitPrice(p, k)
		if err := e.Close(ctx, p.ID, fill, exitTS, "take-profit"); err != nil {
			log.Printf("paper: cerrando %d por take-profit: %v", p.ID, err)
		} else {
			e.traceClosed(ctx, p.ID, "closed", "take-profit", fill, p.Quantity)
		}
	}
}

// applyPartial cierra la fracción configurada de la posición en el objetivo
// parcial y mueve el stop del resto a breakeven. Idempotente respecto al estado
// persistido: si PartialQty > 0 la posición ya parcializó y no se vuelve a
// aplicar (relevante al reconciliar tras un reinicio).
func (e *Engine) applyPartial(ctx context.Context, p domain.Position, k domain.Kline, exitTS time.Time) error {
	if p.PartialTP <= 0 || p.PartialQty > 0 {
		return nil
	}
	qty := p.Quantity * e.cfg.PartialCloseFraction
	if qty <= 0 || qty >= p.Quantity {
		return fmt.Errorf("fracción parcial %v produce cantidad inválida %v (de %v)", e.cfg.PartialCloseFraction, qty, p.Quantity)
	}
	opts := domain.CloseOptions{
		Reason:        "partial-take-profit",
		EntryFee:      p.EntryPrice * qty * e.cfg.FeeRate,
		ExitFee:       p.PartialTP * qty * e.cfg.FeeRate,
		SlippageEntry: p.EntryPrice * qty * e.cfg.SlippageRate,
		SlippageExit:  p.PartialTP * qty * e.cfg.SlippageRate,
		NewStopLoss:   p.EntryPrice,
	}
	updated, err := e.store.PartialClosePosition(ctx, p.ID, qty, p.PartialTP, exitTS, opts)
	if err != nil {
		return err
	}
	e.traceClosed(ctx, p.ID, "partial", "partial-take-profit", p.PartialTP, qty)
	log.Printf("paper: TP parcial posición %d: cerrado %.8f en %.8f, resto %.8f protegido en %.8f", p.ID, qty, p.PartialTP, updated.Quantity, updated.StopLoss)
	return nil
}

func (e *Engine) openPositionByID(ctx context.Context, id int64) (domain.Position, error) {
	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		return domain.Position{}, err
	}
	for _, p := range open {
		if p.ID == id {
			return p, nil
		}
	}
	return domain.Position{}, fmt.Errorf("posición abierta %d no encontrada", id)
}

// MarkPrice actualiza el equity de la cuenta con el PnL no realizado de TODAS
// las posiciones abiertas. Mantiene los últimos precios por símbolo+timeframe
// (persistiéndolos en MarkStore si está disponible) para que al llegar una
// vela de un símbolo no desaparezca el PnL de otros.
func (e *Engine) MarkPrice(ctx context.Context, k domain.Kline) error {
	open, err := e.store.OpenPositions(ctx)
	if err != nil {
		return fmt.Errorf("mark-price: listando posiciones: %w", err)
	}
	acc, err := e.store.GetAccount(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("mark-price: leyendo cuenta: %w", err)
	}

	// Guardar el mark del símbolo/timeframe actual (para sobrevivir reinicios).
	if e.marks != nil {
		if err := e.marks.SaveMark(ctx, domain.Mark{Symbol: k.Symbol, Timeframe: k.Timeframe, Price: k.Close, TS: k.Start}); err != nil {
			return fmt.Errorf("mark-price: guardando mark: %w", err)
		}
	}

	// Construir el mapa de últimos precios por símbolo+timeframe: primero los
	// persistidos y luego el precio de la vela actual (más reciente).
	prices := make(map[string]float64)
	if e.marks != nil {
		marks, err := e.marks.Marks(ctx)
		if err != nil {
			return fmt.Errorf("mark-price: leyendo marks: %w", err)
		}
		for _, mk := range marks {
			prices[markKey(mk.Symbol, mk.Timeframe)] = mk.Price
		}
	}
	prices[markKey(k.Symbol, k.Timeframe)] = k.Close

	unrealized := 0.0
	for _, p := range open {
		price, ok := prices[markKey(p.Symbol, p.Timeframe)]
		if !ok {
			continue // sin mark aún, se valorará cuando llegue la primera vela
		}
		if p.Side == domain.DirectionBuy {
			unrealized += (price - p.EntryPrice) * p.Quantity
		} else {
			unrealized += (p.EntryPrice - price) * p.Quantity
		}
	}
	acc.UnrealizedPnL = unrealized
	acc.Equity = acc.Balance + unrealized
	if acc.Equity > acc.PeakEquity {
		acc.PeakEquity = acc.Equity
	}
	if acc.PeakEquity > 0 {
		dd := (acc.PeakEquity - acc.Equity) / acc.PeakEquity
		if dd > acc.MaxDrawdown {
			acc.MaxDrawdown = dd
		}
	}
	acc.UpdatedAt = time.Now()
	return e.store.UpdateAccount(ctx, acc)
}

func markKey(symbol, timeframe string) string {
	return symbol + "|" + timeframe
}

// Performance calcula las métricas de paper trading sobre trades cerrados.
func (e *Engine) Performance(ctx context.Context) (domain.Performance, error) {
	trades, err := e.store.ClosedPositions(ctx)
	if err != nil {
		return domain.Performance{}, err
	}
	acc, err := e.store.GetAccount(ctx)
	if err != nil {
		return domain.Performance{}, err
	}

	var perf domain.Performance
	perf.Trades = len(trades)

	var grossProfit, grossLoss float64
	var totalWins, totalLosses float64
	var winStreak, lossStreak, bestWinStreak, bestLossStreak int
	var netSeries []float64
	var winRS, lossRS []float64

	for _, t := range trades {
		netSeries = append(netSeries, t.NetPnL)
		if t.NetPnL > 0 {
			perf.Wins++
			totalWins += t.NetPnL
			grossProfit += t.NetPnL
			winRS = append(winRS, t.RMultiple)
			winStreak++
			lossStreak = 0
			if winStreak > bestWinStreak {
				bestWinStreak = winStreak
			}
		} else {
			perf.Losses++
			totalLosses += -t.NetPnL
			grossLoss += -t.NetPnL
			lossRS = append(lossRS, t.RMultiple)
			lossStreak++
			winStreak = 0
			if lossStreak > bestLossStreak {
				bestLossStreak = lossStreak
			}
		}
	}
	perf.ConsecutiveWins = bestWinStreak
	perf.ConsecutiveLosses = bestLossStreak

	if perf.Trades > 0 {
		perf.WinRate = float64(perf.Wins) / float64(perf.Trades) * 100
	}
	// Profit Factor y PnL sobre valores netos (tras comisiones y slippage).
	if grossLoss > 0 {
		perf.ProfitFactor = grossProfit / grossLoss
	} else if grossProfit > 0 {
		perf.ProfitFactor = math.Inf(1)
	}
	if perf.Wins > 0 {
		perf.AverageWin = totalWins / float64(perf.Wins)
		perf.AverageWinR = mean(winRS)
	}
	if perf.Losses > 0 {
		perf.AverageLoss = totalLosses / float64(perf.Losses)
		perf.AverageLossR = mean(lossRS)
	}
	perf.TotalPnL = sum(netSeries)
	if perf.Trades > 0 {
		perf.ExpectancyPnL = perf.TotalPnL / float64(perf.Trades)
	}
	winRate := 0.0
	lossRate := 0.0
	if perf.Trades > 0 {
		winRate = float64(perf.Wins) / float64(perf.Trades)
		lossRate = float64(perf.Losses) / float64(perf.Trades)
	}
	perf.ExpectancyR = winRate*perf.AverageWinR - lossRate*perf.AverageLossR
	initial := acc.InitialBalance
	if initial <= 0 {
		initial = acc.PeakEquity
	}
	if initial > 0 {
		perf.ReturnPct = perf.TotalPnL / initial * 100
	}
	perf.MaxDrawdown = acc.MaxDrawdown * 100
	perf.Sharpe = ratioWithDownside(netSeries, false) * math.Sqrt(float64(len(netSeries)))
	perf.Sortino = ratioWithDownside(netSeries, true) * math.Sqrt(float64(len(netSeries)))
	return perf, nil
}

func sum(vals []float64) float64 {
	var s float64
	for _, v := range vals {
		s += v
	}
	return s
}

func mean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	return sum(vals) / float64(len(vals))
}

// ratioWithDownside calcula mean/std; si downside es true usa solo negativos.
func ratioWithDownside(vals []float64, downside bool) float64 {
	data := vals
	if downside {
		var neg []float64
		for _, v := range vals {
			if v < 0 {
				neg = append(neg, v)
			}
		}
		data = neg
	}
	if len(data) == 0 {
		return 0
	}
	m := mean(data)
	var sq float64
	for _, v := range data {
		d := v - m
		sq += d * d
	}
	std := math.Sqrt(sq / float64(len(data)))
	if std == 0 {
		return 0
	}
	return m / std
}

var _ domain.PositionController = (*Engine)(nil)
var _ domain.PositionStore = (*Engine)(nil)

// OpenPosition implementa domain.PositionStore delegando en el store.
func (e *Engine) OpenPosition(ctx context.Context, p domain.Position) (int64, error) {
	return e.store.OpenPosition(ctx, p)
}

// ClosePosition implementa domain.PositionStore delegando en el store.
func (e *Engine) ClosePosition(ctx context.Context, id int64, exitPrice float64, exitTS time.Time, opts domain.CloseOptions) (domain.Position, error) {
	return e.store.ClosePosition(ctx, id, exitPrice, exitTS, opts)
}

// PartialClosePosition implementa domain.PositionStore delegando en el store.
func (e *Engine) PartialClosePosition(ctx context.Context, id int64, closeQty, exitPrice float64, exitTS time.Time, opts domain.CloseOptions) (domain.Position, error) {
	return e.store.PartialClosePosition(ctx, id, closeQty, exitPrice, exitTS, opts)
}

// OpenPositions implementa domain.PositionStore.
func (e *Engine) OpenPositions(ctx context.Context) ([]domain.Position, error) {
	return e.store.OpenPositions(ctx)
}

// ClosedPositions implementa domain.PositionStore.
func (e *Engine) ClosedPositions(ctx context.Context) ([]domain.Position, error) {
	return e.store.ClosedPositions(ctx)
}

// GetAccount implementa domain.PositionStore.
func (e *Engine) GetAccount(ctx context.Context) (domain.Account, error) {
	return e.store.GetAccount(ctx)
}

// UpdateAccount implementa domain.PositionStore.
func (e *Engine) UpdateAccount(ctx context.Context, a domain.Account) error {
	return e.store.UpdateAccount(ctx, a)
}

// limitFillMeta construye la Meta de una ejecución de límite incluyendo el
// objetivo parcial cuando existe.
func limitFillMeta(p pendingEntry) map[string]any {
	meta := map[string]any{
		domain.MetaKeyStopLoss:   p.StopLoss,
		domain.MetaKeyTakeProfit: p.TakeProfit,
		domain.MetaKeySetup:      "investing_bulls_limit_fill",
	}
	if p.PartialTP > 0 {
		meta[domain.MetaKeyPartialTP] = p.PartialTP
	}
	ibeval.SetMetaString(meta, ibeval.MetaEvaluationKey, p.EvaluationKey)
	ibeval.SetMetaString(meta, ibeval.MetaOutboxKey, p.OutboxKey)
	return meta
}

// metaPartialTP extrae el objetivo parcial (máximo/mínimo previo) de la Meta.
// Ausente o no positivo significa que la posición no usa TP parcial.
func metaPartialTP(meta map[string]any) float64 {
	if v, ok := paperMetaFloat(meta, domain.MetaKeyPartialTP); ok && v > 0 {
		return v
	}
	return 0
}

func paperMetaFloat(meta map[string]any, key string) (float64, bool) {
	v, ok := meta[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func metaFloat(meta map[string]any, key string) (float64, bool) {
	v, ok := meta[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}
