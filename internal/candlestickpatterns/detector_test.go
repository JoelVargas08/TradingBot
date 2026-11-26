package candlestickpatterns

import (
	"testing"
	"time"

	"tradingview-bot/internal/domain"
)

func withHistory(pattern []domain.Kline) []domain.Kline {
	out := make([]domain.Kline, 0, 14+len(pattern))
	for i := 0; i < 14; i++ {
		k := testCandle(100, 100.5, 99.5, 100)
		k.Start = time.Unix(1700000000, int64(i)*300000)
		out = append(out, k)
	}
	for i, k := range pattern {
		k.Start = time.Unix(1700000000, int64(14+i)*300000)
		out = append(out, k)
	}
	return out
}

func TestEvaluateRejectsOpenCandle(t *testing.T) {
	candles := withHistory([]domain.Kline{testCandle(100, 101, 90, 100.2)})
	candles[len(candles)-1].Closed = false
	result, err := Default().Evaluate(candles)
	if err != nil {
		t.Fatal(err)
	}
	if result.RejectionReason != "candle_not_closed" {
		t.Fatalf("razón inesperada: %s", result.RejectionReason)
	}
	if result.Chosen != nil {
		t.Fatal("no debe elegir patrón con vela abierta")
	}
}

func TestEvaluateSignalEventAndReplay(t *testing.T) {
	candles := withHistory([]domain.Kline{testCandle(100, 101, 90, 100.2)})
	detector := Default()
	first, err := detector.Evaluate(candles)
	if err != nil {
		t.Fatal(err)
	}
	if first.RejectionReason != "" || first.Chosen == nil || first.Risk == nil {
		t.Fatalf("evaluación incompleta: %+v", first)
	}
	if first.Chosen.ID != DragonflyDoji || first.Chosen.Direction != domain.DirectionBuy {
		t.Fatalf("patrón inesperado: %+v", first.Chosen)
	}
	event, ok := first.ToSignalEvent("BTCUSDT", "5m", time.Now().UTC())
	if !ok {
		t.Fatal("no se construyó la señal")
	}
	if err := event.Valid(); err != nil {
		t.Fatal(err)
	}
	if event.Meta[domain.MetaKeySetup] != string(DragonflyDoji) {
		t.Fatalf("setup inesperado: %v", event.Meta[domain.MetaKeySetup])
	}
	if stop, _ := event.Meta[domain.MetaKeyStopLoss].(float64); stop <= 0 || stop >= event.Price {
		t.Fatalf("stop inválido: %v", stop)
	}
	if target, _ := event.Meta[domain.MetaKeyTakeProfit].(float64); target <= event.Price {
		t.Fatalf("take profit inválido: %v", target)
	}
	second, err := detector.Evaluate(candles)
	if err != nil {
		t.Fatal(err)
	}
	again, ok := second.ToSignalEvent("BTCUSDT", "5m", time.Now().UTC().Add(time.Hour))
	if !ok {
		t.Fatal("replay no generó señal")
	}
	if again.IdempotencyKey() != event.IdempotencyKey() {
		t.Fatal("replay cambió la clave de idempotencia")
	}
}

