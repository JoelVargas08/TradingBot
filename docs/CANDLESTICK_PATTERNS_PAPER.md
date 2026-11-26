# Candlestick Patterns — estrategia PAPER aislada

## Propósito

Estrategia `candlestick-patterns` para reconocer patrones de velas japonesas sobre velas cerradas y convertirlos en señales BUY/SELL evaluadas por el motor PAPER existente.

- PAPER exclusivo. No existe ruta LIVE ni comandos que activen trading real.
- Independiente de Investing Bulls. No se borra, reemplaza ni altera IB.
- Sin fallback a Chandelier ni a ninguna otra estrategia.
- El workflow PAPER fija `PRIMARY_STRATEGY=candlestick-patterns` y `CANDLESTICK_PRIMARY=true`; no cambia secretos, símbolo, horarios ni riesgo global.
- No se inicia ni detiene ninguna sesión como parte de esta implementación.

## Arquitectura

| Capa | Archivo | Rol |
| --- | --- | --- |
| Detector puro | `internal/candlestickpatterns/` | OHLC determinista, sin I/O, sin lookahead |
| Motor compartido | `internal/strategymanager/live.go` | Rama dedicada para `candlestick-patterns` en `OnCandle` |
| Ejecución PAPER | `internal/paper/paper.go` | Reutiliza riesgo, costes, SL/TP y libro de posiciones existente |
| Persistencia | `internal/store/candlestick_events.go` | Detecciones, señales, rechazos, enlaces y métricas |
| Consultas | `candlestick_audit_reports.go`, `telegram_dispatch.go` | Comandos read-only |
| Documentación | este archivo | Catálogo, reglas, operación y límites |

Con `CANDLESTICK_PRIMARY=true` o `PRIMARY_STRATEGY=candlestick-patterns`, el motor compartido queda fijado a `candlestick-patterns` en 5m. No se resuelve `investingbulls.LiveSelection`, no arranca el validador ni el Outbox IB, no se crea el publicador ML y `/strategy`, `/symbol` y `/timeframe` no pueden cambiar el motor. Sin el flag, el comportamiento heredado de IB/Chandelier permanece intacto.

## Catálogo y reglas

Notación:

- `r = high - low`, `body = |close - open|`
- `upper = high - max(open, close)`, `lower = min(open, close) - low`
- Todas las velas usadas deben tener OHLC finito, positivo y coherente (`high >= max(open, close)`, `low <= min(open, close)`, `r > 0`).
- Solo se evalúa la última vela cerrada. El detector recibe un índice y nunca lee posiciones posteriores a ese índice.
- Las tolerancias son relativas al rango, al cuerpo o al precio, nunca constantes absolutas.

| Patrón | Dirección | Regla adoptada |
| --- | --- | --- |
| Dragonfly Doji | BUY | `body/r <= 0.10`, `lower/r >= 0.80`, `upper/r <= 0.10` |
| Gravestone Doji | SELL | `body/r <= 0.10`, `upper/r >= 0.80`, `lower/r <= 0.10` |
| Hammer | BUY | Forma de martillo (`body/r <= 0.35`, `lower/r >= 0.50`, `upper/r <= 0.15`, cuerpo en el tercio superior) y tendencia previa bajista |
| Hanging Man | SELL | Misma forma que Hammer y tendencia previa alcista |
| Bullish Harami | BUY | Vela previa bajista; cuerpo actual alcista, contenido en el cuerpo previo y `body_actual/body_previo <= 0.60` |
| Bearish Harami | SELL | Vela previa alcista; cuerpo actual bajista, contenido en el cuerpo previo y `body_actual/body_previo <= 0.60` |
| Bullish Kicker | BUY | Previa bajista, actual alcista, hueco alcista `gap >= 0.10 * body_previo` |
| Bearish Kicker | SELL | Previa alcista, actual bajista, hueco bajista `gap >= 0.10 * body_previo` |
| Three Inside Up | BUY | Harami alcista en velas `-2/-1` y cierre actual por encima del máximo de `-1` |
| Three Inside Down | SELL | Harami bajista en velas `-2/-1` y cierre actual por debajo del mínimo de `-1` |
| Three White Soldiers | BUY | Tres alcistas, cierres crecientes, aperturas dentro del cuerpo anterior y `body/r >= 0.40` |
| Three Black Crows | SELL | Tres bajistas, cierres decrecientes, aperturas dentro del cuerpo anterior y `body/r >= 0.40` |
| Three Outside Up | BUY | Envolvente alcista en `-2/-1` y cierre actual por encima del máximo de `-1` |
| Three Outside Down | SELL | Envolvente bajista en `-2/-1` y cierre actual por debajo del mínimo de `-1` |
| Piercing Line | BUY | Previa bajista, apertura actual bajo el mínimo previo, cierre sobre el punto medio del cuerpo previo y por debajo de su apertura |
| Bullish Abandoned Baby | BUY | Previa bajista, doji con hueco bajista, tercera alcista con hueco alcista |
| Dark Cloud Cover | SELL | Previa alcista, apertura actual sobre el máximo previo, cierre bajo el punto medio del cuerpo previo y sobre su apertura |
| Morning Star | BUY | Previa bajista, cuerpo pequeño con hueco bajista, tercera alcista cerrando sobre el punto medio de la primera |

