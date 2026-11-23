# PROGRESO DEL PROYECTO - TradingBot (`tradingview-bot`)

> Documento consolidado del avance del proyecto. Reúne, en un solo lugar, el estado de
> todas las fases (plan original + integración Telegram/PAPER + asimilación de la
> estrategia *Investing Bulls*). El detalle de cada fase vive en los `MEMORIA_*.md`
> enlazados al final.

- **Fecha:** 2026-11-20
- **Módulo Go:** `tradingview-bot` (Go 1.26.2)
- **Repositorio:** https://github.com/JoelVargas08/TradingBot
- **Rama de trabajo:** `feature/candlestick-patterns-paper` (mergeada a `main` el 2026-11-23)
- **Verificación (última, 2026-11-23):** `go build ./...`, `go vet ./...` limpios y
  `go test ./...` → **37 paquetes OK**, 0 fallos; scripts de Actions
  (controlador + estado) → **77 tests OK**; ML → **27 tests OK**.
- **Trading real:** **deshabilitado** por defecto (LIVE off); todo corre en PAPER.

---

## 1. Visión general

Bot de trading algorítmico en Go con:

- Ingesta multi-fuente (Binance/WEEX) por **WebSocket** y **REST (backfill)**.
- Detección de movimientos y **4 componentes de confluencia** (Fibonacci, Order Block,
  Imbalance/desbalance, Supply & Demand).
- Aprendizaje de estrategias **desde PDF** y desde **datos históricos** (learner + walk-forward).
- Motor de señales con **IA (baseline XGBoost y red neuronal MLP, sidecar Python)**.
- Ejecución **PAPER** (simulada) con contabilidad, TP parcial, recuperación de órdenes y
  reconciliación; puente a **Telegram** para control y notificaciones.
- Estrategia insignia: **Investing Bulls** (asimilación fiel desde el material fuente).

---

## 2. Arquitectura (paquetes)

| Área | Paquete / carpeta | Rol |
| --- | --- | --- |
| Servidor y wiring | `main.go`, `handlers/`, `services/` | HTTP, webhook, comandos Telegram |
| Dominio | `internal/domain` | Tipos: velas, posiciones, órdenes, cuenta, planes |
| Persistencia | `internal/store` | SQLite + migraciones idempotentes |
| Bus / eventos | `internal/bus` | Desacoplamiento de señales |
| Ingesta | `internal/ingest` | WEEX/Binance: WS, REST, backfill, validación |
| Detección | `internal/detect`, `internal/evaluator` | Movimientos, features |
| Estrategias | `internal/investingbulls`, `internal/strategies` | IB (learner/LIVE/MTF), Chandelier |
| Riesgo | `internal/risk` | Riesgo genérico + `IBRiskProfile` |
| PAPER | `internal/paper` | Motor simulado (TP parcial, reconcile) |
| Ejecución | `internal/execution` | Órdenes, recuperación, reconciliación |
| IA / ML | `internal/ml`, `ml/`, `ml/nn/` | Cliente Go + sidecar Python (XGBoost + MLP NumPy) |
| Aprendizaje PDF | `internal/pdf`, `internal/jobqueue`, `internal/llm`, `internal/strategymanager` | Extracción → cola → LLM → estrategia |
| Backtesting | `internal/backtest`, `internal/benchmark` | Comparativas buy&hold / Chandelier / IA |
| Observabilidad | `internal/health`, `internal/observability`, `internal/notifier` | Salud, métricas, avisos |
| Validación offline | `cmd/ibvalidate` | Harness de validación end-to-end de IB |
| Despliegue | `.github/`, `systemd/`, `scripts/`, `docs/` | CI/CD, servicio, documentación |

---

## 3. Plan original (Fases 0-8) - COMPLETADO

| Fase | Tema | Estado |
| --- | --- | --- |
| **0** | Endurecer el bot (config *fail-fast*, webhook, storage, servidor HTTP) | ✅ |
| **1** | Desacoplar señales + multi-estrategia (bus, dominio) | ✅ |
| **2** | Ingesta de datos y detección de movimientos | ✅ |
| **3** | Estrategia *Chandelier Multi-Confirm* + gestión de riesgo | ✅ |
| **4** | Aprendizaje de estrategias desde PDF (pdf/llm/jobqueue/strategymanager) | ✅ |
| **5** | Motor de señales con IA (baseline XGBoost, sidecar Python) + MLP experimental (Fase 9) | ✅ |
| **6** | Backtesting + KPIs + despliegue | ✅ |
| **7** | Bot de Telegram listo para PDF + reparación de errores del pipeline | ✅ |
| **8** | Ampliar el aprendizaje *Investing Bulls* sin rebajar sus reglas (learner MTF) | ✅ |

