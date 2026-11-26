package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"tradingview-bot/internal/domain"
)

const cpMinSamples = 100

func cpLimit(args string) int {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return 20
	}
	n, err := strconv.Atoi(fields[0])
	if err != nil || n <= 0 {
		return 20
	}
	if n > 100 {
		return 100
	}
	return n
}

func cpClip(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

func cpDirectionIcon(direction string) string {
	switch direction {
	case "buy":
		return "🟢 BUY"
	case "sell":
		return "🔴 SELL"
	default:
		return "▫️ " + strings.ToUpper(direction)
	}
}

func cpHelpText() string {
	return strings.Join([]string{
		"<b>CANDLESTICK PATTERNS — COMANDOS</b>",
		"/cpstatus — estado de la estrategia y muestra acumulada",
		"/cppatterns [n] — últimos patrones detectados",
		"/cpsignals [n] — últimas señales BUY/SELL y su estado",
		"/cprejects [n] — razones de rechazo",
		"/cptrades [n] — operaciones PAPER vinculadas",
		"/cpopen — posiciones Candlestick abiertas",
		"/cphealth — salud separada de feed/estrategia/controlador",
		"/cpcontroller — estado del controlador GitHub (UNKNOWN si no se consulta)",
		"/cpstats — métricas globales y por patrón",
		"Todos son de solo lectura. No inician sesión ni crean operaciones.",
	}, "\n")
}

func (a *auditSources) reportCPHelp(context.Context, string) []string {
	return splitTelegram(cpHelpText(), 0)
}

func (a *auditSources) reportCPStatus(ctx context.Context, _ string) []string {
	if a.store == nil {
		return noStore()
	}
	lines := []string{"<b>CANDLESTICK PATTERNS — ESTADO</b>", fmt.Sprintf("Zona: %s", auditZoneName)}
	version := "sin señales aún"
	signals, err := a.store.RecentCandlestickSignals(ctx, 1)
	if err == nil && len(signals) > 0 && strings.TrimSpace(signals[0].Version) != "" {
		version = signals[0].Version
	}
	stats, statsErr := a.store.CandlestickStats(ctx)
	sessionState := "no disponible"
	if a.session != nil {
		sessionState = a.session()
	}
	sampleLabel := labelWarn
	if stats.Trades >= cpMinSamples {
		sampleLabel = labelOK
	}
	lines = append(lines, "Estrategia: candlestick-patterns")
	if a.candlestickPrimary {
		lines = append(lines,
			fmt.Sprintf("PRIMARY_STRATEGY=candlestick-patterns (%s)", esc(a.primarySource)),
			"Investing Bulls: disabled_for_entries (candlestick_primary)",
			"Chandelier: disabled",
			fmt.Sprintf("Temporalidad de detección: %s", esc(a.detectionTimeframe)),
		)
	}
	lines = append(lines,
		fmt.Sprintf("Versión: %s", esc(version)),
		"Modo: PAPER exclusivo; sin ruta LIVE",
		fmt.Sprintf("Sesión: %s", esc(sessionState)),
		fmt.Sprintf("Detecciones: %d | aceptadas: %d | rechazadas: %d", stats.Detections, stats.Accepted, stats.Rejected),
		fmt.Sprintf("Operaciones cerradas: %d/%d %s", stats.Trades, cpMinSamples, statusIcon(sampleLabel)),
	)
	if stats.Trades < cpMinSamples {
		lines = append(lines, "⚪ Métricas provisionales: no concluyentes.")
	}
	if statsErr != nil {
		lines = append(lines, "🔴 Error consultando estadísticas: "+esc(statsErr.Error()))
	}
	return lines
}

func (a *auditSources) reportCPPatterns(ctx context.Context, args string) []string {
	if a.store == nil {
		return noStore()
	}
	rows, err := a.store.RecentCandlestickDetections(ctx, cpLimit(args))
	if err != nil {
		return []string{"🔴 Error consultando detecciones: " + esc(err.Error())}
	}
	if len(rows) == 0 {
		return []string{"⚪ Sin patrones detectados."}
	}
	lines := []string{"<b>CANDLESTICK — ÚLTIMOS PATRONES</b>"}
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf(
			"%s %s | %s | %s %s | O %.4f H %.4f L %.4f C %.4f | params %s",
			statusIcon(labelOK), auditTime(row.BarTS, a.zone()), cpDirectionIcon(row.Direction),
			esc(row.PatternID), esc(row.Symbol+" "+row.Timeframe),
			row.Open, row.High, row.Low, row.Close, esc(cpClip(row.Params, 160))))
	}
	return lines
}

