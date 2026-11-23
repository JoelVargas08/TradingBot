# Memoria de sesión — 2026-11-23 — Análisis de mensajes AquaTrade y decisión Candlestick

> Fecha: 2026-11-23
> Estado: análisis completado + commit y merge a `main` autorizados por el usuario
> Rama activa: `main` (merge de `feature/candlestick-patterns-paper`)

## Objetivo

Leer `rules.md`, interpretar `AquaTrade ultimos msj.txt` (sesión PAPER del 2026-11-23,
run 45179629273) y decidir si conviene pasar a la estrategia Candlestick Patterns.

## Entradas leídas

- `rules.md`, `AquaTrade ultimos msj.txt` (275 líneas).
- `MEMORIA_SESION_2026-11-20_DIAGNOSTICO_IB_PAPER.md` (fix idempotency commit 386da06).
- `PLAN_CANDLESTICK_PATTERNS_PAPER.md`, `docs/CANDLESTICK_PATTERNS_PAPER.md`,
  `orden para candlestick pattern.txt`.
- `handlers/market.go:46`, `handlers/strategies.go:160,244`, estado Git.

## Conclusiones del log de Telegram

1. **Infraestructura impecable**: WEEX WS 1h/15m/5m OK, 0 reconexiones, 0 huecos,
   0 retrasos, salud global OK, persistencia OK, `/iberrors 24` sin errores.
2. **El cuello de botella es la selectividad de IB, no un bug**: histórico 48 eval ·
   3 acept · 45 rech (~6 % aceptación). Hoy 2/2 rechazadas por
   `confirmacion_5m_quiebre_contrario`, rechazo legítimo (quiebre 5m sell vs setup buy).
3. **Recibos PAPER: ok 0 · omit 3**: las 3 señales aceptadas (pre-fix) nunca armaron
   orden. El fix de idempotency (386da06) ya está en el run de hoy, pero desde el fix
   no hubo ninguna señal aceptada nueva, así que su efecto aún no está verificado en
   producción.
4. **Muestra estadística insuficiente**: 1 trade cerrado, -$107.88 (-1.08 %), win rate
   0 %. No concluyente. Al ritmo actual de IB (0 fills desde el fix), llegar a 100
   operaciones tomaría meses.
5. **Bugs menores de visualización detectados (no corregidos, fuera de alcance)**:
   - `/market` muestra `Precio: LAST_PRICE` — imprime `st.PriceType` en vez del precio
     (`handlers/market.go:46`).
   - `/strategies` con `LLM_ENABLED=false` responde el error de aprendizaje PDF
     (`handlers/strategies.go:160`) en vez de listar estrategias; UX confusa.
   - `/session` muestra «Iniciada: 13:00:58» en UTC sin etiqueta, mientras el resto
     usa hora de Cuba; inconsistencia menor de formato.

## Estado de Candlestick Patterns

- **La adaptación ya está implementada** en la rama `feature/candlestick-patterns-paper`
  (cambios sin commitear): detector de 18 patrones en `internal/candlestickpatterns/`,
  integración al motor compartido (`internal/strategymanager/live.go`), persistencia
  aditiva (`internal/store/candlestick_events.go`), comandos read-only `/cp*`
  (`candlestick_audit_reports.go`), tests y documentación.
- IB queda intacta; la estrategia solo se activa con selección explícita
  `candlestick-patterns`; sin fallback a Chandelier; PAPER-only.

## Validación ejecutada

- `go build ./...` — OK.
- `go vet ./...` — OK.
- `go test ./...` — 37 paquetes, todos `ok`, 0 FAIL (incluye
  `internal/candlestickpatterns`, `internal/store`, `internal/strategymanager`).
- `go test -race` no ejecutado localmente (falta gcc/cgo); lo cubre CI en Linux.

## Recomendación entregada

Sí conviene activar Candlestick Patterns como experimento de medición: genera muchas
más señales (patrones en 5m) y permitiría alcanzar la muestra de 100 operaciones del
plan en tiempo razonable, sin tocar IB. Pasos pendientes (requieren autorización):

1. Commitear los cambios en la rama `feature/candlestick-patterns-paper`.
2. Merge/push a `main` solo con autorización explícita (el run PAPER hace checkout de main).
3. En sesión autorizada: `/stop` → `/strategy candlestick-patterns` → `/timeframe 5m`
   → arranque normal; monitorear `/cpstatus`, `/cpsignals`, `/cpstats`.
4. No declarar rentabilidad antes de 100 operaciones cerradas.

## Git (autorización explícita del usuario 2026-11-23)

- Commit en `feature/candlestick-patterns-paper`:
  `feat(candlestick): estrategia PAPER de patrones de velas aislada de IB`
  (24 archivos, +2746/-27; detector, integración, persistencia, comandos, tests, docs).
- Merge local a `main` con commit `Merge branch 'feature/candlestick-patterns-paper' into main`
  (`--no-ff`). No se reescribió historia; los ~60 archivos «M» restantes son solo
  ruido LF/CRLF local y no se incluyeron.
- No se cambió `.github/workflows/paper-session.yml` (sigue con
  `LIVE_STRATEGY: investing-bulls-mtf`). La activación es en caliente con
  `/strategy candlestick-patterns` y `/timeframe 5m` (`handlers/market.go:98-110`
  → `MarketDataService.SetSelection` → `LiveEngine.SetSelection`).
- Post-merge en `main`: `go build ./...`, `go vet ./...`, `go test ./...` —
  37 paquetes OK, 0 FAIL. Sin sesiones PAPER, sin trading real.

## Pendientes para próxima sesión

- Verificar en producción el efecto del fix de idempotency cuando IB acepte una señal.
- Corregir (si se autoriza) `handlers/market.go:46` y la respuesta de `/strategies`.
- En la próxima sesión PAPER: `/strategy candlestick-patterns` + `/timeframe 5m`,
  verificar `/session` y monitorear `/cpstatus`, `/cpsignals`, `/cpstats`.
- Decidir con el usuario el calendario de sesiones IB vs Candlestick para comparar
  métricas en las mismas condiciones.
