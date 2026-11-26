package candlestickpatterns

import (
	"fmt"
	"strings"

	"tradingview-bot/internal/domain"
)

type Config struct {
	Version            string
	LookbackBars       int
	DojiBodyRatio      float64
	ShadowTinyRatio    float64
	HammerLowerRatio   float64
	HammerUpperRatio   float64
	HammerBodyMaxRatio float64
	TrendLookback      int
	TrendEpsilonPct    float64
	HaramiBodyRatio    float64
	KickerGapRatio     float64
	ThreeBodyMinRatio  float64
	StarSmallBodyRatio float64
	StarGapRatio       float64
	ATRPeriod          int
	ATRStopMultiplier  float64
	RiskReward         float64
	RiskMode           string
	StopLossPct        float64
	TakeProfitPct      float64
	DirectionOverrides map[PatternID]domain.Direction
	Priority           []PatternID
}

func DefaultConfig() Config {
	return Config{
		Version:            Version,
		LookbackBars:       3,
		DojiBodyRatio:      0.10,
		ShadowTinyRatio:    0.10,
		HammerLowerRatio:   0.50,
		HammerUpperRatio:   0.15,
		HammerBodyMaxRatio: 0.35,
		TrendLookback:      3,
		TrendEpsilonPct:    0.0005,
		HaramiBodyRatio:    0.60,
		KickerGapRatio:     0.10,
		ThreeBodyMinRatio:  0.40,
		StarSmallBodyRatio: 0.30,
		StarGapRatio:       0.001,
		ATRPeriod:          14,
		ATRStopMultiplier:  1.0,
		RiskReward:         2.0,
		RiskMode:           "percent",
		StopLossPct:        0.0015,
		TakeProfitPct:      0.003,
		DirectionOverrides: map[PatternID]domain.Direction{},
		Priority:           append([]PatternID(nil), AllPatternIDs...),
	}
}

// EffectiveRiskMode mantiene compatibilidad con configuraciones previas, donde
// el único modo disponible era ATR.
func (c Config) EffectiveRiskMode() string {
	mode := strings.ToLower(strings.TrimSpace(c.RiskMode))
	if mode == "" {
		return "atr"
	}
	return mode
}

func (c Config) Validate() error {
	if c.Version == "" {
		return fmt.Errorf("versión de configuración requerida")
	}
	if c.LookbackBars <= 0 {
		return fmt.Errorf("LookbackBars debe ser mayor que 0")
	}
	mode := c.EffectiveRiskMode()
	if mode != "percent" && mode != "atr" {
		return fmt.Errorf("RiskMode inválido: %s", mode)
	}
	if mode == "percent" {
		if c.StopLossPct <= 0 || c.StopLossPct >= 1 {
			return fmt.Errorf("StopLossPct debe estar entre 0 y 1")
		}
		if c.TakeProfitPct <= 0 || c.TakeProfitPct >= 1 {
			return fmt.Errorf("TakeProfitPct debe estar entre 0 y 1")
		}
		if c.TakeProfitPct+1e-9 < c.StopLossPct*c.RiskReward {
			return fmt.Errorf("TakeProfitPct no alcanza el R/R mínimo configurado")
		}
	}
	ratios := map[string]float64{
		"DojiBodyRatio": c.DojiBodyRatio, "ShadowTinyRatio": c.ShadowTinyRatio,
		"HammerLowerRatio": c.HammerLowerRatio, "HammerUpperRatio": c.HammerUpperRatio,
		"HammerBodyMaxRatio": c.HammerBodyMaxRatio, "TrendEpsilonPct": c.TrendEpsilonPct,
		"HaramiBodyRatio": c.HaramiBodyRatio, "KickerGapRatio": c.KickerGapRatio,
		"ThreeBodyMinRatio": c.ThreeBodyMinRatio, "StarSmallBodyRatio": c.StarSmallBodyRatio,
		"StarGapRatio": c.StarGapRatio, "ATRStopMultiplier": c.ATRStopMultiplier,
		"RiskReward": c.RiskReward,
	}
	for name, value := range ratios {
		if value <= 0 {
			return fmt.Errorf("%s debe ser mayor que 0", name)
		}
	}
	if c.DojiBodyRatio >= 1 || c.ShadowTinyRatio >= 1 || c.HaramiBodyRatio >= 1 || c.StarSmallBodyRatio >= 1 {
		return fmt.Errorf("ratios de cuerpo deben ser menores que 1")
	}
	if c.TrendLookback < 0 {
		return fmt.Errorf("TrendLookback no puede ser negativo")
	}
	if mode == "atr" && c.ATRPeriod < 2 {
		return fmt.Errorf("ATRPeriod debe ser al menos 2")
	}
	seen := map[PatternID]bool{}
	known := map[PatternID]bool{}
	for _, id := range AllPatternIDs {
		known[id] = true
	}
	for _, id := range c.Priority {
		if !known[id] {
			return fmt.Errorf("patrón desconocido en prioridad: %s", id)
		}
		if seen[id] {
			return fmt.Errorf("patrón duplicado en prioridad: %s", id)
		}
		seen[id] = true
	}
	for id, dir := range c.DirectionOverrides {
		if !known[id] {
			return fmt.Errorf("patrón desconocido en DirectionOverrides: %s", id)
		}
		if !dir.Valid() {
			return fmt.Errorf("dirección inválida para %s: %s", id, dir)
		}
	}
	return nil
}

func (c Config) DirectionFor(id PatternID, base domain.Direction) domain.Direction {
	if override, ok := c.DirectionOverrides[id]; ok {
		return override
	}
	return base
}

func (c Config) OrderedPatternIDs() []PatternID {
	if len(c.Priority) == 0 {
		return append([]PatternID(nil), AllPatternIDs...)
	}
	return append([]PatternID(nil), c.Priority...)
}
