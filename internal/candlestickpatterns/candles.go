package candlestickpatterns

import (
	"math"

	"tradingview-bot/internal/domain"
)

type candleMetrics struct {
	Range   float64
	Body    float64
	Upper   float64
	Lower   float64
	Bullish bool
	Bearish bool
	Valid   bool
}

func candleValid(k domain.Kline) bool {
	values := []float64{k.Open, k.High, k.Low, k.Close}
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return false
		}
	}
	if k.High < k.Low {
		return false
	}
	return k.High >= math.Max(k.Open, k.Close) && k.Low <= math.Min(k.Open, k.Close)
}

func metricsOf(k domain.Kline) candleMetrics {
	m := candleMetrics{Valid: candleValid(k)}
	if !m.Valid {
		return m
	}
	m.Range = k.High - k.Low
	if m.Range <= 0 {
		return m
	}
	m.Body = math.Abs(k.Close - k.Open)
	m.Upper = k.High - math.Max(k.Open, k.Close)
	m.Lower = math.Min(k.Open, k.Close) - k.Low
	m.Bullish = k.Close > k.Open
	m.Bearish = k.Close < k.Open
	return m
}

func trendBias(candles []domain.Kline, idx, lookback int, epsilon float64) int {
	if lookback <= 0 || idx < lookback || idx >= len(candles) {
		return 0
	}
	older := candles[idx-lookback].Close
	latest := candles[idx-1].Close
	if older <= 0 || latest <= 0 || math.IsNaN(older) || math.IsNaN(latest) {
		return 0
	}
	if latest > older*(1+epsilon) {
		return 1
	}
	if latest < older*(1-epsilon) {
		return -1
	}
	return 0
}

func bodyFitsInside(outer, inner domain.Kline, maxRatio float64) bool {
	mo, mi := metricsOf(outer), metricsOf(inner)
	if !mo.Valid || !mi.Valid || mo.Body <= 0 || mi.Body <= 0 {
		return false
	}
	if mi.Body > mo.Body*maxRatio {
		return false
	}
	outerLow := math.Min(outer.Open, outer.Close)
	outerHigh := math.Max(outer.Open, outer.Close)
	innerLow := math.Min(inner.Open, inner.Close)
	innerHigh := math.Max(inner.Open, inner.Close)
	return innerLow > outerLow && innerHigh < outerHigh
}

func engulfs(second, first domain.Kline) bool {
	m1, m2 := metricsOf(first), metricsOf(second)
	if !m1.Valid || !m2.Valid || m1.Body <= 0 || m2.Body <= 0 {
		return false
	}
	firstLow := math.Min(first.Open, first.Close)
	firstHigh := math.Max(first.Open, first.Close)
	secondLow := math.Min(second.Open, second.Close)
	secondHigh := math.Max(second.Open, second.Close)
	return secondLow <= firstLow && secondHigh >= firstHigh && m2.Body >= m1.Body
}

func bodyMidpoint(k domain.Kline) float64 {
	return (k.Open + k.Close) / 2
}

func params(values map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(values))
	for key, value := range values {
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			out[key] = value
		}
	}
	return out
}
