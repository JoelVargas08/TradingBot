package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"tradingview-bot/internal/candlestickpatterns"
	"tradingview-bot/internal/domain"
	"tradingview-bot/internal/store"
)

func candlestickAuditHistory() []domain.Kline {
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

func TestCandlestickAuditReports(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	result, err := candlestickpatterns.Default().Evaluate(candlestickAuditHistory())
	if err != nil {
		t.Fatal(err)
	}
	event, ok := result.ToSignalEvent("BTCUSDT", "5m", time.Now().UTC())
	if !ok {
		t.Fatal("sin señal")
	}
	signalKey, _ := event.Meta["candlestick_signal_key"].(string)
	if err := st.RecordDetection(ctx, "BTCUSDT", "5m", result, signalKey, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	a := &auditSources{
		store:              st,
		now:                time.Now,
		candlestickPrimary: true,
		primarySource:      "PRIMARY_STRATEGY=candlestick-patterns",
		detectionTimeframe: "5m",
	}
	reports := map[string]func(context.Context, string) []string{
		"status":     a.reportCPStatus,
		"patterns":   a.reportCPPatterns,
		"signals":    a.reportCPSignals,
		"rejects":    a.reportCPRejects,
		"trades":     a.reportCPTrades,
		"open":       a.reportCPOpen,
		"health":     a.reportCPHealth,
		"controller": a.reportCPController,
		"stats":      a.reportCPStats,
	}
	for name, build := range reports {
		lines := build(ctx, "5")
		if len(lines) == 0 {
			t.Fatalf("%s sin salida", name)
		}
		joined := strings.Join(lines, " ")
		if strings.Contains(joined, "Error consultando") {
			t.Fatalf("%s devolvió error: %s", name, joined)
		}
	}
	patterns := strings.Join(a.reportCPPatterns(ctx, "5"), " ")
	if !strings.Contains(patterns, string(candlestickpatterns.DragonflyDoji)) {
		t.Fatalf("sin patrón en reporte: %s", patterns)
	}
	stats := strings.Join(a.reportCPStats(ctx, ""), " ")
	if !strings.Contains(stats, "no concluyente") {
		t.Fatalf("falta marca provisional: %s", stats)
	}
	help := strings.Join(a.reportCPHelp(ctx, ""), " ")
	for _, cmd := range []string{"/cpstats", "/cpopen", "/cphealth", "/cpcontroller"} {
		if !strings.Contains(help, cmd) {
			t.Fatalf("ayuda incompleta (%s): %s", cmd, help)
		}
	}
	status := strings.Join(a.reportCPStatus(ctx, ""), " ")
	for _, want := range []string{
		"PRIMARY_STRATEGY=candlestick-patterns",
		"Investing Bulls: disabled_for_entries (candlestick_primary)",
		"Chandelier: disabled",
		"Temporalidad de detección: 5m",
	} {
		if !strings.Contains(status, want) {
			t.Fatalf("/cpstatus sin %q: %s", want, status)
		}
	}
	health := strings.Join(a.reportCPHealth(ctx, ""), " ")
	if !strings.Contains(health, "UNKNOWN/UNVERIFIED") {
		t.Fatalf("/cphealth no declara estado desconocido: %s", health)
	}
	controller := strings.Join(a.reportCPController(ctx, ""), " ")
	if !strings.Contains(controller, "UNKNOWN/UNVERIFIED") || !strings.Contains(controller, "no consulta GitHub") {
		t.Fatalf("/cpcontroller inseguro: %s", controller)
	}
}
