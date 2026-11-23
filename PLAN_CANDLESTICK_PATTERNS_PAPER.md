# PLAN — Nueva estrategia PAPER de patrones de velas japonesas (Candlestick Signals)

**Repositorio:** `JoelVargas08/TradingBot`  
**Objetivo:** implementar una estrategia de reconocimiento de patrones de velas japonesas, con señales BUY/SELL y evaluación de efectividad en PAPER.  
**Prioridad:** prototipo independiente, auditable y seguro.  
**Modo obligatorio:** PAPER exclusivamente. Nunca habilitar trading real.

---

## 1. Decisión de estrategia

Se propone probar una estrategia más sencilla de identificar y medir que Investing Bulls MTF: detectar patrones de velas japonesas y convertirlos en señales de compra o venta bajo reglas deterministas.

Esta estrategia debe ser **independiente** de Investing Bulls. No borrar, sustituir, degradar ni alterar la estrategia Investing Bulls, sus datos, configuración, umbrales o workflows. No introducir fallback entre estrategias.

Nombre sugerido: `candlestick-patterns` (o seguir la convención de nombres existente en el repositorio).

La primera fase es una prueba de reconocimiento y ejecución simulada. No se presupone que los patrones sean rentables.

## 2. Fuente visual y patrones objetivo

Usar la imagen proporcionada por el usuario `CANDLESTICKS SIGNALS` como catálogo de referencia. Implementar patrones con reglas cuantitativas sobre OHLC, no con reconocimiento de imágenes.

Patrones identificados en la imagen y dirección indicada:

| Patrón | Dirección de la imagen |
|---|---|
| Dragonfly Doji | BUY |
| Gravestone Doji | SELL |
| Bullish Harami | BUY |
| Hammer | BUY |
| Hanging Man | SELL |
| Bullish Kicker | BUY |
| Bearish Harami | SELL |
| Three Inside Up | BUY |
| Three Inside Down | SELL |
| Bearish Kicker | SELL |
| Three White Soldiers | BUY |
| Three Black Crows | SELL |
| Three Outside Up | BUY |
| Three Outside Down | SELL |
| Piercing Line | BUY |
| Bullish Abandoned Baby | BUY |
| Dark Cloud Cover | SELL |
| Morning Star | **Revisar discrepancia** |

### Discrepancia de Morning Star

La imagen parece etiquetar `Morning Star` como SELL, aunque su interpretación convencional es alcista. No codificar silenciosamente una dirección contradictoria. Implementar Morning Star con dirección alcista (BUY) según la definición convencional, dejar constancia de esta discrepancia en la documentación y permitir configurar la dirección por patrón. Si el proyecto requiere reproducir exactamente las etiquetas de la imagen, pedir confirmación al usuario antes de cambiar Morning Star a SELL.

No confundir `Morning Star` con `Evening Star`.

## 3. Reglas de detección

Antes de programar, inspeccionar el código existente para conocer:
- modelo de vela/OHLC, proveedor y normalización;
- motor de estrategias, interfaces, ciclo de evaluación y registro de señales;
- ejecución y gestión de posiciones PAPER;
- persistencia, eventos, trazabilidad, configuración y comandos Telegram;
- pruebas actuales y convenciones del proyecto.

No crear un segundo motor de ejecución si el repositorio ya tiene uno reutilizable. Integrar mediante interfaces existentes, manteniendo aislamiento de la estrategia.

Para cada patrón:
- documentar fórmula y parámetros;
- usar exclusivamente velas cerradas;
- utilizar OHLC y, si es necesario, ATR/volatilidad calculados con datos anteriores o disponibles al cierre;
- definir tolerancias relativas (porcentaje del rango, ATR o tick), evitando constantes absolutas que no funcionen en distintos instrumentos;
- evitar lookahead, repainting y dependencia de datos futuros;
- validar que los rangos, cuerpos y sombras no sean cero, NaN o inválidos;
- evitar que una misma vela genere repetidamente la misma señal en cada ciclo;
- asignar identificador único a señal y patrón detectado.

Si algún patrón requiere una definición subjetiva, convertirla en una regla medible y configurable, documentando la regla. No inventar precisión en los patrones cuya definición no esté clara: escribir tests para la regla adoptada.

## 4. Señales y conflictos

- BUY significa candidato de entrada long en PAPER.
- SELL significa candidato de entrada short en PAPER, salvo que el motor existente defina SELL como cierre de long. Verificar semántica y no asumir.
- Si varios patrones aparecen en las mismas velas:
  - registrar todos los patrones detectados;
  - evitar órdenes duplicadas por una misma señal/vela;
  - aplicar una política de conflicto determinista y documentada;
  - no abrir posiciones opuestas simultáneamente en el mismo instrumento si eso no está soportado explícitamente;
  - no aumentar el tamaño de posición por la cantidad de patrones, salvo que exista una regla aprobada.