func (a *auditSources) reportCPSignals(ctx context.Context, args string) []string {
	if a.store == nil {
		return noStore()
	}
	rows, err := a.store.RecentCandlestickSignals(ctx, cpLimit(args))
	if err != nil {
		return []string{"🔴 Error consultando señales: " + esc(err.Error())}
	}
	if len(rows) == 0 {
		return []string{"⚪ Sin señales registradas."}
	}
	lines := []string{"<b>CANDLESTICK — ÚLTIMAS SEÑALES</b>"}
	for _, row := range rows {
		label := labelOK
		if row.Status != "accepted" {
			label = labelWarn
		}
		lines = append(lines, fmt.Sprintf(
			"%s %s | %s | %s | %s %s | SL %.4f TP %.4f | exec=%s pos=%d | %s",
			statusIcon(label), auditTime(row.CreatedAt, a.zone()), cpDirectionIcon(row.Direction),
			esc(row.PatternID), esc(row.Symbol), esc(row.Timeframe), row.StopLoss, row.TakeProfit,
			esc(row.ExecutionStatus), row.PositionID,
			esc(cpClip(row.ExecutionReason+" "+row.Reason, 100))))
	}
	return lines
}

func (a *auditSources) reportCPRejects(ctx context.Context, args string) []string {
	if a.store == nil {
		return noStore()
	}
	rows, err := a.store.CandlestickRejections(ctx, cpLimit(args))
	if err != nil {
		return []string{"🔴 Error consultando rechazos: " + esc(err.Error())}
	}
	if len(rows) == 0 {
		return []string{"🟢 Sin rechazos registrados."}
	}
	lines := []string{"<b>CANDLESTICK — RECHAZOS</b>"}
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf(
			"%s %s | %s | %s %s | %s",
			statusIcon(labelWarn), auditTime(row.CreatedAt, a.zone()), esc(row.PatternID),
			esc(row.Symbol), esc(row.Timeframe), esc(row.Reason)))
	}
	return lines
}

func (a *auditSources) reportCPTrades(ctx context.Context, args string) []string {
	if a.store == nil {
		return noStore()
	}
	rows, err := a.store.CandlestickTrades(ctx, cpLimit(args))
	if err != nil {
		return []string{"🔴 Error consultando operaciones: " + esc(err.Error())}
	}
	if len(rows) == 0 {
		return []string{"⚪ Sin operaciones PAPER vinculadas."}
	}
	lines := []string{"<b>CANDLESTICK — OPERACIONES PAPER</b>"}
	for _, row := range rows {
		exit := "abierta"
		if !row.ExitTS.IsZero() {
			exit = auditTime(row.ExitTS, a.zone())
		}
		lines = append(lines, fmt.Sprintf(
			"#%d %s | %s | %s %s | SL %.4f TP %.4f | entry %s %.4f | exit %s %.4f %s | fees %.4f slip %.4f | PnL %.4f",
			row.PositionID, cpDirectionIcon(row.Side), esc(row.PatternID), esc(row.Symbol), esc(row.Timeframe),
			row.StopLoss, row.TakeProfit,
			auditTime(row.EntryTS, a.zone()), row.EntryPrice, exit, row.ExitPrice, esc(row.ExitReason),
			row.Fees, row.Slippage, row.NetPnL))
	}
	return lines
}

func (a *auditSources) reportCPOpen(ctx context.Context, _ string) []string {
	if a.store == nil {
		return noStore()
	}
	open, err := a.store.OpenPositions(ctx)
	if err != nil {
		return []string{"🔴 Error consultando posiciones abiertas: " + esc(err.Error())}
	}
	lines := []string{"<b>CANDLESTICK — POSICIONES ABIERTAS</b>"}
	found := false
	for _, p := range open {
		if p.StrategyID != domain.StrategyCandlestick {
			continue
		}
		found = true
		lines = append(lines, fmt.Sprintf(
			"#%d %s | %s %s | entrada %s %.4f | SL %.4f TP %.4f | parcial %.4f | cant %.4f",
			p.ID, cpDirectionIcon(string(p.Side)), esc(p.Symbol), esc(p.Timeframe),
			auditTime(p.EntryTS, a.zone()), p.EntryPrice, p.StopLoss, p.TakeProfit, p.PartialTP, p.Quantity))
	}
	if !found {
		lines = append(lines, "⚪ Sin posiciones Candlestick abiertas.")
	}
	return lines
}