Detalle por fase en `MEMORIA_FASE_0.md` … `MEMORIA_FASE_8.md`.

---

## 4. Integración Telegram / PAPER y control de sesiones - COMPLETADO

Trabajo posterior sobre el flujo de operación y control (documentado en los
`TradingBot_Fase_*`, `TRADINGBOT_*.md`):

- Control de sesiones PAPER a nivel de **workflow de GitHub Actions** y desde Telegram.
- Selección manual de la estrategia IB para sesiones PAPER.
- Reset manual y validación de sesiones PAPER "clean".
- Validación de candidatos IB sobre **100 operaciones PAPER**.
- Reporte de win-rate final por Telegram.
- Persistencia de entradas PAPER *staged* entre reinicios del runner.
- Diagnósticos LIVE de Investing Bulls (`/ibdiag`, `PipelineTrace`).
- Seguridad: se exige el **chat ID de admin** de Telegram para el control de workflows.

### 4.1 Reparación del controlador y arranque automático (2026-10-21)

Detalle en `MEMORIA_CONTROLADOR_TELEGRAM_2026-10-21.md` y
`PLAN_REPARACION_CONTROLADOR_TELEGRAM.md` (§7).

- **Causa raíz del 401:** `\${{ secrets.GITHUB_TOKEN }}` quedaba *literal* en el
  YAML (la barra invertida no escapa expresiones en GitHub Actions) → `GH_TOKEN`
  inválido. Eliminado en los dos workflows.
- **Arrastre automático** de la sesión PAPER a las **08:00 `America/Havana`**
  (días laborables, ventana de recuperación 08:00–13:00, sensible al DST).
- **Un único dispatcher:** `paper-session.yml` ya no tiene `on.schedule`; el
  controlador es el único que lo despacha → no pueden coexistir dos sesiones.
- **Un solo consumidor de `getUpdates`:** el runner es dueño del polling cuando
  el run está `in_progress`; el controlador lo conserva cuando el run está
  `queued` (para poder cancelarlo) o no hay runs.
- **Listener Go** (`internal/telegram`) con offset que solo avanza tras
  gestionar el mensaje, clasificación de errores (409/401/429/5xx/red) y backoff.
- **Avisos al admin:** el runner anuncia `🟢 Bot PAPER en marcha` y
  `🔴 Bot PAPER detenido`; el controlador avisa del arranque automático.
- **Comandos:** `/ping` y `/help` responden también sin runner activo;
  `/session_start`, `/session_stop` y `/session` reescritos según el gate real.
- **Zona horaria** por defecto corregida a `America/Havana`.
- **Ventana de escucha continua** de 240 s por ciclo del controlador (adoptada
  del `main`): la latencia de un comando baja de "hasta 5 min" a "hasta ~1 min".
- **Merge con `main`:** se adopta la ventana de escucha y se descarta el
  `on.schedule` del runner (dejaba la sesión detenida hasta `/session_start`);
  el autoarranque lo hace el controlador. Detalle en la memoria.

---

## 5. Asimilación de la estrategia *Investing Bulls* (p34)

El trabajo sigue `PLAN_IMPLEMENTACION_INVESTING_BULLS.md` y su plan origen
`PLAN_ASIMILAR_ESTRATEGIA_INVESTING_BULLS.md`, leyendo la fuente
`docs/source/estrategia_investing_bulls_p34.txt`.

| Fase IB | Tema | Estado |
| --- | --- | --- |
| **0/1** | Especificación canónica + matriz de trazabilidad (`docs/INVESTING_BULLS_STRATEGY.md`) | ✅ |
| **2** | Detección e integración (4 componentes de confluencia) | ✅ |
| **3.5** | Detector de reacción en niveles 1.34/1.53 (`secretzone.go`) | ✅ |
| **3.6** | Roles MTF 2H/4H/30m (validación, defaults sin cambiar) | ✅ |
| **4/3** | Perfil de riesgo `IBRiskProfile` | ✅ |
| **6** | Migración/versionado + SearchSpace persistido + diagnóstico | ✅ |
| **5** | TP parcial 50 % + paridad `tradeSim` research↔PAPER | ✅ |
| **7** | Validación end-to-end con datos reales (WEEX) + corrección de backfill | ✅ (PAPER 100 ops pendiente) |