- Si aparece una señal contraria a una posición existente, no cerrar/revertir automáticamente sin revisar y respetar las reglas de ejecución actuales. La política de cierre/reversión debe quedar explícita y cubierta por tests.

## 5. Temporalidad y datos

En la primera versión, usar una temporalidad configurable y disponible en WEEX, sin afirmar que hay confirmación MTF. Valor inicial sugerido: 5m, sujeto a verificar compatibilidad real con el proveedor y configuración existente.

- Evaluar únicamente al cierre de la vela.
- Comprobar timestamps, vela cerrada, duplicados, gaps y datos stale.
- No inventar ni rellenar velas para generar señales.
- Registrar timeframe y timestamp de la vela que originó cada patrón.
- No hacer cambios a la fuente WEEX ni a sus límites/backoff en esta tarea salvo que una incompatibilidad bloqueante sea encontrada; documentarla y pedir autorización.

## 6. PAPER y seguridad — bloqueante

La estrategia y toda prueba deben ser PAPER-only.

Antes de implementar la integración:
1. identificar los guardrails actuales de PAPER y LIVE;
2. reutilizar el guardrail existente;
3. agregar tests que demuestren que la estrategia no puede enviar órdenes reales;
4. no agregar secretos, tokens, credenciales o endpoints privados de trading;
5. no eliminar `Assert PAPER mode` ni otras comprobaciones de seguridad.

No cambiar sin autorización:
- variables o secretos GitHub;
- modo de trading;
- horarios de workflows;
- símbolo/instrumento;
- riesgo por operación, límites de posición, kill switch, fees o slippage;
- thresholds globales del bot;
- workflows o sesiones PAPER activos.

No iniciar, detener, cancelar ni despachar workflows o sesiones PAPER como parte de esta implementación, salvo autorización explícita.

## 7. Gestión de riesgo y ejecución

Reutilizar la gestión de riesgo PAPER existente. No crear una gestión paralela.

- Respetar límites de posición y tamaño ya configurados.
- SL y TP deben definirse mediante reglas compatibles con el motor actual y ser configurables por estrategia.
- Si no existe una regla segura de SL/TP para el patrón, no abrir la operación: registrar `rejected_missing_risk_parameters`.
- Nunca operar sin stop-loss válido, si el motor lo requiere.
- Evitar entradas duplicadas en la misma vela.
- Considerar spread, fees y slippage simulados existentes; no asumir que son cero.
- No aumentar riesgo ni límites de posiciones.

## 8. Registro, auditoría y Telegram

Usar persistencia y eventos actuales. Toda detección debe poder reconstruirse.

Registrar al menos:
- estrategia y versión;
- patrón(es) detectado(s);
- BUY/SELL;
- símbolo e intervalo;
- timestamp de la vela cerrada;
- OHLC que sustentó la detección;
- parámetros/regla aplicada;
- señal aceptada o rechazada;
- razón de rechazo;
- trade/position ID si se ejecutó;
- entry, SL, TP y salida;
- resultado, fees, slippage, PnL y duración.

Inspeccionar comandos Telegram actuales y añadir comandos de consulta, siguiendo la convención existente, si es razonable. No romper ni renombrar comandos existentes.

Propuesta de consultas (adaptar a la arquitectura y documentar los nombres finales):
- estado de la estrategia Candlestick;
- últimos patrones detectados;
- últimas señales BUY/SELL;
- razones de rechazo;
- operaciones PAPER abiertas/cerradas;
- estadísticas por patrón.

Los comandos nuevos deben ser de lectura. No introducir comandos que cambien el modo de trading o creen operaciones manuales.

## 9. Métricas y evaluación

Crear métricas separadas por patrón y globales:
- detecciones;
- señales aceptadas/rechazadas;
- operaciones cerradas;
- win rate;
- profit factor;
- PnL neto después de fees/slippage simulados;
- drawdown máximo;
- promedio de ganancia/pérdida;
- duración media;
- expectancy;
- resultados por BUY/SELL;
- resultados por símbolo y timeframe.

No declarar que un patrón o estrategia es rentable con muestras pequeñas. No optimizar ni modificar parámetros automáticamente en esta fase.