### Morning Star

La imagen `CANDLESTICKS SIGNALS` parece etiquetar Morning Star como SELL. La definición convencional es alcista, por lo que la implementación usa **BUY** por defecto. La dirección es configurable por patrón mediante `Config.DirectionOverrides`; cambiarla a SELL para reproducir la imagen requiere confirmación explícita del usuario. No se implementa Evening Star porque no figura en el catálogo.

## Tendencia, conflictos y riesgo

- Hammer y Hanging Man usan `TrendLookback = 3` y `TrendEpsilonPct = 0.0005` sobre el cierre de la vela anterior frente al cierre de hace 3 velas. Sin historial suficiente no se detectan; con `LookbackBars = 3` quedan fuera, y requieren `CANDLESTICK_LOOKBACK_BARS >= 4` para evaluarse.
- Se registran todos los patrones detectados en la misma vela.
- La política de conflicto es determinista: gana el primer patrón según `Config.Priority`, que sigue el orden del catálogo. Se persisten los patrones perdedores y sus direcciones.
- El riesgo no es paralelo: se entregan `stop_loss`, `take_profit` y `risk_mode` en el `Meta` de la señal. `internal/risk` valida cuenta, límite global de posiciones, kill-switch y R/R mínimo; `internal/paper` aplica SL/TP con costes.
- Modo por defecto `percent`: el detector guarda los porcentajes en el `Meta` de la señal y `internal/risk` recalcula stop/target sobre el entry real devuelto por el motor (`Decision.EntryPrice`). Defaults: `SL 0.15%`, `TP 0.30%`, con `R/R mínimo = RISK_MIN_RR` (2.0 por defecto). No exige 14 velas de ATR.
- Modo `atr` conserva la invalidación estructural (mínimos para BUY, máximos para SELL) con suelo de `1.0 * ATR(14)`. Sin ATR válido se registra `rejected_missing_risk_parameters`.
- No se publica más de una señal por vela. `LiveEngine.lastBar` y `domain.SignalEvent.IdempotencyKey()` evitan duplicados por replay/reentrega.
- `candlestick-patterns` permite varias posiciones abiertas simultáneas para el mismo símbolo/temporalidad, deduplicadas por `signal_key` y limitadas por `RISK_MAX_OPEN_POSITIONS`. El resto de estrategias conserva "una posición abierta por clave".
- Esta estrategia no cierra posiciones contrarias de su propia clave: cada señal abre su propia operación. Sí respeta el límite global de riesgo y el kill-switch. El libro está separado de Investing Bulls.
- Las posiciones abiertas de cualquier estrategia se gestionan por SL/TP con independencia del selector. Antes de aplicar un cierre por señal contraria se reevalúa la vela de esa señal; si toca SL/TP, gana el cierre por riesgo. Si SL y TP se tocan en la misma vela sin datos intrabar, gana el stop.
- Si la apertura de la vela salta el SL/TP, el fill simulado usa esa apertura como primer precio ejecutable; si no hay gap, se usa el nivel registrado.
- Modelo de ejecución PAPER: `market` al cierre de la vela de señal, usando el `entry` que devuelve `internal/risk`. No se simulan fills retrospectivos; los niveles se recalculan desde ese entry.
- `CANDLESTICK_SHADOW=true` registra y notifica la señal pero impide abrir posiciones; el rechazo queda como `shadow_mode` en `/cpsignals` y `/cprejects`.
- Cada señal queda auditada como `pending`, `executed`, `duplicate`, `shadow` o `rejected` con motivo y `position_id`, disponible en `/cpsignals`.

## Parámetros por defecto

| Parámetro | Valor |
| --- | --- |
| `LookbackBars` | 3 |
| `DojiBodyRatio` | 0.10 |
| `ShadowTinyRatio` | 0.10 |
| `HammerLowerRatio` | 0.50 |
| `HammerUpperRatio` | 0.15 |
| `HammerBodyMaxRatio` | 0.35 |
| `TrendLookback` | 3 |
| `TrendEpsilonPct` | 0.0005 |
| `HaramiBodyRatio` | 0.60 |
| `KickerGapRatio` | 0.10 |
| `ThreeBodyMinRatio` | 0.40 |
| `StarSmallBodyRatio` | 0.30 |
| `StarGapRatio` | 0.001 |
| `ATRPeriod` | 14 (solo modo `atr`) |
| `ATRStopMultiplier` | 1.0 (solo modo `atr`) |
| `RiskReward` | `RISK_MIN_RR` global |
| `RiskMode` | `percent` |
| `StopLossPct` | 0.0015 |
| `TakeProfitPct` | 0.003 |
| `PrimaryStrategy` | vacío (o `candlestick-patterns`) |
| `CandlestickPrimary` | false |
| `CandleDetectionTimeframe` | 5m |
| `CandlestickShadow` | false |