### 5.1 Especificación canónica (Fase 0/1)
`docs/INVESTING_BULLS_STRATEGY.md`: **26 reglas (R01-R26)** con ID, fuente, definición
operativa, tipo (`texto fuente` 📄 vs `decisión de ingeniería` ⚙️), archivo/función,
prueba y estado; **8 preguntas abiertas (Q1-Q8)** y mapa del pipeline (13 etapas de
`PipelineTrace`).

### 5.2 Detección (Fase 2)
Supply&Demand como **cuarto componente independiente** (no alias de Order Block),
integrado igual en learner, walk-forward y LIVE (`confluence.go`, `zoneselect.go`,
`learn.go`, `multitimeframe.go`, `trace.go`). Modos fieles `all4`, `three_of_four`,
`fibonacci_supply_demand`; `DefaultSearchSpace` → **72 configuraciones**.

### 5.3 Detector 1.34/1.53 (Fase 3.5)
`secretzone.go`: `SecretZone` + `EvaluateSecretZone` (`none`/`touch`/`confirmed`/
`invalidated`). Toque sin confirmación no habilita nada; con confirmación (OB/
imbalance) es reacción válida. **No** se auto-operan entradas de reversión (la fuente
las llama "más arriesgadas").

### 5.4 Roles MTF (Fase 3.6)
`multitimeframe_config.go`: `ValidateMultiTimeframeConfig` acepta 2H/4H (principal) y
30m (entrada) **sin cambiar** los defaults `1h/15m/5m`; rechaza explícitamente roles
fuera de rango y temporalidades repetidas.

### 5.5 Perfil de riesgo (Fase 4/3)
`internal/risk/ibprofile.go`: `IBStopDefaultPct = 0.015`, `IBStopMaxPct = 0.02`,
`IBMaxLeverage = 20`, `IBRiskDefaultPct = 0.01`, `IBDailyLossDefaultPct = 0.01`.
Separación de tamaño/exposición/distancia-stop/apalancamiento; límite diario sobre
balance inicial con **fallo seguro**.

### 5.6 Migración, versionado y diagnóstico (Fase 6)
`migrate.go`: carga migrada en LIVE/OOS/MTF/`main.go`, rechazo explícito de versiones
incompatibles (línea `investing-bulls/1.`). `CodeVersion = "investing-bulls/1.4.0"`.
`SearchSpace` persistido; `SetupStats` (por setup) y `ComponentStats` (por componentes,
con `ConfluentCount`).

### 5.7 TP parcial 50 % (Fase 5)
Cierre del **50 %** en el objetivo parcial (= máximo/mínimo previo) protegiendo el resto
a **breakeven** (Choice A: el objetivo parcial **es** el `TakeProfit` actual). Stop tiene
prioridad; vela ambigua → cierre total al stop (`AmbiguousBar`). Idempotente
(`PartialQty > 0`). Contabilidad: la posición se cuenta **una vez** (win rate) con
`NetPnL = neto resto + PartialPnL`; la cuenta no duplica. Paridad research↔PAPER
mediante un único `tradeSim` compartido.

---

## 6. Fase 7 - Validación end-to-end con datos reales (WEEX)

**Harness nuevo:** `cmd/ibvalidate` (equivalente no-Telegram de `/learnibmtf` +
`/validateibmtf`): backfill WEEX → diagnóstico de datos → `LearnMultiTimeframeAndPersist`
→ `ValidateMultiTimeframeCandidate` → reporte JSON. No envía órdenes.

- **Puerta A (código):** build/vet/test en verde.
- **Puerta B (fidelidad):** golden/parity tests del pipeline en verde.
- **Puerta C (datos):** calidad BTCUSDT 1h/15m/5m correcta (monotónico, sin duplicados/
  huecos, alineado, no stale). **Hallazgos WEEX** (ver §6.1).
