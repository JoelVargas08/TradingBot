package candlestickpatterns

import (
	"math"

	"tradingview-bot/internal/domain"
)

func detectPattern(id PatternID, idx int, candles []domain.Kline, cfg Config) (bool, map[string]float64) {
	if idx < 0 || idx >= len(candles) {
		return false, nil
	}
	current := candles[idx]
	switch id {
	case DragonflyDoji:
		return detectDragonflyDoji(current, cfg)
	case GravestoneDoji:
		return detectGravestoneDoji(current, cfg)
	case Hammer:
		return detectHammer(candles, idx, cfg)
	case HangingMan:
		return detectHangingMan(candles, idx, cfg)
	case BullishHarami:
		return detectHarami(candles, idx, cfg, true)
	case BearishHarami:
		return detectHarami(candles, idx, cfg, false)
	case BullishKicker:
		return detectKicker(candles, idx, cfg, true)
	case BearishKicker:
		return detectKicker(candles, idx, cfg, false)
	case ThreeInsideUp:
		return detectThreeInside(candles, idx, cfg, true)
	case ThreeInsideDown:
		return detectThreeInside(candles, idx, cfg, false)
	case ThreeWhiteSoldiers:
		return detectThreeSoldiers(candles, idx, cfg, true)
	case ThreeBlackCrows:
		return detectThreeSoldiers(candles, idx, cfg, false)
	case ThreeOutsideUp:
		return detectThreeOutside(candles, idx, cfg, true)
	case ThreeOutsideDown:
		return detectThreeOutside(candles, idx, cfg, false)
	case PiercingLine:
		return detectPiercingLine(candles, idx, cfg)
	case DarkCloudCover:
		return detectDarkCloudCover(candles, idx, cfg)
	case BullishAbandonedBaby:
		return detectAbandonedBaby(candles, idx, cfg)
	case MorningStar:
		return detectMorningStar(candles, idx, cfg)
	}
	return false, nil
}

func detectDragonflyDoji(k domain.Kline, cfg Config) (bool, map[string]float64) {
	m := metricsOf(k)
	if !m.Valid {
		return false, nil
	}
	bodyRatio := m.Body / m.Range
	lowerRatio := m.Lower / m.Range
	upperRatio := m.Upper / m.Range
	lowerMin := math.Max(0, 1-2*cfg.ShadowTinyRatio)
	ok := bodyRatio <= cfg.DojiBodyRatio && lowerRatio >= lowerMin && upperRatio <= cfg.ShadowTinyRatio
	return ok, params(map[string]float64{
		"body_ratio": bodyRatio, "lower_ratio": lowerRatio,
		"upper_ratio": upperRatio, "lower_min": lowerMin,
	})
}

func detectGravestoneDoji(k domain.Kline, cfg Config) (bool, map[string]float64) {
	m := metricsOf(k)
	if !m.Valid {
		return false, nil
	}
	bodyRatio := m.Body / m.Range
	upperRatio := m.Upper / m.Range
	lowerRatio := m.Lower / m.Range
	upperMin := math.Max(0, 1-2*cfg.ShadowTinyRatio)
	ok := bodyRatio <= cfg.DojiBodyRatio && upperRatio >= upperMin && lowerRatio <= cfg.ShadowTinyRatio
	return ok, params(map[string]float64{
		"body_ratio": bodyRatio, "upper_ratio": upperRatio,
		"lower_ratio": lowerRatio, "upper_min": upperMin,
	})
}

func hammerShape(k domain.Kline, cfg Config) (bool, map[string]float64) {
	m := metricsOf(k)
	if !m.Valid {
		return false, nil
	}
	bodyRatio := m.Body / m.Range
	lowerRatio := m.Lower / m.Range
	upperRatio := m.Upper / m.Range
	topRatio := (math.Max(k.Open, k.Close) - k.Low) / m.Range
	ok := bodyRatio <= cfg.HammerBodyMaxRatio &&
		lowerRatio >= cfg.HammerLowerRatio &&
		upperRatio <= cfg.HammerUpperRatio &&
		topRatio >= 0.70
	return ok, params(map[string]float64{
		"body_ratio": bodyRatio, "lower_ratio": lowerRatio,
		"upper_ratio": upperRatio, "top_ratio": topRatio,
	})
}

