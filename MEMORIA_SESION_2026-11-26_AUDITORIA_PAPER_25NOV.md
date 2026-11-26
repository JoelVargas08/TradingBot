# Memoria de sesión — 2026-11-26 — Auditoría PAPER 25-nov y error del controlador

> Fecha: 2026-11-26
> Estado: análisis completado con metadatos públicos de GitHub y logs pegados por el usuario
> Fuentes: `Telegram25nov.txt`, `logs 25nov.txt`, GitHub Actions y código local
> Alcance inicial: solo lectura; después se implementó el selector primario en la rama `feature/candlestick-primary-paper`

## Objetivo

Revisar `rules.md`, los mensajes de Telegram del 25-nov y la última sesión PAPER,
prestando atención al aviso «El controlador no puede consultar GitHub» y comprobando
la coherencia del volumen de operaciones.

## Sesión PAPER verificada

- Run #70, id `45619142874`, job `139222360927`: `2026-11-25T13:00:02Z` →
  `18:56:14Z` (09:00 → 14:56 hora de La Habana). Commit `b6cf20c`.
- El bot arrancó a las `13:00:43Z` con presupuesto de `21325s`
  (`JOB_STARTED_AT + 356 min`), apagado limpio a las `18:56:08Z`.
- Procesó 71 velas cerradas de 5m, 23 de 15m y 5 de 1h; recibió 18 updates de
  Telegram; backfill de 500 velas por temporalidad completado a las `13:00:46Z`.
- Hubo un aviso inicial de feed STALE a las `13:00:44Z`, resuelto un segundo
  después con `event=MARKET_CONNECTED provider=weex`; no hubo desconexión posterior.
- Recuperación: `0 posiciones abiertas, balance=9300.19 equity=9300.19`.
- Estrategia activa: `investing-bulls-mtf-BTCUSDT-1793631122`, resuelta en el
  motor compartido. No hay registro de cambio a `candlestick-patterns`.
- El cierre de sesión envió `🔴 Bot PAPER detenido / Motivo: fin de la sesión PAPER`
  desde `main.go:940`, coherente con el apagado a las `18:56:08Z`.

## Causa del `exit code 124`

- El anotador del job dice `Process completed with exit code 124` en
  `.github/workflows/paper-session.yml:272-276`; los runs #69 (24-nov) y #68
  (23-nov) muestran el mismo patrón.
- `shell: bash` hace que GitHub ejecute `bash --noprofile --norc -eo pipefail {0}`.
  El script usa `set -uo pipefail`, que no desactiva `-e`: el `timeout` devuelve
  124 al vencer el presupuesto y la shell aborta antes del
  `if [[ ${code} -eq 124 ]]` que convertiría esa salida en éxito limpio.
- Correlación exacta: `13:00:43Z + 21325s = 18:56:08Z`, instante del
  `Apagando bot...`. El estado se archivó y subió como `tradingbot-state`
  (1.01 MB, sha256 `ef8e9064…6d889`).

## Mensaje de error del controlador

- Log del controlador (`logs 25nov.txt:1-5`): iniciado a las `13:23:38Z` con
  `runtime=19800s`; a las `13:23:39Z` detectó la sesión PAPER activa y cedió el
  polling de Telegram al runner.
- A las `14:39:15Z` ocurrió un único `GitHub API HTTP 500 (respuesta inesperada)`
  en `GET /repos/JoelVargas08/TradingBot/actions/workflows/paper-session.yml/runs?per_page=50`
  (`telegram_workflow_controller.py:409-420`; 500 → «respuesta inesperada» en `:156`).
- Con `set -euo pipefail`, el error se registró en `had_errors`, se notificó al
  administrador y se aplicó backoff de 30 s (`:1043-1058`). Como no hubo más
  líneas `ERROR:`, los reintentos siguientes recuperaron el estado y el
  controlador siguió cediendo ante el runner activo (`:1061-1075`).
- Al vencer su propio runtime (`13:23:38Z + 19800s = 18:53:38Z`) devolvió `1`
  por `had_errors` (`:1071-1072`), por eso el step `Poll Telegram and control
  paper workflow` quedó en `failure` hasta `18:53:39Z`. No fue una salida
  inmediata ni una pérdida de control: el job terminó en rojo deliberadamente
  para mantener visible el error (docstring en `:1035-1036`).
- El fallo fue solo de monitorización. No canceló ni duplicó sesiones, no
  despachó un run nuevo, no tomó el token de Telegram y no detuvo al bot PAPER.
  El aviso de Telegram está en `Telegram25nov.txt:182-184` y es el esperado.