- **Puerta D (riesgo/PAPER):** cubierto por tests; ninguna orden real.
- **Puerta E (walk-forward):** sobre datos reales, candidato in-sample **rechazado**
  (27 trades, WR 3.7 %, PF 0.044, ret −6.78 %); OOS 4 folds: 15 trades, WR 0 %, PF 0,
  ret −4.55 %, **0/4 folds positivos**. Por diseño el OOS es diagnóstico y el candidato
  se activa para observación PAPER; LIVE sigue off.
- **Observación PAPER de 100 operaciones:** pendiente (requiere runtime en vivo).

### 6.1 Limitaciones de la fuente WEEX y corrección aplicada

Verificado contra `api-contract.weex.com` (2026-10-26):

1. **Timeframes servidos:** `1m,5m,15m,30m,1h,4h,12h,1d,1w`. **No hay `2h`** (HTTP 400).
2. **`/capi/v3/market/klines` ignora rangos:** devuelve como máximo las 1000 velas
   más recientes, aunque se envíen `startTime`/`endTime`.
3. **`/capi/v3/market/historyKlines` sí honra rangos:** acepta
   `startTime`/`endTime`, limita cada consulta a **90 días** y cada respuesta a
   **100 velas**. Se puede paginar hacia atrás moviendo `endTime` al timestamp de
   la vela más antigua recibida menos 1 ms. Verificado con ventanas de 2/9/30/90
   días (`{"code":-1170,"msg":"Time range cannot exceed 90 days."}` al exceder 90).

**Corrección aplicada:**
- `WeexProvider.GetKlines` usa `/historyKlines` y pagina por ventanas de 90 días
  y páginas de 100 velas; `Backfill` ya no está limitado a 1000 velas.
- `WeexBackfillBars` sigue en **1000** por defecto para el feed en vivo (coste
  bajo); el histórico profundo se descarga con `cmd/mlhistory` (hasta 200000).
- Tests actualizados: `TestWeexBackfillPaginatesHistory`,
  `TestWeexGetKlinesPaginatesBeyondOldCap`, `TestWeexGetKlinesWindowsMax90Days`,
  `TestWeexBackfillUsesHistoryEndpoint`.

---

## 7. Pendientes (backlog)

1. **Observación PAPER de 100 operaciones** de IB (requiere runtime en vivo).
2. **Defecto WEEX (2):** rechazar `2h` en la configuración MTF (la fuente no lo sirve).
3. **Q3:** decidir si la reacción en 1.34/1.53 debe generar órdenes propias.
4. **Q5:** definición exacta de *Order Block testeado* (`ExcludeTestedOrderBlock`,
   hoy configurable con default `false`).
5. **Fase 6 no bloqueante:** diagnóstico por zona Fibonacci individual (zona 1 vs 2) y
   perfil de riesgo como dimensión del `SearchSpace`.
6. **Historia profunda:** resuelta. `cmd/mlhistory` y el workflow
   `ML History (WEEX)` descargan histórico paginado con `/historyKlines`
   (ventanas de 90 días, 100 velas/llamada) y lo dejan en SQLite/CSV para
   entrenar la red neuronal. El feed en vivo mantiene 1000 velas por defecto.
7. **Despliegue del controlador Telegram** (2026-10-21): fusionar
   `fix/telegram-controller` en `main` (el controlador despacha con
   `ref: main`) y crear la variable de Actions `TELEGRAM_ADMIN_CHAT_ID`.
8. **Prueba real del ciclo** (Pruebas 2, 3 y 5 del plan de reparación): ejecutar
   el controlador manualmente y validar inicio → `/session` → `/session_stop`
   desde Telegram contra GitHub Actions.

---

## 8. Cómo verificar

```powershell
go build ./...
go vet ./...
go test ./... -count=1        # 32 paquetes OK
gofmt -l <archivos nuevos>    # limpio (varios .go pre-existentes son CRLF: no reformatear)
py -3 -m unittest discover -s .github/scripts -p "test_*.py"   # 45 tests del controlador
py -3 -m unittest discover -s tests/ml -p "test_*.py"          # 27 tests ML
```

Histórico profundo para ML (WEEX `/historyKlines`, paginado):

```powershell
go run ./cmd/mlhistory -db <db-temporal> -symbol BTCUSDT -timeframe 1h -bars 5000
# histórico profundo con tolerancia a velas corruptas:
go run ./cmd/mlhistory -db <db-temporal> -symbol BTCUSDT -timeframe 1h -bars 30000 -skip-invalid
```