func detectHammer(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	ok, p := hammerShape(candles[idx], cfg)
	if !ok {
		return false, p
	}
	trend := trendBias(candles, idx, cfg.TrendLookback, cfg.TrendEpsilonPct)
	p["trend_bias"] = float64(trend)
	return cfg.TrendLookback == 0 || trend == -1, p
}

func detectHangingMan(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	ok, p := hammerShape(candles[idx], cfg)
	if !ok {
		return false, p
	}
	trend := trendBias(candles, idx, cfg.TrendLookback, cfg.TrendEpsilonPct)
	p["trend_bias"] = float64(trend)
	return cfg.TrendLookback == 0 || trend == 1, p
}

func detectHarami(candles []domain.Kline, idx int, cfg Config, bullish bool) (bool, map[string]float64) {
	if idx < 1 {
		return false, nil
	}
	prev, current := candles[idx-1], candles[idx]
	mp, mc := metricsOf(prev), metricsOf(current)
	ok := bodyFitsInside(prev, current, cfg.HaramiBodyRatio) &&
		((bullish && mp.Bearish && mc.Bullish) || (!bullish && mp.Bullish && mc.Bearish))
	bodyRatio := 0.0
	if mp.Body > 0 {
		bodyRatio = mc.Body / mp.Body
	}
	return ok, params(map[string]float64{"body_ratio": bodyRatio, "max_ratio": cfg.HaramiBodyRatio})
}

func detectKicker(candles []domain.Kline, idx int, cfg Config, bullish bool) (bool, map[string]float64) {
	if idx < 1 {
		return false, nil
	}
	prev, current := candles[idx-1], candles[idx]
	mp, mc := metricsOf(prev), metricsOf(current)
	if !mp.Valid || !mc.Valid || mp.Body <= 0 || mc.Body <= 0 {
		return false, nil
	}
	gap := 0.0
	ok := false
	if bullish {
		gap = current.Open - prev.Close
		ok = mp.Bearish && mc.Bullish && gap > 0 && gap >= cfg.KickerGapRatio*mp.Body
	} else {
		gap = prev.Close - current.Open
		ok = mp.Bullish && mc.Bearish && gap > 0 && gap >= cfg.KickerGapRatio*mp.Body
	}
	return ok, params(map[string]float64{"gap": gap, "min_gap": cfg.KickerGapRatio * mp.Body})
}

func detectThreeInside(candles []domain.Kline, idx int, cfg Config, bullish bool) (bool, map[string]float64) {
	if idx < 2 {
		return false, nil
	}
	first, second, third := candles[idx-2], candles[idx-1], candles[idx]
	m3 := metricsOf(third)
	harami := bodyFitsInside(first, second, cfg.HaramiBodyRatio) && m3.Valid
	ok := false
	if bullish {
		ok = harami && metricsOf(second).Bullish && m3.Bullish && third.Close > second.High
	} else {
		ok = harami && metricsOf(second).Bearish && m3.Bearish && third.Close < second.Low
	}
	return ok, params(map[string]float64{"harami_max_ratio": cfg.HaramiBodyRatio, "third_close": third.Close})
}

func detectThreeSoldiers(candles []domain.Kline, idx int, cfg Config, bullish bool) (bool, map[string]float64) {
	if idx < 2 {
		return false, nil
	}
	ok := true
	for j := idx - 2; j <= idx; j++ {
		m := metricsOf(candles[j])
		if !m.Valid || m.Range <= 0 || m.Body/m.Range < cfg.ThreeBodyMinRatio {
			ok = false
			break
		}
		if bullish {
			if !m.Bullish || m.Upper > m.Body*0.4 {
				ok = false
				break
			}
		} else if !m.Bearish || m.Lower > m.Body*0.4 {
			ok = false
			break
		}
		if j > idx-2 {
			prev := candles[j-1]
			if bullish {
				if candles[j].Close <= prev.Close || candles[j].Open < prev.Open || candles[j].Open > prev.Close {
					ok = false
					break
				}
			} else if candles[j].Close >= prev.Close || candles[j].Open > prev.Open || candles[j].Open < prev.Close {
				ok = false
				break
			}
		}
	}
	return ok, params(map[string]float64{"min_body_ratio": cfg.ThreeBodyMinRatio, "bars": 3})
}