func (a *auditSources) reportCPHealth(ctx context.Context, _ string) []string {
	lines := []string{"<b>CANDLESTICK — SALUD</b>"}
	if a.candlestickPrimary {
		lines = append(lines,
			fmt.Sprintf("Selector: PRIMARY_STRATEGY=candlestick-patterns (%s)", esc(a.primarySource)),
			"Investing Bulls: disabled_for_entries (candlestick_primary)",
			"Chandelier: disabled",
			fmt.Sprintf("Temporalidad de detección: %s", esc(a.detectionTimeframe)),
		)
	} else {
		lines = append(lines, "Selector: modo legado (Candlestick Primary desactivado)")
	}
	if a.market == nil {
		lines = append(lines, "Feed: no disponible en este proceso")
	} else {
		st := a.market()
		conn := "desconectado"
		if st.Connected {
			conn = "conectado"
		}
		lines = append(lines, fmt.Sprintf("Feed: %s %s (%s %s), última actualización %s",
			esc(st.Provider), conn, esc(st.Symbol), esc(st.Timeframe), auditTime(st.LastUpdate, a.zone())))
	}
	lines = append(lines, "Controlador GitHub: UNKNOWN/UNVERIFIED (los comandos read-only no consultan Actions)")
	return lines
}

func (a *auditSources) reportCPController(context.Context, string) []string {
	return []string{
		"<b>CANDLESTICK — CONTROLADOR</b>",
		"Estado: UNKNOWN/UNVERIFIED",
		"Este comando no consulta GitHub, no inicia workflows ni detiene sesiones.",
	}
}

func (a *auditSources) reportCPStats(ctx context.Context, _ string) []string {
	if a.store == nil {
		return noStore()
	}
	stats, err := a.store.CandlestickStats(ctx)
	if err != nil {
		return []string{"🔴 Error consultando estadísticas: " + esc(err.Error())}
	}
	label := labelWarn
	if stats.Trades >= cpMinSamples {
		label = labelOK
	}
	lines := []string{
		"<b>CANDLESTICK — MÉTRICAS</b>",
		fmt.Sprintf("Muestra: %d/%d cerradas %s", stats.Trades, cpMinSamples, statusIcon(label)),
		fmt.Sprintf("Detecciones: %d | aceptadas: %d | rechazadas: %d", stats.Detections, stats.Accepted, stats.Rejected),
		fmt.Sprintf("Win rate: %.2f%% | profit factor: %.2f", stats.WinRate, stats.ProfitFactor),
		fmt.Sprintf("PnL neto: %.4f | ganancia bruta: %.4f | pérdida bruta: %.4f", stats.NetPnL, stats.GrossProfit, stats.GrossLoss),
		fmt.Sprintf("Promedio ganancia: %.4f | promedio pérdida: %.4f | duración media: %.1f min", stats.AvgWin, stats.AvgLoss, stats.DurationMin),
	}
	if stats.Trades < cpMinSamples {
		lines = append(lines, "⚪ Provisional: no concluyente hasta 100 operaciones cerradas.")
	}
	byPattern, err := a.store.CandlestickPatternStats(ctx)
	if err != nil {
		return append(lines, "🔴 Error consultando métricas por patrón: "+esc(err.Error()))
	}
	if len(byPattern) == 0 {
		return append(lines, "⚪ Sin métricas por patrón.")
	}
	lines = append(lines, "<b>POR PATRÓN</b>")
	for _, stat := range byPattern {
		lines = append(lines, fmt.Sprintf(
			"%s | det %d | ok %d | rech %d | trades %d | wins %d | PnL %.4f",
			esc(stat.PatternID), stat.Detections, stat.Accepted, stat.Rejected,
			stat.Trades, stat.Wins, stat.NetPnL))
	}
	return lines
}