Validación IB end-to-end sin Telegram:

```powershell
go run ./cmd/ibvalidate -db <db-temporal> -symbol BTCUSDT -timeframes 1h,15m,5m -backfill
```

---

## 9. Índice de documentación

- **Este archivo:** `PROGRESO.md` (panorama consolidado).
- **Especificación IB:** `docs/INVESTING_BULLS_STRATEGY.md` (R01-R26, §6.1 WEEX).
- **Flujo/uso IB:** `docs/INVESTING_BULLS.md`.
- **Memoria IB (detallada):** `MEMORIA_FASE_IB_ASIMILACION.md`.
- **Histórico WEEX para ML (Fase 10):** `MEMORIA_FASE_10_HISTORICO_WEEX.md`.
- **Mejora de señal NN y validación externa (Fase 11):** `MEMORIA_FASE_11_MEJORA_SENAL.md`.
- **Estabilidad y baselines NN (Fase 12):** `MEMORIA_FASE_12_ESTABILIDAD_Y_BASELINES.md`.
- **Datos 30k, ensemble y holdout final (Fase 13):** `MEMORIA_FASE_13_DATOS_30K_Y_ENSEMBLE.md`.
- **Planes IB:** `PLAN_IMPLEMENTACION_INVESTING_BULLS.md`,
  `PLAN_ASIMILAR_ESTRATEGIA_INVESTING_BULLS.md`.
- **Fuente IB:** `docs/source/estrategia_investing_bulls_p34.txt`.
- **Plan original y memorias:** `PLAN_DE_ACCION.md`, `MEMORIA_FASE_0.md` … `MEMORIA_FASE_8.md`.
- **Cambios Telegram/PAPER:** `TradingBot_Fase_A_Cambios.md`, `TradingBot_Fase_B_C_Plan_Exacto.md`,
  `TradingBot_Fase_D_E_F_Cambios.md`, `TradingBot_Fase_A1_Telegram_Cambios.md`,
  `TRADINGBOT_CAMBIOS_LEARN_MTF.md`, `TRADINGBOT_CORRECCION_HEALTH_TIMESTAMPS.md`,
  `TRADINGBOT_PLAN_COMPLETO_CAMBIOS.md`.
- **Controlador Telegram (2026-10-21):** `docs/TELEGRAM_CONTROLLER.md` (uso y
  operación), `PLAN_REPARACION_CONTROLADOR_TELEGRAM.md` (plan + estado),
  `MEMORIA_CONTROLADOR_TELEGRAM_2026-10-21.md` (memoria de la sesión),
  `solicitud_opencode_correccion_telegram.md` (encargo original).
- **Despliegue:** `DEPLOYMENT.md`, `TRADINGVIEW_WEBHOOK_SETUP.md`.
- **Bitácoras de sesión:** `Bitacora_Sesion_*.md`.
- **Diagnóstico IB PAPER (2026-11-20):** `MEMORIA_SESION_2026-11-20_DIAGNOSTICO_IB_PAPER.md`.

---

## 10. Fase 9 - Red neuronal experimental (2026-10-23)

Implementado un MLP NumPy pequeño con entrenamiento manual, promoción manual y inferencia dentro
de la sesión PAPER. No hay trading real ni promoción automática. Detalle completo en
`MEMORIA_FASE_9_RED_NEURONAL.md`.

---

## 11. Fase 10 - Histórico profundo WEEX (2026-10-26)

Resuelto el bloqueo de datos de la Fase 9. `/historyKlines` sí honra `startTime`/`endTime`
(máx. 90 días por consulta, 100 velas por respuesta); `GetKlines`/`Backfill` ahora paginan y
`cmd/mlhistory` + workflow `ML History (WEEX)` siembran SQLite/CSV. Verificado con **5000 velas
1h, 0 huecos**. El holdout de entrenamiento ya es concluyente (12 trades), pero el modelo actual
**no supera la línea base**, así que `eligible_for_promotion=false` y no se promociona. Detalle en
`MEMORIA_FASE_10_HISTORICO_WEEX.md`.

Corrida a escala (8000 velas 1h, 80 épocas, 4 folds): 0 huecos; holdout de 1590 filas. Con
`--conf 0.6` no hay trades (`inconclusive`); con `--conf 0.3` hay 7 trades y net -7.01 % vs
baseline +6.31 %. Walk-forward negativo en ambos casos. La falta de datos ya no bloquea; el
siguiente paso es mejorar la señal (Fase 11), no descargar más velas.