La validación inicial debe acumular al menos **100 operaciones PAPER cerradas** antes de emitir una evaluación global de aceptación/rechazo, salvo que el usuario autorice posteriormente otro criterio. Mostrar métricas provisionales mientras tanto, claramente marcadas como no concluyentes.

## 10. Pruebas requeridas

Implementar tests unitarios para:
- detección positiva de cada patrón;
- casos negativos y casi-patrones;
- cuerpos/sombras/rangos extremos;
- velas inválidas y datos incompletos;
- patrón solo al cierre de vela;
- no lookahead;
- una señal por patrón/vela;
- múltiples patrones simultáneos;
- conflicto BUY/SELL;
- idempotencia/replay;
- persistencia de detección, señal y trade;
- rechazo por falta de datos o parámetros de riesgo;
- guardrail PAPER y ausencia de ruta LIVE;
- estadísticas por patrón.

Añadir tests de integración al motor existente si el entorno lo permite. Ejecutar las comprobaciones que sean viables (build, vet, tests) y reportar resultados reales; no afirmar que una prueba pasó si no se ejecutó.

## 11. Plan de implementación por fases

### Fase 0 — Auditoría
- Inspeccionar arquitectura, interfaces, persistencia, engine PAPER, WEEX, Telegram, workflows y tests.
- Identificar los puntos de integración y proponer una lista de archivos que se modificarán.
- No hacer cambios todavía si la integración implica alterar guardrails, workflows, estrategia anterior o configuración global.

### Fase 1 — Diseño y detector
- Crear detector modular y reglas cuantitativas.
- Añadir parámetros por patrón, configurables y documentados.
- Implementar patrones uno a uno con tests.
- Revisar la anomalía de Morning Star descrita arriba.

### Fase 2 — Integración PAPER
- Conectar el detector a la interfaz de estrategia existente.
- Evaluar en cierre de vela.
- Enviar señal al motor PAPER existente.
- Mantener guardrails y gestión de riesgo existentes.
- Evitar duplicados y asegurar idempotencia.

### Fase 3 — Persistencia y auditoría
- Guardar detecciones, señales, motivos, operaciones y resultados.
- Usar esquema/migraciones compatibles con datos existentes.
- No borrar ni reinicializar DB.
- Comprobar replay y recuperación.

### Fase 4 — Telegram
- Añadir consultas read-only para estado, patrones, señales, rechazos, trades y estadísticas.
- Documentar `/help`.
- No usar Telegram para activar LIVE ni modificar riesgo.

### Fase 5 — Validación local
- Ejecutar build, vet y tests relevantes.
- Verificar que Investing Bulls sigue compilando y sin cambios de comportamiento.
- Verificar que Chandelier no se introduce como fallback.
- Revisar diff y reportar archivos modificados.

### Fase 6 — Informe
Entregar:
- resumen arquitectónico;
- lista de archivos modificados;
- catálogo de patrones y reglas;
- comandos Telegram incorporados;
- tests ejecutados y resultados;
- limitaciones conocidas;
- instrucciones de prueba PAPER manual, sin ejecutarla;
- riesgos pendientes.

## 12. Límites de autorización Git

OpenCode puede modificar código en una rama de trabajo apropiada para esta tarea, implementar, testear y preparar commits locales si es compatible con las reglas del repositorio.

**No autorizado sin confirmación expresa del usuario:**
- merge a `main` o cualquier rama protegida;
- merge de PR;
- push, force push o reescritura de historia;
- borrar ramas, worktrees o archivos del usuario;
- `git reset --hard`, `git clean`, restauraciones destructivas;
- cancelar o iniciar workflows/sesiones PAPER;
- alterar secrets, variables, horarios, símbolo, riesgo o límites globales.

Preservar cambios de Joel y de Pedro. Antes de editar, revisar estado de Git y trabajar sin destruir cambios existentes.

## 13. Criterios de aceptación

La tarea se considera implementada cuando:
- los patrones implementados tienen definiciones deterministas y tests;
- se evalúan velas cerradas sin lookahead;
- la estrategia está aislada de Investing Bulls;
- señales y motivos son persistidos y auditables;
- el motor solo ejecuta PAPER;
- las operaciones respetan guardrails existentes;
- no hay entradas duplicadas por vela;
- Telegram permite consultar detecciones y resultados;
- métricas por patrón están disponibles;
- build/tests reportados con evidencia;
- no se han iniciado pruebas operativas ni realizado merges/pushes sin autorización.

---

**Principio rector:** primero reconocer, registrar y medir. No asumir rentabilidad. No activar LIVE. Mantener Investing Bulls intacta hasta que existan datos PAPER comparables y una decisión explícita del usuario.
