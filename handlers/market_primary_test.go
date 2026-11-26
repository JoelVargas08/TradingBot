package handlers

import (
	"strings"
	"testing"

	"tradingview-bot/internal/ingest"
)

type primaryMessageSender struct {
	messages []string
}

func (s *primaryMessageSender) SendMessage(_ int64, text string) error {
	s.messages = append(s.messages, text)
	return nil
}

func (s *primaryMessageSender) last() string {
	if len(s.messages) == 0 {
		return ""
	}
	return s.messages[len(s.messages)-1]
}

type primaryMarket struct {
	strategy  string
	symbol    string
	timeframe string
	calls     int
}

func (m *primaryMarket) Selection() (string, string, string) {
	return m.strategy, m.symbol, m.timeframe
}

func (m *primaryMarket) SetSelection(strategyID, symbol, timeframe string) error {
	m.calls++
	m.strategy, m.symbol, m.timeframe = strategyID, symbol, timeframe
	return nil
}

func (m *primaryMarket) Status() ingest.MarketStatus {
	return ingest.MarketStatus{Provider: "weex", Symbol: m.symbol, Timeframe: m.timeframe, Connected: true}
}

func primaryCommands() (*MarketCommands, *primaryMessageSender, *primaryMarket) {
	sender := &primaryMessageSender{}
	market := &primaryMarket{strategy: "candlestick-patterns", symbol: "BTCUSDT", timeframe: "5m"}
	cmd := NewMarketCommands(sender, market)
	cmd.SetSelectionGuard(func(strategyID, symbol, timeframe string) error {
		if !strings.EqualFold(strings.TrimSpace(strategyID), "candlestick-patterns") {
			return errPrimaryStrategy
		}
		if tf := strings.ToLower(strings.TrimSpace(timeframe)); tf != "" && tf != "5m" {
			return errPrimaryTimeframe
		}
		return nil
	})
	cmd.SetStatusNote(func() string { return "Estrategia primaria: CANDLESTICK PATTERNS" })
	return cmd, sender, market
}

var (
	errPrimaryStrategy  = &primaryError{"Candlestick Primary activo: estrategia no permitida"}
	errPrimaryTimeframe = &primaryError{"Candlestick Primary activo: la temporalidad debe ser 5m"}
)

type primaryError struct{ msg string }

func (e *primaryError) Error() string { return e.msg }

func TestPrimaryBlocksStrategyChange(t *testing.T) {
	cmd, sender, market := primaryCommands()
	cmd.HandleStrategy(1, "investing-bulls-mtf")
	if market.calls != 0 {
		t.Fatalf("SetSelection llamado %d veces; debía estar bloqueado", market.calls)
	}
	text := sender.last()
	if !strings.Contains(text, "Cambio bloqueado") || !strings.Contains(text, "Candle") {
		t.Fatalf("respuesta inesperada: %s", text)
	}
}

func TestPrimaryAllowsCandlestickAndKeeps5m(t *testing.T) {
	cmd, _, market := primaryCommands()
	cmd.HandleStrategy(1, "candlestick-patterns")
	if market.calls != 1 || market.strategy != "candlestick-patterns" || market.timeframe != "5m" {
		t.Fatalf("selección = %+v calls=%d", market, market.calls)
	}
}

func TestPrimaryBlocksTimeframeChange(t *testing.T) {
	cmd, sender, market := primaryCommands()
	cmd.HandleTimeframe(1, "1h")
	if market.calls != 0 {
		t.Fatalf("SetSelection llamado %d veces; debía estar bloqueado", market.calls)
	}
	if !strings.Contains(sender.last(), "5m") {
		t.Fatalf("respuesta inesperada: %s", sender.last())
	}
}

func TestPrimaryMarketShowsSelector(t *testing.T) {
	cmd, sender, _ := primaryCommands()
	cmd.HandleMarket(1)
	if !strings.Contains(sender.last(), "Estrategia primaria: CANDLESTICK PATTERNS") {
		t.Fatalf("/market sin selector: %s", sender.last())
	}
}