func detectThreeOutside(candles []domain.Kline, idx int, cfg Config, bullish bool) (bool, map[string]float64) {
	if idx < 2 {
		return false, nil
	}
	first, second, third := candles[idx-2], candles[idx-1], candles[idx]
	engulfing := engulfs(second, first)
	m2, m3 := metricsOf(second), metricsOf(third)
	ok := false
	if bullish {
		ok = engulfing && m2.Bullish && metricsOf(first).Bearish && m3.Bullish && third.Close > second.High
	} else {
		ok = engulfing && m2.Bearish && metricsOf(first).Bullish && m3.Bearish && third.Close < second.Low
	}
	return ok, params(map[string]float64{"third_close": third.Close, "bars": 3})
}

func detectPiercingLine(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	if idx < 1 {
		return false, nil
	}
	prev, current := candles[idx-1], candles[idx]
	mp, mc := metricsOf(prev), metricsOf(current)
	ok := mp.Valid && mc.Valid && mp.Bearish && mc.Bullish &&
		current.Open < prev.Low && current.Close > bodyMidpoint(prev) && current.Close < prev.Open
	return ok, params(map[string]float64{"midpoint": bodyMidpoint(prev), "third_close": current.Close})
}

func detectDarkCloudCover(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	if idx < 1 {
		return false, nil
	}
	prev, current := candles[idx-1], candles[idx]
	mp, mc := metricsOf(prev), metricsOf(current)
	ok := mp.Valid && mc.Valid && mp.Bullish && mc.Bearish &&
		current.Open > prev.High && current.Close < bodyMidpoint(prev) && current.Close > prev.Open
	return ok, params(map[string]float64{"midpoint": bodyMidpoint(prev), "third_close": current.Close})
}

func detectAbandonedBaby(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	if idx < 2 {
		return false, nil
	}
	first, middle, third := candles[idx-2], candles[idx-1], candles[idx]
	mm, m3 := metricsOf(middle), metricsOf(third)
	if !mm.Valid || !m3.Valid {
		return false, nil
	}
	gapDown := first.Low > middle.High && (first.Low-middle.High)/first.Low >= cfg.StarGapRatio
	gapUp := third.Open > middle.High && (third.Open-middle.High)/third.Open >= cfg.StarGapRatio
	doji := mm.Body/mm.Range <= cfg.DojiBodyRatio
	ok := metricsOf(first).Bearish && m3.Bullish && doji && gapDown && gapUp
	return ok, params(map[string]float64{
		"gap_down": first.Low - middle.High, "gap_up": third.Open - middle.High,
		"body_ratio": mm.Body / mm.Range, "min_gap_ratio": cfg.StarGapRatio,
	})
}

func detectMorningStar(candles []domain.Kline, idx int, cfg Config) (bool, map[string]float64) {
	if idx < 2 {
		return false, nil
	}
	first, middle, third := candles[idx-2], candles[idx-1], candles[idx]
	m1, mm, m3 := metricsOf(first), metricsOf(middle), metricsOf(third)
	if !m1.Valid || !mm.Valid || !m3.Valid {
		return false, nil
	}
	gapDown := first.Low > middle.High && (first.Low-middle.High)/first.Low >= cfg.StarGapRatio
	smallBody := mm.Body/mm.Range <= cfg.StarSmallBodyRatio
	ok := m1.Bearish && gapDown && smallBody && m3.Bullish && third.Close > bodyMidpoint(first)
	return ok, params(map[string]float64{
		"gap_down": first.Low - middle.High, "body_ratio": mm.Body / mm.Range,
		"min_gap_ratio": cfg.StarGapRatio, "first_midpoint": bodyMidpoint(first),
	})
}
