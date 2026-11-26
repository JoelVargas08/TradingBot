package processor

import (
	"context"
	"sync"
	"testing"
	"time"

	"tradingview-bot/internal/bus"
	"tradingview-bot/internal/domain"
	"tradingview-bot/internal/evaluator"
	"tradingview-bot/internal/store"
)

type recordingNotifier struct {
	mu    sync.Mutex
	calls []domain.SignalEvent
}

func (r *recordingNotifier) Notify(ctx context.Context, ev domain.SignalEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, ev)
	return nil
}

func (r *recordingNotifier) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

type recordingPosition struct {
	mu    sync.Mutex
	calls []domain.SignalEvent
}

func (r *recordingPosition) OnSignal(ctx context.Context, ev domain.SignalEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, ev)
	return nil
}

func (r *recordingPosition) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

type executionAudit struct {
	mu      sync.Mutex
	records map[string]string
}

func (a *executionAudit) RecordCandlestickExecution(_ context.Context, signalKey, status, reason string, _ int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.records == nil {
		a.records = map[string]string{}
	}
	a.records[signalKey] = status + ":" + reason
	return nil
}

func (a *executionAudit) get(key string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.records[key]
}

// testGate implementa SessionGate.
type testGate struct {
	active bool
}

func (g *testGate) IsActive() bool { return g.active }

func newTestPipeline(t *testing.T) (*Processor, *bus.Bus, *recordingNotifier, *store.Store) {
	return newTestPipelineWith(t, nil, true)
}

func newTestPipelineWith(t *testing.T, position domain.PositionController, active bool) (*Processor, *bus.Bus, *recordingNotifier, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	b := bus.New(32)
	eval := evaluator.New(st)
	rec := &recordingNotifier{}
	gate := &testGate{active: active}
	p := New(b, st, eval, rec, position, gate, 1000)
	ctx, cancel := context.WithCancel(context.Background())
	p.Start(ctx)
	t.Cleanup(cancel)
	return p, b, rec, st
}

func ev(symbol string, dir domain.Direction, barTS int64) domain.SignalEvent {
	return domain.SignalEvent{
		StrategyID: "chandelier",
		Symbol:     symbol,
		Timeframe:  "1h",
		Direction:  dir,
		Price:      60000,
		BarTS:      time.UnixMilli(barTS),
		ReceivedAt: time.Now(),
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout esperando condición")
}

func TestProcessorNotifiesOnDirectionChange(t *testing.T) {
	_, b, rec, _ := newTestPipeline(t)
	ctx := context.Background()

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionSell, 2)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 2 })
}

func TestProcessorSkipsSameDirection(t *testing.T) {
	_, b, rec, _ := newTestPipeline(t)
	ctx := context.Background()

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 2)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if rec.count() != 1 {
		t.Errorf("misma dirección notificó %d veces, want 1", rec.count())
	}
}

func TestProcessorDedupesSameBar(t *testing.T) {
	_, b, rec, _ := newTestPipeline(t)
	ctx := context.Background()

	sig := ev("BTCUSDT", domain.DirectionBuy, 42)
	if err := b.Publish(ctx, sig); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })

	if err := b.Publish(ctx, sig); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if rec.count() != 1 {
		t.Errorf("misma barra notificó %d veces, want 1", rec.count())
	}
}

func TestProcessorSeparatesStrategiesOnSameSymbol(t *testing.T) {
	_, b, rec, _ := newTestPipeline(t)
	ctx := context.Background()

	beta := ev("BTCUSDT", domain.DirectionBuy, 1)
	beta.StrategyID = "beta"
	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, beta); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 2 })
}

func TestProcessorSeparatesTimeframesOnSameSymbol(t *testing.T) {
	_, b, rec, _ := newTestPipeline(t)
	ctx := context.Background()

	h4 := ev("BTCUSDT", domain.DirectionBuy, 1)
	h4.Timeframe = "4h"
	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, h4); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 2 })
}

func TestCandlestickShadowRecordsRejectionWithoutOpeningPosition(t *testing.T) {
	pos := &recordingPosition{}
	p, b, _, _ := newTestPipelineWith(t, pos, true)
	audit := &executionAudit{}
	p.SetCandlestickExecutionRecorder(audit)
	p.SetCandlestickShadow(true)
	ctx := context.Background()

	first := ev("BTCUSDT", domain.DirectionBuy, 1)
	first.StrategyID = domain.StrategyCandlestick
	first.Timeframe = "5m"
	first.Meta = map[string]any{domain.MetaKeyCandleSignal: "shadow-1"}
	if err := b.Publish(ctx, first); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return audit.get("shadow-1") == "rejected:shadow_mode" })
	if pos.count() != 0 {
		t.Fatalf("shadow abrió %d posiciones", pos.count())
	}

	p.SetCandlestickShadow(false)
	second := ev("BTCUSDT", domain.DirectionSell, 2)
	second.StrategyID = domain.StrategyCandlestick
	second.Timeframe = "5m"
	second.Meta = map[string]any{domain.MetaKeyCandleSignal: "real-2"}
	if err := b.Publish(ctx, second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return pos.count() == 1 })
}

func TestProcessorPersistsSignals(t *testing.T) {
	_, b, rec, st := newTestPipeline(t)
	ctx := context.Background()

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 7)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })

	last, err := st.LastSignal(ctx, "chandelier", "BTCUSDT", "1h")
	if err != nil {
		t.Fatalf("LastSignal: %v", err)
	}
	if last.Direction != domain.DirectionBuy {
		t.Errorf("señal persistida incorrecta: %+v", last)
	}
}

func TestProcessorCallsPositionControllerOnDirectionChange(t *testing.T) {
	pos := &recordingPosition{}
	_, b, rec, _ := newTestPipelineWith(t, pos, true)
	ctx := context.Background()

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return pos.count() == 1 })
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionSell, 2)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return pos.count() == 2 })
}

func TestProcessorBlocksPositionWhenSessionStopped(t *testing.T) {
	pos := &recordingPosition{}
	_, b, rec, _ := newTestPipelineWith(t, pos, false)
	ctx := context.Background()

	if err := b.Publish(ctx, ev("BTCUSDT", domain.DirectionBuy, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })
	time.Sleep(150 * time.Millisecond)
	if pos.count() != 0 {
		t.Errorf("sesión detenida abrió %d posiciones, want 0", pos.count())
	}

	// Verificar que la señal sí llegó al notificador (se guardó).
	if rec.count() != 1 {
		t.Errorf("notificaciones = %d, want 1", rec.count())
	}
}

func TestProcessorAuditsCandlestickRejectionWhenSessionStopped(t *testing.T) {
	audit := &executionAudit{}
	p, b, rec, _ := newTestPipelineWith(t, &recordingPosition{}, false)
	p.SetCandlestickExecutionRecorder(audit)
	ctx := context.Background()

	sig := ev("BTCUSDT", domain.DirectionBuy, 1)
	sig.StrategyID = domain.StrategyCandlestick
	sig.Meta = map[string]any{domain.MetaKeyCandleSignal: "signal-1"}
	if err := b.Publish(ctx, sig); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return rec.count() == 1 })
	waitFor(t, 2*time.Second, func() bool { return audit.get("signal-1") != "" })
	if got := audit.get("signal-1"); got != "rejected:session_inactive" {
		t.Fatalf("auditoría inesperada: %q", got)
	}
}
