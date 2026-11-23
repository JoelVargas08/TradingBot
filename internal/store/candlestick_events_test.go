package store

import (
	"context"
	"testing"
	"time"

	"tradingview-bot/internal/candlestickpatterns"
	"tradingview-bot/internal/domain"
)

func candlestickTestHistory() []domain.Kline {
	candles := make([]domain.Kline, 0, 15)
	for i := 0; i < 14; i++ {
		candles = append(candles, domain.Kline{
			Symbol: "BTCUSDT", Timeframe: "5m", Start: time.Unix(1700000000, int64(i)*300000),
			Open: 100, High: 100.5, Low: 99.5, Close: 100, Volume: 1, Closed: true,
		})
	}
	candles = append(candles, domain.Kline{
		Symbol: "BTCUSDT", Timeframe: "5m", Start: time.Unix(1700000000, 14*300000),
		Open: 100, High: 101, Low: 90, Close: 100.2, Volume: 1, Closed: true,
	})
	return candles
}

func TestRecordCandlestickDetectionAndSignal(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	result, err := candlestickpatterns.Default().Evaluate(candlestickTestHistory())
	if err != nil {
		t.Fatal(err)
	}
	event, ok := result.ToSignalEvent("BTCUSDT", "5m", time.Now().UTC())
	if !ok {
		t.Fatal("sin señal")
	}
	signalKey, _ := event.Meta["candlestick_signal_key"].(string)
	if err := s.RecordDetection(ctx, "BTCUSDT", "5m", result, signalKey, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDetection(ctx, "BTCUSDT", "5m", result, signalKey, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	detections, err := s.RecentCandlestickDetections(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(detections) != 1 {
		t.Fatalf("detecciones = %d, want 1", len(detections))
	}
	if detections[0].PatternID != string(candlestickpatterns.DragonflyDoji) {
		t.Fatalf("patrón = %s", detections[0].PatternID)
	}
	signals, err := s.RecentCandlestickSignals(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0].Status != "accepted" {
		t.Fatalf("señales = %+v", signals)
	}
	stats, err := s.CandlestickStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Detections != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	byPattern, err := s.CandlestickPatternStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(byPattern) != 1 || byPattern[0].PatternID != string(candlestickpatterns.DragonflyDoji) {
		t.Fatalf("stats por patrón = %+v", byPattern)
	}
}

func TestCandlestickRejectionAndPositionLink(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	result, err := candlestickpatterns.Default().Evaluate(candlestickTestHistory())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDetection(ctx, "BTCUSDT", "5m", result, "", "rejected", "rejected_missing_risk_parameters"); err != nil {
		t.Fatal(err)
	}
	rejections, err := s.CandlestickRejections(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rejections) != 1 || rejections[0].Reason != "rejected_missing_risk_parameters" {
		t.Fatalf("rechazos = %+v", rejections)
	}
	id, err := s.OpenPosition(ctx, domain.Position{
		StrategyID: candlestickpatterns.StrategyID, Symbol: "BTCUSDT", Timeframe: "5m",
		Side: domain.DirectionBuy, EntryTS: time.Now(), EntryPrice: 100.2,
		StopLoss: 99, TakeProfit: 102.4, Quantity: 1, RiskAmount: 1, Status: domain.PositionOpen,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkCandlestickPosition(ctx, id, rejections[0].SignalKey, rejections[0].DetectionKey, 100.2); err != nil {
		t.Fatal(err)
	}
	trades, err := s.CandlestickTrades(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].PositionID != id {
		t.Fatalf("trades = %+v", trades)
	}
}