func TestEvaluateRejectsRiskWithoutATR(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RiskMode = "atr"
	detector, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	result, err := detector.Evaluate([]domain.Kline{testCandle(100, 101, 90, 100.2)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Chosen == nil || result.RejectionReason != "rejected_missing_risk_parameters" {
		t.Fatalf("rechazo de riesgo inesperado: %+v", result)
	}
	if _, ok := result.ToSignalEvent("BTCUSDT", "5m", time.Now()); ok {
		t.Fatal("no debe emitir señal sin parámetros de riesgo")
	}
}

func TestNoLookahead(t *testing.T) {
	candles := []domain.Kline{
		testCandle(100, 101, 90, 100.2),
		testCandle(100, 110, 99, 99.8),
	}
	cfg := DefaultConfig()
	before, _ := detectPattern(DragonflyDoji, 0, candles, cfg)
	candles[1] = testCandle(110, 111, 99, 100)
	candles[1].Open = 110
	after, _ := detectPattern(DragonflyDoji, 0, candles, cfg)
	if before != after {
		t.Fatal("la detección depende de velas futuras")
	}
}

func TestMultipleDetectionsConflictPolicy(t *testing.T) {
	candles := withHistory([]domain.Kline{
		testCandle(110, 111, 85, 90),
		testCandle(91, 101, 90.8, 91.2),
	})
	result, err := Default().Evaluate(candles)
	if err != nil {
		t.Fatal(err)
	}
	if result.Chosen == nil || result.Chosen.ID != GravestoneDoji {
		t.Fatalf("ganador inesperado: %+v", result.Chosen)
	}
	found := false
	for _, detection := range result.Detections {
		if detection.ID == BullishHarami {
			found = true
		}
	}
	if !found {
		t.Fatal("deben registrarse todos los patrones detectados")
	}
	if len(result.Conflicts) != 1 || result.Conflicts[0].Loser != BullishHarami {
		t.Fatalf("conflicto inesperado: %+v", result.Conflicts)
	}
	if result.Conflicts[0].WinnerDirection != domain.DirectionSell || result.Conflicts[0].LoserDirection != domain.DirectionBuy {
		t.Fatal("direcciones del conflicto incorrectas")
	}
}

func TestDirectionOverrideConfigurable(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DirectionOverrides[MorningStar] = domain.DirectionSell
	detector, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	candles := withHistory([]domain.Kline{
		testCandle(110, 111, 99, 100),
		testCandle(96.5, 98, 96, 97),
		testCandle(99, 107, 98.5, 106),
	})
	result, err := detector.Evaluate(candles)
	if err != nil {
		t.Fatal(err)
	}
	if result.Chosen == nil || result.Chosen.ID != MorningStar || result.Chosen.Direction != domain.DirectionSell {
		t.Fatalf("override no aplicado: %+v", result.Chosen)
	}
}

func TestEvaluateUsesConfiguredLookback(t *testing.T) {
	result, err := Default().Evaluate(withHistory([]domain.Kline{
		testCandle(110, 111, 99, 100),
		testCandle(96.5, 98, 96, 97),
		testCandle(99, 107, 98.5, 106),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if result.Bars != 3 {
		t.Fatalf("Bars = %d, want 3", result.Bars)
	}
}

func TestPercentRiskPlanUsesSignalCloseWithoutATR(t *testing.T) {
	result, err := Default().Evaluate([]domain.Kline{testCandle(100, 101, 90, 100.2)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Chosen == nil || result.Risk == nil || result.RejectionReason != "" {
		t.Fatalf("evaluación incompleta: %+v", result)
	}
	entry := 100.2
	wantStop := entry * (1 - 0.0015)
	wantTarget := entry * (1 + 0.003)
	if mathAbs(result.Risk.StopLoss-wantStop) > 1e-9 || mathAbs(result.Risk.TakeProfit-wantTarget) > 1e-9 {
		t.Fatalf("riesgo porcentual inesperado: %+v", result.Risk)
	}
	if result.Risk.StopSource != "percent" || result.Risk.ATR != 0 {
		t.Fatalf("origen de stop inesperado: %+v", result.Risk)
	}
	event, ok := result.ToSignalEvent("BTCUSDT", "5m", time.Now())
	if !ok || event.Meta["risk_mode"] != "percent" {
		t.Fatalf("señal sin modo porcentual: %+v", event.Meta)
	}
}

func TestPercentRiskRejectsTargetBelowMinRR(t *testing.T) {
	cfg := DefaultConfig()
	cfg.TakeProfitPct = 0.0029
	if _, err := New(cfg); err == nil {
		t.Fatal("configuración con R/R inferior al mínimo aceptada")
	}
}

func TestInvalidConfigRejected(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RiskMode = "atr"
	cfg.ATRPeriod = 1
	if _, err := New(cfg); err == nil {
		t.Fatal("configuración inválida aceptada")
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
