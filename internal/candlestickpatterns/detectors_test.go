package candlestickpatterns

import (
	"testing"
	"time"

	"tradingview-bot/internal/domain"
)

func testCandle(open, high, low, close float64) domain.Kline {
	return domain.Kline{
		Symbol: "BTCUSDT", Timeframe: "5m",
		Start: time.Unix(1700000000, 0), Open: open, High: high,
		Low: low, Close: close, Volume: 1, Closed: true,
	}
}

func TestPositiveDetections(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name    string
		id      PatternID
		idx     int
		candles []domain.Kline
	}{
		{"dragonfly", DragonflyDoji, 0, []domain.Kline{testCandle(100, 101, 90, 100.2)}},
		{"gravestone", GravestoneDoji, 0, []domain.Kline{testCandle(100, 110, 99, 99.8)}},
		{"hammer", Hammer, 3, []domain.Kline{
			testCandle(110.5, 111, 109.5, 110),
			testCandle(108.5, 109, 107.5, 108),
			testCandle(105.5, 106, 104.5, 105),
			testCandle(100.5, 101, 90, 100),
		}},
		{"hanging", HangingMan, 3, []domain.Kline{
			testCandle(90.5, 91, 89.5, 90),
			testCandle(92.5, 93, 91.5, 92),
			testCandle(95.5, 96, 94.5, 95),
			testCandle(100.5, 101, 90, 100),
		}},
		{"bullish_harami", BullishHarami, 1, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(102, 108, 101, 107),
		}},
		{"bearish_harami", BearishHarami, 1, []domain.Kline{
			testCandle(100, 111, 99, 110),
			testCandle(108, 109, 102, 103),
		}},
		{"bullish_kicker", BullishKicker, 1, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(102, 113, 101, 112),
		}},
		{"bearish_kicker", BearishKicker, 1, []domain.Kline{
			testCandle(100, 111, 99, 110),
			testCandle(108, 109, 97, 98),
		}},
		{"three_inside_up", ThreeInsideUp, 2, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(102, 108, 101, 107),
			testCandle(107, 116, 106, 115),
		}},
		{"three_inside_down", ThreeInsideDown, 2, []domain.Kline{
			testCandle(100, 111, 99, 110),
			testCandle(108, 109, 102, 103),
			testCandle(103, 104, 94, 95),
		}},
		{"three_white_soldiers", ThreeWhiteSoldiers, 2, []domain.Kline{
			testCandle(100, 111, 99, 110),
			testCandle(105, 117, 104, 116),
			testCandle(111, 123, 110, 122),
		}},
		{"three_black_crows", ThreeBlackCrows, 2, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(105, 106, 93, 94),
			testCandle(99, 100, 87, 88),
		}},
		{"three_outside_up", ThreeOutsideUp, 2, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(98, 113, 97, 112),
			testCandle(112, 121, 111, 120),
		}},
		{"three_outside_down", ThreeOutsideDown, 2, []domain.Kline{
			testCandle(100, 111, 99, 110),
			testCandle(112, 113, 97, 98),
			testCandle(98, 99, 89, 90),
		}},
		{"piercing", PiercingLine, 1, []domain.Kline{
			testCandle(110, 111, 95, 100),
			testCandle(94, 107, 93, 106),
		}},
		{"abandoned_baby", BullishAbandonedBaby, 2, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(97.65, 98, 97, 97.7),
			testCandle(100, 109, 99.5, 108),
		}},
		{"dark_cloud", DarkCloudCover, 1, []domain.Kline{
			testCandle(100, 115, 99, 110),
			testCandle(116, 117, 103, 104),
		}},
		{"morning_star", MorningStar, 2, []domain.Kline{
			testCandle(110, 111, 99, 100),
			testCandle(97, 98, 96, 96.5),
			testCandle(99, 107, 98.5, 106),
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ok, debug := detectPattern(test.id, test.idx, test.candles, cfg)
			if !ok {
				t.Fatalf("patrón %s no detectado: %v", test.id, debug)
			}
		})
	}
}

func TestNegativeAndNearMisses(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name    string
		id      PatternID
		idx     int
		candles []domain.Kline
	}{
		{"dragonfly_upper_shadow", DragonflyDoji, 0, []domain.Kline{testCandle(100, 110, 90, 100)}},
		{"gravestone_lower_shadow", GravestoneDoji, 0, []domain.Kline{testCandle(100, 110, 90, 100)}},
		{"hammer_uptrend", Hammer, 3, []domain.Kline{
			testCandle(90, 91, 89, 90), testCandle(92, 93, 91, 92), testCandle(95, 96, 94, 95),
			testCandle(100.5, 101, 90, 100),
		}},
		{"hanging_downtrend", HangingMan, 3, []domain.Kline{
			testCandle(110, 111, 109, 110), testCandle(108, 109, 107, 108), testCandle(105, 106, 104, 105),
			testCandle(100.5, 101, 90, 100),
		}},
		{"harami_outside", BullishHarami, 1, []domain.Kline{
			testCandle(110, 111, 99, 100), testCandle(99, 115, 98, 114),
		}},
		{"kicker_no_gap", BullishKicker, 1, []domain.Kline{
			testCandle(110, 111, 99, 100), testCandle(100, 113, 99, 112),
		}},
		{"three_soldiers_descending", ThreeWhiteSoldiers, 2, []domain.Kline{
			testCandle(100, 111, 99, 110), testCandle(105, 117, 104, 116), testCandle(111, 123, 110, 115),
		}},
		{"morning_star_no_gap", MorningStar, 2, []domain.Kline{
			testCandle(110, 111, 99, 100), testCandle(102, 104, 101, 102.5), testCandle(99, 107, 98.5, 106),
		}},
		{"insufficient_history", ThreeInsideUp, 1, []domain.Kline{
			testCandle(110, 111, 99, 100), testCandle(102, 108, 101, 107),
		}},
		{"invalid_candle", DragonflyDoji, 0, []domain.Kline{testCandle(100, 90, 110, 100)}},
		{"zero_range", DragonflyDoji, 0, []domain.Kline{testCandle(100, 100, 100, 100)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ok, _ := detectPattern(test.id, test.idx, test.candles, cfg)
			if ok {
				t.Fatalf("patrón %s no debía detectarse", test.id)
			}
		})
	}
}