---

## 12. Fase 11 - Mejora de señal y validación externa (2026-10-26)

Se añadieron 40 features NN scale-free, filtrado por dirección, calibración walk-forward robusta,
temperature scaling y validación externa opcional. La corrida con ETH 30k (24,994 velas, 60
épocas, 4 folds) eligió `short/0.40`: 27 trades, 62.96 % de acierto y **+15.32 %** walk-forward
con 4/4 folds positivos. Sin embargo, en la validación externa BTC (8k velas) el modelo hizo 7
trades con **-7.39 %** neto (baseline -31.86 %), por lo que `external_gate=false`. El holdout ETH
de este conjunto de features **no se evaluó** y no se promocionó ningún modelo. La señal no
generaliza al segundo activo. Detalle en `MEMORIA_FASE_11_MEJORA_SENAL.md`.

---

## 13. Fase 12 - Estabilidad y baselines (2026-10-26)

Cinco semillas sobre ETH 30k dieron walk-forward positivo (media +25.43 %, sd 10.89 %), pero
solo **1/5** pasó la validación externa BTC y la dirección/confianza cambió con la semilla. Se
añadieron reglas simples (`always_long`, `always_short`, `momentum_24`, `rsi_30_70`, `macd_hist`)
y una puerta `--reference`. En ETH el walk-forward de MACD fue **+153.6 %** y en BTC **+15.1 %**;
la NN quedó en +11.5 % a +40.6 % y +7.3 % respectivamente, así que no supera la referencia. No se
promociona y el holdout ETH sigue intacto. Detalle en
`MEMORIA_FASE_12_ESTABILIDAD_Y_BASELINES.md`.

---

## 14. Fase 13 - Datos 30k, ensemble y holdout final (2026-10-26)

Se añadió `-skip-invalid` a `cmd/mlhistory` para descartar velas históricas corruptas sin abortar
la descarga. Se obtuvieron BTC 29,999; SOL 26,328; BNB 25,635; XRP 25,636 y ADA 25,636 velas 1h
(2023-2026). En 30k, MACD pierde en todos los activos (-51 % a -98 %); solo `momentum_24` en XRP
queda positivo (+9.46 %). Las semillas individuales a `conf=0.35` fueron positivas en BTC 5/5,
BNB 5/5 y SOL 3/5, pero inestables en los últimos 8k.

Se añadió `ml/nn_ensemble.py` (voto 3/5 de 5 semillas). Con `conf=0.25`, el ensemble fijo dio:
BTC 30k +155.3 % (134 trades, DD 7.5 %); BTC 8k +15.8 %; SOL 30k +28.1 %; SOL 8k +13.6 %;
BNB 30k +60.0 %; BNB 8k -2.3 %; XRP 30k +30.1 %; XRP 8k +24.1 %; ADA 30k +117.1 %; ADA 8k
+23.3 %. XRP/ADA fueron el test externo fijo y ambos pasaron. Sin embargo, el holdout ETH
reservado (2026-03-31 a 2026-10-25) dio **-7.4 %**, 17 trades, DD 13.3 %, MACD +4.0 % y
`gate=false`. **No se promociona**: el holdout ETH negativo es decisivo. Los DD de 30k en
SOL/XRP/ADA (53-77 %) también son inaceptables. El holdout ETH queda consumido para esta
configuración. Detalle en `MEMORIA_FASE_13_DATOS_30K_Y_ENSEMBLE.md`.

---

## 15. Cierre del plan PAPER: arranque 08:00, Telegram, selección IB y persistencia (2026-10-29)

Plan: `PLAN_OPENCODE_CIERRE_TRADINGBOT_2026-10-28`. Detalle y evidencias en
`MEMORIA_SESION_2026-10-29.md`.

- **Causa del arranque tardío (medida con la API de Actions):** el cron `*/5` del controlador
  corrió 2–7 veces/día y el `0 8 * * 1-5` de PAPER disparó entre 11:57 y 13:58 de La Habana.
  El controlador pasa a **relevo continuo** (jobs de 5h30m que despachan su sucesor; cron solo
  vigilante) y despacha la sesión en < 1 min tras las 08:00. Se elimina el `schedule` de
  `paper-session.yml` (podía arrancar tras un `/stop`).
