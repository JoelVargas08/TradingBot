package strategymanager

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"tradingview-bot/internal/backtest"
	"tradingview-bot/internal/candlestickpatterns"
	"tradingview-bot/internal/domain"
	"tradingview-bot/internal/ibeval"
	"tradingview-bot/internal/investingbulls"
	"tradingview-bot/internal/strategies"
)

// StrategyNone deja el motor sin estrategia: recibe velas pero no evalúa ni
// publica señales. Es la selección explícita de una sesión que solo debe
// operar con Investing Bulls, para que Chandelier nunca actúe como sustituto.
const StrategyNone = "none"

// SignalPublisher es el bus que recibe las señales generadas por una estrategia.
type SignalPublisher interface {
	Publish(context.Context, domain.SignalEvent) error
}

type CandlestickRecorder interface {
	RecordDetection(context.Context, string, string, candlestickpatterns.Result, string, string, string) error
}

// LiveEngine evalúa la estrategia activa sobre las velas cerradas recibidas
// desde TradingView y publica las señales en el mismo bus que ya consume el
// processor/paper engine.
type LiveEngine struct {
	candles             CandleSource
	strategies          domain.StrategyStore
	publisher           SignalPublisher
	recorder            ibeval.Recorder
	candlestick         *candlestickpatterns.Detector
	candlestickRecorder CandlestickRecorder

	mu         sync.RWMutex
	strategyID string
	symbol     string
	timeframe  string
	source     string
	lastBar    map[string]int64

	// Auditoría del motor: estado observable, errores recientes y protección
	// frente a velas recuperadas demasiado tarde para operar.
	maxBarLag time.Duration
	events    ibeval.EngineEventRecorder
	now       func() time.Time
	audit     liveAudit
}

func NewLiveEngine(candles CandleSource, strategyStore domain.StrategyStore, publisher SignalPublisher) *LiveEngine {
	return &LiveEngine{
		candles:     candles,
		strategies:  strategyStore,
		publisher:   publisher,
		strategyID:  "chandelier",
		symbol:      "BTCUSDT",
		timeframe:   "1h",
		source:      "tradingview",
		lastBar:     make(map[string]int64),
		candlestick: candlestickpatterns.Default(),
	}
}

// SetIBRecorder activa el registro persistente de evaluaciones y el Outbox
// recuperable para Investing Bulls. Sin recorder se conserva la publicación
// directa (útil en pruebas y en despliegues sin persistencia V2).
func (e *LiveEngine) SetIBRecorder(r ibeval.Recorder) *LiveEngine {
	e.recorder = r
	return e
}

func (e *LiveEngine) SetCandlestickDetector(d *candlestickpatterns.Detector) *LiveEngine {
	if d != nil {
		e.candlestick = d
	}
	return e
}

func (e *LiveEngine) SetCandlestickRecorder(r CandlestickRecorder) *LiveEngine {
	e.candlestickRecorder = r
	return e
}

// SetSource identifica el origen de los datos (tradingview | weex) en el Meta
// de las señales emitidas.
func (e *LiveEngine) SetSource(source string) {
	if strings.TrimSpace(source) == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.source = strings.TrimSpace(source)
}

