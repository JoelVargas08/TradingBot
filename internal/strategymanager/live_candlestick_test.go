package strategymanager

import (
	"context"
	"testing"
	"time"

	"tradingview-bot/internal/candlestickpatterns"
	"tradingview-bot/internal/domain"
)

type candlestickRecorderMock struct {
	calls   int
	status  string
	key     string
	pattern string
}

func (r *candlestickRecorderMock) RecordDetection(ctx context.Context, symbol, timeframe string, result candlestickpatterns.Result, signalKey, status, reason string) error {
	r.calls++
	r.status = status
	r.key = signalKey
	if result.Chosen != nil {
		r.pattern = string(result.Chosen.ID)
	}
	return nil
}

func candlestickHistory() []domain.Kline {
	candles := make([]domain.Kline, 0, 15)
	for i := 0; i < 14; i++ {
		candles = append(candles, domain.Kline{
			Symbol: "BTCUSDT", Timeframe: "5m", Start: time.Unix(1700000000, int64(i)*300000).UTC(),
			Open: 100, High: 100.5, Low: 99.5, Close: 100, Volume: 1, Closed: true,
		})
	}
	candles = append(candles, domain.Kline{
		Symbol: "BTCUSDT", Timeframe: "5m", Start: time.Unix(1700000000, 14*300000).UTC(),
		Open: 100, High: 101, Low: 90, Close: 100.2, Volume: 1, Closed: true,
	})
	return candles
}

func TestLiveEngineCandlestickPublishesPaperSignal(t *testing.T) {
	candles := candlestickHistory()
	src := &liveCandleSource{candles: candles}
	pub := &livePublisher{}
	recorder := &candlestickRecorderMock{}
	e := NewLiveEngine(src, nil, pub).SetCandlestickRecorder(recorder)
	if err := e.SetSelection(candlestickpatterns.StrategyID, "BTCUSDT", "5m"); err != nil {
		t.Fatal(err)
	}
	if err := e.OnCandle(context.Background(), candles[len(candles)-1]); err != nil {
		t.Fatal(err)
	}
	if len(pub.events) != 1 {
		t.Fatalf("events = %d, want 1", len(pub.events))
	}
	event := pub.events[0]
	if event.StrategyID != candlestickpatterns.StrategyID || event.Direction != domain.DirectionBuy {
		t.Fatalf("evento inesperado: %+v", event)
	}
	if event.Meta[domain.MetaKeySetup] != string(candlestickpatterns.DragonflyDoji) {
		t.Fatalf("setup inesperado: %v", event.Meta[domain.MetaKeySetup])
	}
	if _, ok := event.Meta[domain.MetaKeyStopLoss]; !ok {
		t.Fatal("falta stop loss")
	}
	if recorder.calls != 1 || recorder.status != "accepted" || recorder.pattern != string(candlestickpatterns.DragonflyDoji) {
		t.Fatalf("recorder = %+v", recorder)
	}
}

func TestLiveEngineCandlestickReplayDedupe(t *testing.T) {
	candles := candlestickHistory()
	src := &liveCandleSource{candles: candles}
	pub := &livePublisher{}
	e := NewLiveEngine(src, nil, pub)
	if err := e.SetSelection(candlestickpatterns.StrategyID, "BTCUSDT", "5m"); err != nil {
		t.Fatal(err)
	}
	last := candles[len(candles)-1]
	for i := 0; i < 2; i++ {
		if err := e.OnCandle(context.Background(), last); err != nil {
			t.Fatal(err)
		}
	}
	if len(pub.events) != 1 {
		t.Fatalf("events = %d, want 1", len(pub.events))
	}
}