La ventana de detección se configura con `CANDLESTICK_LOOKBACK_BARS` (default 3). Los parámetros de riesgo se configuran de forma aislada con `CANDLESTICK_RISK_MODE`, `CANDLESTICK_STOP_LOSS_PCT` y `CANDLESTICK_TAKE_PROFIT_PCT`. El workflow PAPER activa el selector primario y la detección 5m; no modifica riesgo global, símbolo ni horario. `RISK_MIN_RR` solo se usa como validación del R/R mínimo.

## Persistencia

Migraciones aditivas (`CREATE TABLE IF NOT EXISTS`) sobre la misma base `data/bot.db`:

- `candlestick_detections`: patrón, dirección, símbolo, timeframe, timestamp de vela, OHLC, parámetros y clave única de detección.
- `candlestick_signals`: clave de señal, detección ganadora, estado (`accepted`/`rejected`), motivo, SL/TP, versión, estado de ejecución, motivo de ejecución, `position_id` y timestamp.
- `candlestick_position_links`: enlace entre `position_id` PAPER y la señal/detección que la originó.
- `positions.signal_key`: deduplicación por señal; el índice de una posición abierta por estrategia/símbolo/temporalidad excluye explícitamente a `candlestick-patterns`.

No se borra, reconstruye ni reinicia ninguna tabla existente.

## Comandos Telegram

Todos son de solo lectura y quedan sujetos a la misma restricción de administrador que el resto de comandos de auditoría:

| Comando | Uso |
| --- | --- |
| `/cphelp` | Ayuda de la estrategia |
| `/cpstatus` | Estado, versión, modo PAPER y muestra acumulada |
| `/cppatterns [n]` | Últimas detecciones |
| `/cpsignals [n]` | Últimas señales y su estado |
| `/cprejects [n]` | Motivos de rechazo |
| `/cptrades [n]` | Operaciones PAPER vinculadas |
| `/cpopen` | Posiciones Candlestick abiertas y niveles persistentes |
| `/cphealth` | Salud separada de feed, estrategia y controlador |
| `/cpcontroller` | Estado del controlador GitHub: `UNKNOWN/UNVERIFIED` si no se consulta |
| `/cpstats` | Métricas globales y por patrón |

`[n]` es opcional, por defecto 20 y máximo 100.

## Evaluación

Las métricas se calculan separando detecciones, aceptaciones, rechazos, operaciones cerradas, win rate, profit factor, PnL neto después de fees/slippage simulados, promedio de ganancia/pérdida, duración media y resultados por patrón.

Antes de 100 operaciones PAPER cerradas, todos los informes marcan las métricas como **provisionales y no concluyentes**. No se optimizan parámetros automáticamente.

## Prueba PAPER manual (no ejecutada)

Estos pasos quedan documentados para una sesión futura autorizada; esta implementación no los ejecuta:

1. Verificar que la sesión PAPER está detenida y que no hay órdenes pendientes de la estrategia anterior.
2. Confirmar en el log de arranque `PRIMARY_STRATEGY=candlestick-patterns`, `Investing Bulls: disabled_for_entries (candlestick_primary)` y `Chandelier: disabled`.
3. Comprobar que `/strategy investing-bulls-mtf` y `/timeframe 1h` son rechazados mientras el modo primario esté activo.
4. Arrancar la sesión PAPER por el procedimiento normal del proyecto.
5. Consultar `/cpstatus`, `/cppatterns`, `/cpsignals` y `/cpstats`.
6. Comparar únicamente contra datos PAPER de Investing Bulls acumulados en las mismas condiciones.

## Limitaciones conocidas

- No hay confirmación multi-timeframe; una sola temporalidad configurable.
- El ATR solo se usa en el modo `atr` opcional; es simple, no Wilder, y se calcula con velas cerradas previas/disponibles al cierre.
- Con WEEX, los SL/TP se vigilan también con cada vela abierta recibida (máximo/mínimo disponible); las señales y entradas límite siguen evaluándose solo al cierre para evitar repaint.
- La dirección de todos los patrones es fija salvo el override explícito documentado.
- No se declara rentabilidad hasta completar la muestra mínima.
- La activación operativa la fija la configuración del workflow; la selección manual queda bloqueada mientras el modo primario esté activo.
- No se ha ejecutado ninguna sesión PAPER ni workflow para validar este cambio; la evidencia es local (tests y diff).
- Los tests `-race` pueden requerir toolchain C local; el resto de build/vet/tests no dependen de ello.
