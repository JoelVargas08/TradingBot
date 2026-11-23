# Candlestick Patterns — estrategia PAPER aislada

## Propósito

Estrategia `candlestick-patterns` para reconocer patrones de velas japonesas sobre velas cerradas y convertirlos en señales BUY/SELL evaluadas por el motor PAPER existente.

- PAPER exclusivo. No existe ruta LIVE ni comandos que activen trading real.
- Independiente de Investing Bulls. No se borra, reemplaza ni altera IB.
- Sin fallback a Chandelier ni a ninguna otra estrategia.
- Sin cambios en workflows, secretos, símbolo, horarios, riesgo global ni parámetros del bot.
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

La estrategia se activa únicamente cuando la selección explícita del motor es `candlestick-patterns`. Con cualquier otro ID, el código de IB y Chandelier sigue siendo el único camino posible.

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

- Hammer y Hanging Man usan `TrendLookback = 3` y `TrendEpsilonPct = 0.0005` sobre el cierre de la vela anterior frente al cierre de hace 3 velas. Sin historial suficiente no se detectan.
- Se registran todos los patrones detectados en la misma vela.
- La política de conflicto es determinista: gana el primer patrón según `Config.Priority`, que sigue el orden del catálogo. Se persisten los patrones perdedores y sus direcciones.
- El riesgo no es paralelo: se entregan `stop_loss` y `take_profit` en el `Meta` de la señal para que `internal/risk` y `internal/paper` apliquen las reglas existentes.
- Stop: invalidación estructural del patrón (mínimos para BUY, máximos para SELL) con suelo de `1.0 * ATR(14)`. Si no hay ATR válido o el stop no es válido, la detección se registra como `rejected` con motivo `rejected_missing_risk_parameters` y no se publica señal.
- Take profit: `entry ± (|entry-stop| * 2.0)`, compatible con el `MinRR` existente.
- No se publica más de una señal por vela. `LiveEngine.lastBar` y `domain.SignalEvent.IdempotencyKey()` evitan duplicados por replay/reentrega.
- Ante una señal contraria dentro de la misma estrategia/símbolo/temporalidad, se aplica la semántica PAPER ya existente: se cierra la posición contraria con costes y se abre la nueva. El libro de posiciones está separado por estrategia, por lo que una señal de esta estrategia no cierra posiciones de Investing Bulls.

## Parámetros por defecto

| Parámetro | Valor |
| --- | --- |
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
| `ATRPeriod` | 14 |
| `ATRStopMultiplier` | 1.0 |
| `RiskReward` | 2.0 |

Son configurables en `candlestickpatterns.Config` dentro del paquete de la estrategia. No se introducen variables de entorno ni cambios de configuración global.

## Persistencia

Migraciones aditivas (`CREATE TABLE IF NOT EXISTS`) sobre la misma base `data/bot.db`:

- `candlestick_detections`: patrón, dirección, símbolo, timeframe, timestamp de vela, OHLC, parámetros y clave única de detección.
- `candlestick_signals`: clave de señal, detección ganadora, estado (`accepted`/`rejected`), motivo, SL/TP y versión.
- `candlestick_position_links`: enlace entre `position_id` PAPER y la señal/detección que la originó.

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
| `/cpstats` | Métricas globales y por patrón |

`[n]` es opcional, por defecto 20 y máximo 100.

## Evaluación

Las métricas se calculan separando detecciones, aceptaciones, rechazos, operaciones cerradas, win rate, profit factor, PnL neto después de fees/slippage simulados, promedio de ganancia/pérdida, duración media y resultados por patrón.

Antes de 100 operaciones PAPER cerradas, todos los informes marcan las métricas como **provisionales y no concluyentes**. No se optimizan parámetros automáticamente.

## Prueba PAPER manual (no ejecutada)

Estos pasos quedan documentados para una sesión futura autorizada; esta implementación no los ejecuta:

1. Verificar que la sesión PAPER está detenida y que no hay órdenes pendientes de la estrategia anterior.
2. Seleccionar la estrategia con `/strategy candlestick-patterns`.
3. Seleccionar el contrato con `/symbol <contrato>` y la temporalidad con `/timeframe 5m`.
4. Arrancar la sesión PAPER por el procedimiento normal del proyecto.
5. Consultar `/cpstatus`, `/cppatterns`, `/cpsignals` y `/cpstats`.
6. Comparar únicamente contra datos PAPER de Investing Bulls acumulados en las mismas condiciones.

## Limitaciones conocidas

- No hay confirmación multi-timeframe; una sola temporalidad configurable.
- El ATR es simple, no Wilder, y se calcula solo con velas cerradas previas/disponibles al cierre.
- La dirección de todos los patrones es fija salvo el override explícito documentado.
- No se declara rentabilidad hasta completar la muestra mínima.
- La activación requiere selección manual; no se modifica ningún workflow.
- Los tests `-race` pueden requerir toolchain C local; el resto de build/vet/tests no dependen de ello.