func (e *LiveEngine) SetSelection(strategyID, symbol, timeframe string) error {
	if strings.TrimSpace(strategyID) == "" || strings.TrimSpace(symbol) == "" || strings.TrimSpace(timeframe) == "" {
		return fmt.Errorf("estrategia, símbolo y temporalidad son requeridos")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.strategyID = strings.TrimSpace(strategyID)
	e.symbol = strings.TrimSpace(symbol)
	e.timeframe = strings.TrimSpace(timeframe)
	return nil
}

func (e *LiveEngine) Selection() (string, string, string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.strategyID, e.symbol, e.timeframe
}

func (e *LiveEngine) evaluateCandlestick(ctx context.Context, sid, source string, k domain.Kline, ks []domain.Kline, idx int) error {
	if e.candlestick == nil {
		e.candlestick = candlestickpatterns.Default()
	}
	result, err := e.candlestick.Evaluate(ks)
	if err != nil {
		return fmt.Errorf("evaluando patrones de velas %s: %w", sid, err)
	}
	event, ok := result.ToSignalEvent(k.Symbol, k.Timeframe, time.Now().UTC())
	signalKey := ""
	if ok {
		event.Meta["source"] = source
		signalKey, _ = event.Meta["candlestick_signal_key"].(string)
	}
	if e.candlestickRecorder != nil && len(result.Detections) > 0 {
		status := "rejected"
		if ok {
			status = "accepted"
		}
		if rerr := e.candlestickRecorder.RecordDetection(ctx, k.Symbol, k.Timeframe, result, signalKey, status, result.RejectionReason); rerr != nil {
			return fmt.Errorf("persistiendo detección candlestick %s: %w", sid, rerr)
		}
	}
	if !ok {
		return nil
	}
	return e.publisher.Publish(ctx, event)
}

// OnCandle evalúa únicamente velas cerradas del símbolo/temporalidad activos.
// No genera señales duplicadas para la misma barra.
func (e *LiveEngine) OnCandle(ctx context.Context, k domain.Kline) error {
	if !k.Closed {
		return nil
	}
	sid, symbol, timeframe := e.Selection()
	if sid == StrategyNone {
		return nil
	}
	if !strings.EqualFold(k.Symbol, symbol) || !strings.EqualFold(k.Timeframe, timeframe) {
		return nil
	}

	e.mu.RLock()
	source := e.source
	e.mu.RUnlock()

	key := sid + "|" + k.Symbol + "|" + k.Timeframe
	ts := k.Start.UnixMilli()
	e.mu.Lock()
	if e.lastBar[key] >= ts {
		e.mu.Unlock()
		return nil
	}
	e.lastBar[key] = ts
	e.mu.Unlock()
	e.noteCandle(k)

	ks, err := e.candles.RecentCandles(ctx, k.Symbol, k.Timeframe, 300)
	if err != nil {
		return fmt.Errorf("cargando velas para estrategia %s: %w", sid, err)
	}
	if len(ks) < 3 {
		return nil
	}
	idx := len(ks) - 1

	if sid == candlestickpatterns.StrategyID {
		return e.evaluateCandlestick(ctx, sid, source, k, ks, idx)
	}

	var dir domain.Direction
	if sid == "chandelier" {
		d := strategies.DefaultChandelier().Signal(idx, ks)
		switch d {
		case backtest.SignalLong:
			dir = domain.DirectionBuy
		case backtest.SignalShort:
			dir = domain.DirectionSell
		default:
			return nil
		}
	} else {
		if e.strategies == nil {
			return fmt.Errorf("store de estrategias no configurado")
		}
		st, err := e.strategies.GetStrategy(ctx, sid)
		if err != nil {
			e.noteError(ctx, ibeval.EngineEventStoreError, sid, k, "", err)
			return fmt.Errorf("leyendo estrategia %s: %w", sid, err)
		}
		if st.Status != domain.StrategyActive {
			return nil
		}
		if strings.HasPrefix(st.Source, "investing_bulls_learn_mtf") {
			fingerprint := ibeval.Fingerprint(st.Spec)
			modelVersion := ibeval.ModelVersion(st.Spec)
			evaluationKey := ibeval.EvaluationKey(sid, k.Symbol, k.Timeframe, k.Start, fingerprint)
			publicationKey := ibeval.PublicationKey(sid, k.Symbol, k.Timeframe, k.Start)
			now := time.Now().UTC()
			// La reserva SQLite es la autoridad: si la barra ya fue evaluada,
			// está en curso o quedó interrumpida, no se reevalúa ni publica.
			reserver, canReserve := e.recorder.(ibeval.ReservationStore)
			if e.recorder != nil && canReserve {
				started, berr := reserver.BeginEvaluation(ctx, ibeval.EvaluationRecord{
					EvaluationKey:    evaluationKey,
					PublicationKey:   publicationKey,
					StrategyID:       sid,
					Symbol:           k.Symbol,
					Timeframe:        k.Timeframe,
					BarTS:            k.Start,
					ModelFingerprint: fingerprint,
					ModelVersion:     modelVersion,
					Status:           ibeval.EvalRunning,
					CreatedAt:        now,
				})
				if berr != nil {
					// Un fallo de reserva no deja estado: permitir que una
					// reentrega de la misma vela lo reintente.
					e.mu.Lock()
					e.lastBar[key] = 0
					e.mu.Unlock()
					e.noteError(ctx, ibeval.EngineEventReserveError, sid, k, evaluationKey, berr)
					return fmt.Errorf("reservando evaluación IB %s: %w", sid, berr)
				}
				if !started {
					return nil
				}
			}

			// Una vela que cierra mucho antes de llegar (recuperada tras una
			// caída) no se evalúa: se registra como dato atrasado, no como
			// rechazo de la estrategia, y nunca produce una señal PAPER.
			if stale, decision, _ := e.barIsStale(k); stale {
				return e.recordStaleBar(ctx, ibeval.EvaluationRecord{
					EvaluationKey: evaluationKey, PublicationKey: publicationKey, StrategyID: sid,
					Symbol: k.Symbol, Timeframe: k.Timeframe, BarTS: k.Start, ModelFingerprint: fingerprint,
					ModelVersion: modelVersion, CreatedAt: now,
				}, k, decision, canReserve, reserver)
			}

			ev, ok, trace, err := investingbulls.EvaluateLiveWithTrace(ctx, e.candles, st, k)
			trace.EvaluationKey, trace.ModelVersion = evaluationKey, modelVersion
			signalKey := ""
			if ok {
				signalKey = ev.IdempotencyKey()
				trace.SignalKey = signalKey
			}
			status := ibeval.EvalAccepted
			reason := trace.FinalReason
			switch {
			case err != nil:
				status = ibeval.EvalError
				reason = err.Error()
			case !ok:
				status = ibeval.EvalRejected
				if reason == "" {
					reason = "rechazada_sin_motivo"
				}
			}
			e.noteEvaluation(status, reason, evaluationKey)
			if err != nil {
				e.noteError(ctx, ibeval.EngineEventEvalError, sid, k, evaluationKey, err)
			}
			var msg *ibeval.OutboxMessage
			if ok {
				if ev.Meta == nil {
					ev.Meta = map[string]any{}
				}
				ev.Meta[ibeval.MetaModelHash] = fingerprint
				ev.Meta[ibeval.MetaModelVersion] = modelVersion
				msg, err = ibeval.NewOutboxMessage(ev, evaluationKey, publicationKey, now)
				if err != nil {
					e.noteError(ctx, ibeval.EngineEventPersistError, sid, k, evaluationKey, err)
					return fmt.Errorf("preparando Outbox IB %s: %w", sid, err)
				}
			}
			if e.recorder != nil {
				rec := ibeval.EvaluationRecord{
					EvaluationKey:    evaluationKey,
					PublicationKey:   publicationKey,
					StrategyID:       sid,
					Symbol:           k.Symbol,
					Timeframe:        k.Timeframe,
					BarTS:            k.Start,
					ModelFingerprint: fingerprint,
					ModelVersion:     modelVersion,
					Status:           status,
					Reason:           reason,
					SignalKey:        signalKey,
					Trace:            trace,
					CreatedAt:        now,
				}
				if canReserve {
					if _, ferr := reserver.FinishEvaluation(ctx, rec, msg); ferr != nil {
						// La reserva queda `running` y la recuperación la marcará
						// `interrupted`: no se publica ni se reejecuta. El fallo
						// queda registrado como error observable del motor.
						e.noteError(ctx, ibeval.EngineEventPersistError, sid, k, evaluationKey, ferr)
						return fmt.Errorf("cerrando evaluación IB %s: %w", sid, ferr)
					}
					return nil
				}
				created, _, rerr := e.recorder.RecordEvaluation(ctx, rec, msg)
				if rerr != nil {
					// Permitir que una reentrega de la misma vela reintente el
					// registro; sin esto, un fallo transitorio de SQLite perdería
					// la evaluación hasta la siguiente barra.
					e.mu.Lock()
					e.lastBar[key] = 0
					e.mu.Unlock()
					e.noteError(ctx, ibeval.EngineEventPersistError, sid, k, evaluationKey, rerr)
					return fmt.Errorf("persistiendo evaluación IB %s: %w", sid, rerr)
				}
				_ = created
				return nil
			}
			if err != nil {
				return fmt.Errorf("evaluando Investing Bulls %s: %w", sid, err)
			}
			if !ok {
				return nil
			}
			return e.publisher.Publish(ctx, ev)
		}
		spec, err := ParseSpec(st.Spec)
		if err != nil {
			return fmt.Errorf("spec %s: %w", sid, err)
		}
		eval := newEvalContext(ks, spec.Indicators)
		switch {
		case ruleMatches(eval, spec.Entries, "buy", idx):
			dir = domain.DirectionBuy
		case ruleMatches(eval, spec.Entries, "sell", idx):
			dir = domain.DirectionSell
		default:
			return nil
		}
	}

	ev := domain.SignalEvent{
		StrategyID: sid,
		Symbol:     k.Symbol,
		Timeframe:  k.Timeframe,
		Direction:  dir,
		Price:      k.Close,
		BarTS:      k.Start,
		ReceivedAt: time.Now().UTC(),
		Meta: map[string]any{
			"source": source,
		},
	}
	return e.publisher.Publish(ctx, ev)
}