- **Reintentos que nunca ocurrían:** el controlador buscaba `status == "failed"`; GitHub usa
  `status=completed` + `conclusion`. Corregido, con tests en vocabulario real.
- **Telegram:** confirmación honesta de despacho/parada, sin doble despacho en un lote, comandos
  de la sesión anterior y caducados ignorados, estado desconocido = en cola, logs con
  `utc/local/run/event`; el runner exige `TELEGRAM_ADMIN_CHAT_ID` para comandos de control.
- **Investing Bulls:** selector estable `investing-bulls-mtf` (activa más reciente compatible con
  símbolo/timeframes/feed); ID explícito validado; sin resolución no opera nada y Chandelier no
  actúa como sustituto (`LIVE_STRATEGY=none`).
- **Bug crítico del libro PAPER:** `UNIQUE(strategy_id, symbol, timeframe, status)` impedía
  cerrar una segunda operación de la misma estrategia: el máximo real era 1 operación cerrada.
  Migración idempotente a índice único parcial sobre posiciones abiertas. El conteo de 100
  operaciones ahora acumula entre sesiones e informa PF, DD, costes y long/short.
- **Persistencia:** restauración verificada (`data/bot.db` + `integrity_check`), parada limpia
  antes del límite de 6 h, base corrupta nunca sustituye al último estado bueno, resumen del job.
- **NN (WEEX BTCUSDT 1h, 8 000 velas, dev-only):** baselines con costes todas negativas; NN
  walk-forward −2.1 % (11 trades) frente a MACD +15.2 % → `gate=false`. RAM pico 97 MB. No se
  promociona; holdout intacto.

---

## 16. Estrategia PAPER `candlestick-patterns` (2026-11-20)

Implementación aislada y auditable en rama `feature/candlestick-patterns-paper` según `PLAN_CANDLESTICK_PATTERNS_PAPER.md`, sin modificar Investing Bulls, Chandelier, workflows, secretos, configuración global ni riesgo global.

- **Detector puro (`internal/candlestickpatterns/`)**: 18 patrones, evaluación determinista sobre velas cerradas/no-lookahead, contexto técnico y umbrales conservadores, conflicto `BUY` vs `SELL` sin señal, `ATR(14)` para riesgo, y `RiskPlan` con `1:2` (`SL=1×ATR`, `TP=2×ATR`); Morning Star queda `BUY` por convención.
- **Integración PAPER**: rama aislada en `internal/strategymanager/live.go` que solo actúa si `strategy_id == candlestick-patterns`; emite `domain.StrategySignalEvent` con `Meta` `setup/stop_loss/take_profit` + auditoría (`pattern_*`, vela, `atr`, `detection_params`, claves de detección/señal). Sin fallback a Chandelier.
- **Persistencia aditiva**: `internal/store/candlestick_events.go` con `candlestick_detections`, `candlestick_signals`, `candlestick_position_links`; migración en `internal/store/sqlite.go`; enlace opcional de posiciones PAPER en `internal/paper/paper.go` y wiring en `main.go`.
- **Telegram/auditoría**: comandos read-only `/cpstatus`, `/cppatterns`, `/cpsignals`, `/cprejects`, `/cptrades`, `/cpstats`, `/cphelp`, documentados también en `/help` e `/ibhelp`.
- **Documentación**: `docs/CANDLESTICK_PATTERNS_PAPER.md`.
- **Validación:** `go build ./...`, `go vet ./...` y `go test ./...` limpios el 2026-11-23 (37 paquetes OK, incluye `internal/candlestickpatterns`, `internal/store`, `internal/paper`, `internal/strategymanager` y paquete root). No se ejecutaron PAPER/sesiones ni se activó trading real.
- **Criterio para la siguiente sesión (2026-11-23):** Investing Bulls sigue sin operar (3 aceptadas, 0 órdenes armadas, 1 trade PAPER); proceder con `candlestick-patterns`, ya implementada, validada e integrada en `main`.
- **Activación:** merge a `main` autorizado el 2026-11-23. En la próxima sesión PAPER: `/strategy candlestick-patterns` y `/timeframe 5m` (selección en caliente; sin cambios de workflow, secretos ni riesgo).
- **Pendiente:** acumular 100 operaciones PAPER cerradas antes de evaluar resultados; no declarar rentabilidad antes de esa muestra.

