package candlestickpatterns

import (
	"fmt"
	"time"

	"tradingview-bot/internal/domain"
)

const (
	StrategyID = "candlestick-patterns"
	Version    = "1.0.0"
)

type PatternID string

const (
	DragonflyDoji        PatternID = "dragonfly_doji"
	GravestoneDoji       PatternID = "gravestone_doji"
	BullishHarami        PatternID = "bullish_harami"
	Hammer               PatternID = "hammer"
	HangingMan           PatternID = "hanging_man"
	BullishKicker        PatternID = "bullish_kicker"
	BearishHarami        PatternID = "bearish_harami"
	ThreeInsideUp        PatternID = "three_inside_up"
	ThreeInsideDown      PatternID = "three_inside_down"
	BearishKicker        PatternID = "bearish_kicker"
	ThreeWhiteSoldiers   PatternID = "three_white_soldiers"
	ThreeBlackCrows      PatternID = "three_black_crows"
	ThreeOutsideUp       PatternID = "three_outside_up"
	ThreeOutsideDown     PatternID = "three_outside_down"
	PiercingLine         PatternID = "piercing_line"
	BullishAbandonedBaby PatternID = "bullish_abandoned_baby"
	DarkCloudCover       PatternID = "dark_cloud_cover"
	MorningStar          PatternID = "morning_star"
)

var AllPatternIDs = []PatternID{
	DragonflyDoji, GravestoneDoji, BullishHarami, Hammer, HangingMan,
	BullishKicker, BearishHarami, ThreeInsideUp, ThreeInsideDown, BearishKicker,
	ThreeWhiteSoldiers, ThreeBlackCrows, ThreeOutsideUp, ThreeOutsideDown,
	PiercingLine, BullishAbandonedBaby, DarkCloudCover, MorningStar,
}

type OHLC struct {
	Open  float64
	High  float64
	Low   float64
	Close float64
}

type Detection struct {
	ID        PatternID
	Direction domain.Direction
	BarTS     time.Time
	OHLC      OHLC
	Params    map[string]float64
}

func (d Detection) Key() string {
	return fmt.Sprintf("%s|%d|%v|%s", d.ID, d.BarTS.UnixMilli(), d.OHLC.Open, d.Direction)
}

func (d Detection) Label() string {
	return string(d.ID)
}