## Volumen de operaciones en Telegram

- Los comandos `/cppatterns`, `/cpsignals`, `/cprejects`, `/cptrades` y `/cpstats`
  devuelven datos del `2026-11-24` en hora de La Habana: 8 detecciones
  (hammer 1, three_outside_down 4, three_outside_up 3), 8 aceptadas, 0 rechazadas;
  2 operaciones cerradas; PnL `-591.9266 = -259.7528 + -332.1738`; duración
  media `(60 + 45) / 2 = 52.5 min`. Aritméticamente coherentes, pero no del 25-nov.
- `logs 25nov.txt` confirma 23 evaluaciones IB MTF: 15
  `confluencia_insuficiente` y 8 `confirmacion_5m_quiebre_contrario`. No aparece
  ninguna línea `SIGNAL`, `ORDER_*`, `POSITION_*` ni apertura/cierre de trades;
  la recuperación inicial ya era de 0 posiciones. Por tanto el 25-nov generó
  **0 señales aceptadas y 0 operaciones nuevas**.
- No es una pérdida de datos: `CandlestickStats` consulta toda la tabla sin
  filtro de sesión (`internal/store/candlestick_events.go:383-401`), así que los
  comandos `/cp*` muestran el historial acumulado del 24-nov. El volumen de
  Telegram **no se corresponde con la sesión del 25-nov**, sino con el estado
  persistido de la sesión anterior.

## Corrección recomendada (no aplicada)

En `.github/workflows/paper-session.yml:266-276`, sustituir `set -uo pipefail` por
`set +e -uo pipefail` (o capturar el código con `if ! timeout …; then code=$?;
else code=0; fi`) para que el 124 se trate como cierre limpio y el job no quede
en rojo falsamente. El rojo del controlador, en cambio, es intencionado y no
requiere cambio.

## Nota de acceso

El artifact `tradingbot-state` no se descargó (API → 401 con el token local), pero
los logs pegados por el usuario bastan para las conclusiones anteriores. No quedó
ninguna duda abierta relevante sobre el error del controlador ni sobre el volumen.

## Implementación posterior en esta sesión

- Rama nueva: `feature/candlestick-primary-paper`, creada desde `main` (`b6cf20c`).
  La rama anterior `feature/candlestick-patterns-paper` ya estaba mergeada (`5ef6b91`, merge `9d38679`).
- Selector primario: `PRIMARY_STRATEGY=candlestick-patterns` o `CANDLESTICK_PRIMARY=true`,
  PAPER-only y detección fija en `5m`. Sin `LIVE` ni fallback.
- `main.go` omite `ResolveLive`, validador IB, Outbox IB y motor ML cuando el
  selector primario está activo. `IBActive()` queda false aunque exista una
  selección IB residual.
- `handlers/market.go` bloquea `/strategy`, `/symbol` y `/timeframe` con un
  guard; `/market` muestra el selector primario.
- `internal/paper` añade filtro `strategy_not_primary`, precedencia de SL/TP
  sobre señales contrarias de la misma vela y fills por apertura si hay gap.
- `internal/processor` añade shadow mode (`CANDLESTICK_SHADOW`) con rechazo
  `shadow_mode`, sin abrir posición.
- Nuevos informes read-only: `/cpopen`, `/cphealth`, `/cpcontroller`; el último
  declara `UNKNOWN/UNVERIFIED` y no consulta GitHub.
- Workflow PAPER fija las variables primarias y `LIVE_STRATEGY=candlestick-patterns`;
  el resumen ya no anuncia IB como motor compartido.
- No se corrigió el `exit code 124` del workflow porque el usuario pidió solo
  integrar el código del plan; la recomendación queda registrada arriba.

## Verificación local

- `gofmt` aplicado a los archivos Go tocados.
- `go test ./...`: OK para todos los paquetes.
- `go vet ./...` y `go build ./...`: OK, sin salida.
- Tests Python: `py -3 -m unittest discover -s tests/ml -p "test_*.py" -v`, 27 OK.
  `pytest` no está instalado; `python` apunta al alias de Microsoft Store.
- `go test -race` no ejecutado: no hay `gcc` en el entorno, según la limitación
  ya documentada en `docs/CANDLESTICK_PATTERNS_PAPER.md`.
- Sin commit, push ni merge. Pendiente presentar el diff real (excluyendo ruido
  CRLF y archivos personales) antes de cualquier integración.
