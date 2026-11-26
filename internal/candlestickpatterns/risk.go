package candlestickpatterns

import (
	"math"

	"tradingview-bot/internal/domain"
)

type RiskPlan struct {
	StopLoss   float64
	TakeProfit float64
	ATR        float64
	StopSource string
}

func ATR(candles []domain.Kline, idx, period int) (float64, bool) {
	if period < 2 || idx < period-1 || idx >= len(candles) {
		return 0, false
	}
	sum := 0.0
	for j := idx - period + 1; j <= idx; j++ {
		if !candleValid(candles[j]) {
			return 0, false
		}
		tr := candles[j].High - candles[j].Low
		if j > 0 && candleValid(candles[j-1]) {
			tr = math.Max(tr, math.Abs(candles[j].High-candles[j-1].Close))
			tr = math.Max(tr, math.Abs(candles[j].Low-candles[j-1].Close))
		}
		if math.IsNaN(tr) || math.IsInf(tr, 0) || tr <= 0 {
			return 0, false
		}
		sum += tr
	}
	value := sum / float64(period)
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0, false
	}
	return value, true
}

func invalidationWindow(id PatternID) int {
	switch id {
	case DragonflyDoji, GravestoneDoji, Hammer, HangingMan:
		return 1
	default:
		return 3
	}
}

func buildPercentRiskPlan(cfg Config, detection Detection, entry float64) (RiskPlan, bool, string) {
	stopDistance := entry * cfg.StopLossPct
	targetDistance := entry * cfg.TakeProfitPct
	if stopDistance <= 0 || targetDistance <= 0 {
		return RiskPlan{}, false, "rejected_missing_risk_parameters"
	}
	if targetDistance+1e-9 < stopDistance*cfg.RiskReward {
		return RiskPlan{}, false, "rejected_risk_reward_below_min"
	}
	stop := entry - stopDistance
	target := entry + targetDistance
	if detection.Direction == domain.DirectionSell {
		stop = entry + stopDistance
		target = entry - targetDistance
	}
	if stop <= 0 || target <= 0 || (detection.Direction == domain.DirectionBuy && stop >= entry) || (detection.Direction == domain.DirectionSell && stop <= entry) {
		return RiskPlan{}, false, "rejected_missing_risk_parameters"
	}
	if detection.Params == nil {
		detection.Params = map[string]float64{}
	}
	detection.Params["stop_loss_pct"] = cfg.StopLossPct
	detection.Params["take_profit_pct"] = cfg.TakeProfitPct
	detection.Params["stop_loss"] = stop
	detection.Params["take_profit"] = target
	detection.Params["risk_reward"] = targetDistance / stopDistance
	return RiskPlan{StopLoss: stop, TakeProfit: target, StopSource: "percent"}, true, ""
}

func BuildRiskPlan(cfg Config, detection Detection, candles []domain.Kline, idx int) (RiskPlan, bool, string) {
	entry := detection.OHLC.Close
	if entry <= 0 || !detection.Direction.Valid() {
		return RiskPlan{}, false, "rejected_missing_risk_parameters"
	}
	if cfg.EffectiveRiskMode() == "percent" {
		return buildPercentRiskPlan(cfg, detection, entry)
	}
	atrValue, ok := ATR(candles, idx, cfg.ATRPeriod)
	if !ok {
		return RiskPlan{}, false, "rejected_missing_risk_parameters"
	}
	window := invalidationWindow(detection.ID)
	start := idx - window + 1
	if start < 0 {
		start = 0
	}
	stop := 0.0
	for j := start; j <= idx; j++ {
		if !candleValid(candles[j]) {
			return RiskPlan{}, false, "rejected_missing_risk_parameters"
		}
		if j == start {
			if detection.Direction == domain.DirectionBuy {
				stop = candles[j].Low
			} else {
				stop = candles[j].High
			}
			continue
		}
		if detection.Direction == domain.DirectionBuy {
			stop = math.Min(stop, candles[j].Low)
		} else {
			stop = math.Max(stop, candles[j].High)
		}
	}
	minDistance := atrValue * cfg.ATRStopMultiplier
	if detection.Direction == domain.DirectionBuy {
		stop = math.Min(stop, entry-minDistance)
		if stop <= 0 || stop >= entry {
			return RiskPlan{}, false, "rejected_missing_risk_parameters"
		}
	} else {
		stop = math.Max(stop, entry+minDistance)
		if stop <= entry {
			return RiskPlan{}, false, "rejected_missing_risk_parameters"
		}
	}
	distance := math.Abs(entry - stop)
	target := 0.0
	if detection.Direction == domain.DirectionBuy {
		target = entry + distance*cfg.RiskReward
	} else {
		target = entry - distance*cfg.RiskReward
	}
	if math.IsNaN(target) || math.IsInf(target, 0) || target <= 0 {
		return RiskPlan{}, false, "rejected_missing_risk_parameters"
	}
	plan := RiskPlan{
		StopLoss: stop, TakeProfit: target, ATR: atrValue,
		StopSource: "invalidation_atr_floor",
	}
	if detection.Params == nil {
		detection.Params = map[string]float64{}
	}
	detection.Params["atr"] = atrValue
	detection.Params["stop_loss"] = stop
	detection.Params["take_profit"] = target
	detection.Params["risk_reward"] = cfg.RiskReward
	return plan, true, ""
}
