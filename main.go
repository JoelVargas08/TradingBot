package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tradingview-bot/config"
	"tradingview-bot/handlers"
	"tradingview-bot/internal/bus"
	"tradingview-bot/internal/candlestickpatterns"
	"tradingview-bot/internal/detect"
	"tradingview-bot/internal/domain"
	"tradingview-bot/internal/evaluator"
	"tradingview-bot/internal/githubactions"
	"tradingview-bot/internal/health"
	"tradingview-bot/internal/ibeval"
	"tradingview-bot/internal/ingest"
	"tradingview-bot/internal/investingbulls"
	"tradingview-bot/internal/jobqueue"
	"tradingview-bot/internal/llm"
	"tradingview-bot/internal/ml"
	"tradingview-bot/internal/notifier"
	"tradingview-bot/internal/paper"
	"tradingview-bot/internal/pdf"
	"tradingview-bot/internal/processor"
	"tradingview-bot/internal/risk"
	"tradingview-bot/internal/sentiment"
	"tradingview-bot/internal/session"
	"tradingview-bot/internal/store"
	"tradingview-bot/internal/strategymanager"
	tginternal "tradingview-bot/internal/telegram"
	"tradingview-bot/models"
	"tradingview-bot/services"
	"tradingview-bot/storage"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const (
	maxWebhookBody  = 64 << 10 // 64KB
	maxUploadBytes  = 15 << 20 // 15MB
	downloadTimeout = 60 * time.Second
	// telegramHTTPTimeout acota cada llamada HTTP a Telegram. Sin timeout el
	// runner puede quedarse colgado esperando un long poll y la sesión PAPER
	// no cerraría al final de la ventana.
	telegramHTTPTimeout = 90 * time.Second
	// telegramPollTimeout es el long poll de Telegram. Debe ser menor que
	// telegramHTTPTimeout para que la respuesta llegue antes que el timeout.
	telegramPollTimeout = 50 * time.Second
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Error en configuración: %v", err)
	}
	if cfg.TelegramBotToken == "" {
		log.Fatal("TELEGRAM_BOT_TOKEN no está configurado")
	}

	// Persistencia de señales (SQLite)
	sqliteStore, err := store.Open(cfg.DBFile)
	if err != nil {
		log.Fatalf("Error abriendo base de datos: %v", err)
	}
	defer sqliteStore.Close()
	startupCtx, startupCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := sqliteStore.IntegrityCheck(startupCtx); err != nil {
		startupCancel()
		log.Fatalf("Base de datos SQLite no íntegra: %v", err)
	}
	// Recuperación IB: una evaluación `running` más antigua que el TTL quedó
	// interrumpida por un cierre inesperado. Se marca terminal y nunca se
	// reevalúa ni publica automáticamente.
	if cfg.IBPersistenceEnabled && cfg.IBRunningTTL > 0 {
		staleBefore := time.Now().UTC().Add(-cfg.IBRunningTTL)
		if n, err := sqliteStore.MarkInterrupted(startupCtx, staleBefore); err != nil {
			log.Printf("recuperación IB: %v", err)
		} else if n > 0 {
			log.Printf("recuperación IB: %d evaluaciones interrumpidas marcadas", n)
		}
	}
	startupCancel()

	// Bot de Telegram y servicio de envío. El cliente HTTP lleva timeout
	// propio para que un long poll bloqueado no deje el runner colgado.
	bot, err := tgbotapi.NewBotAPIWithClient(
		cfg.TelegramBotToken,
		tgbotapi.APIEndpoint,
		&http.Client{Timeout: telegramHTTPTimeout},
	)
	if err != nil {
		log.Fatalf("Error creando bot: %v", err)
	}
	log.Printf("Telegram conectado como @%s", bot.Self.UserName)
	log.Printf("Bot conectado: @%s (ID %d)", bot.Self.UserName, bot.Self.ID)

	info, err := bot.GetWebhookInfo()
	if err != nil {
		log.Printf("Advertencia consultando webhook de Telegram: %v", err)
	} else if info.URL != "" {
		log.Printf(
			"ADVERTENCIA: Telegram tiene un webhook configurado: %s",
			info.URL,
		)
		log.Printf(
			"El bot utiliza long polling; elimina el webhook antes de usar el listener",
		)
	}

	// Fase A: usamos polling, por lo que eliminamos cualquier webhook
	// anterior que pueda impedir que getUpdates funcione.
	if _, err := bot.Request(tgbotapi.DeleteWebhookConfig{
		DropPendingUpdates: false,
	}); err != nil {
		log.Fatalf("Error eliminando webhook de Telegram: %v", err)
	}

	log.Println("Webhook de Telegram eliminado; polling preparado")

	telegram := services.NewTelegramService(bot)

	// Gestión de usuarios con persistencia (archivo)
	userManager := models.NewUserManager()
	fileStorage := storage.NewFileStorage(cfg.StorageFile)
	users, err := fileStorage.Load()
	if err != nil {
		log.Fatalf("Error cargando estado guardado: %v", err)
	}
	userManager.Load(users)
	saveUsers := func() {
		if err := fileStorage.Save(userManager.SnapshotUsers()); err != nil {
			log.Printf("Error guardando estado: %v", err)
		}
	}

	// Pipeline de señales: bus → evaluador → notifier (rate-limit + retry)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Control de sesión de trading (Fase B)
	var tradingSession *session.Manager
	if cfg.TradingSessionEnabled {
		tradingSession = session.New(cfg.TradingSessionStartActive)
		if cfg.TradingSessionScheduleEnabled {
			startDur, errS := session.ParseClock(cfg.TradingSessionStart)
			endDur, errE := session.ParseClock(cfg.TradingSessionEnd)
			switch {
			case errS != nil:
				log.Fatalf("TRADING_SESSION_START inválido (%q): %v", cfg.TradingSessionStart, errS)
			case errE != nil:
				log.Fatalf("TRADING_SESSION_END inválido (%q): %v", cfg.TradingSessionEnd, errE)
			case startDur == endDur:
				log.Fatalf("horario inválido: TRADING_SESSION_START == TRADING_SESSION_END (%s → %s)", cfg.TradingSessionStart, cfg.TradingSessionEnd)
			}
			loc, errLoc := time.LoadLocation(cfg.TradingSessionTimezone)
			if errLoc != nil {
				log.Fatalf("TRADING_SESSION_TIMEZONE inválido (%q): %v", cfg.TradingSessionTimezone, errLoc)
			}
			if err := tradingSession.SetSchedule(session.Schedule{
				Enabled:  true,
				Start:    startDur,
				End:      endDur,
				Location: loc,
			}); err != nil {
				log.Fatalf("horario de sesión: %v", err)
			}
		}
		if tradingSession.IsActive() {
			log.Println("Sesión de trading: ACTIVA")
		} else {
			log.Println("Sesión de trading: DETENIDA")
		}
		if cfg.TradingSessionScheduleEnabled {
			log.Printf("Horario de sesión: %s → %s (%s)", cfg.TradingSessionStart, cfg.TradingSessionEnd, cfg.TradingSessionTimezone)
			go tradingSession.Run(ctx)
		}
	} else {
		log.Println("Sesión de trading: deshabilitada (TRADING_SESSION_ENABLED=false); las señales se ejecutan siempre")
	}

	// Pipeline de señales: bus → evaluador → notifier (rate-limit + retry)
	eventBus := bus.New(512)
	// Investing Bulls live: INVESTING_BULLS_STRATEGY_ID puede ser un ID
	// explícito o el alias estable "investing-bulls-mtf" (la estrategia MTF
	// activa más reciente del símbolo). Si no resuelve, IB no arranca y nada la
	// sustituye: el motor compartido solo opera Chandelier si se pide de forma
	// explícita (LIVE_STRATEGY).
	liveSymbol := strings.TrimSpace(os.Getenv("INVESTING_BULLS_SYMBOL"))
	if liveSymbol == "" {
		liveSymbol = "BTCUSDT"
	}
	strategies := strategyRuntime{
		IBRequested:        strings.TrimSpace(os.Getenv("INVESTING_BULLS_STRATEGY_ID")),
		CandlestickPrimary: cfg.CandlestickPrimary,
		PrimarySource:      strings.TrimSpace(cfg.PrimaryStrategy),
		DetectionTimeframe: cfg.CandleDetectionTimeframe,
	}
	if strategies.CandlestickPrimary && strategies.PrimarySource == "" {
		strategies.PrimarySource = "CANDLESTICK_PRIMARY=true"
	}
	strategies.Shared, strategies.SharedReason = sharedStrategyFor(cfg.LiveStrategy, strategies.IBRequested != "", strategies.CandlestickPrimary)
	sharedSymbol := cfg.TradingSymbol
	sharedTimeframe := cfg.TradingTimeframe
	var ibSelection *investingbulls.LiveSelection
	if strategies.CandlestickPrimary {
		sharedTimeframe = cfg.CandleDetectionTimeframe
		strategies.IBErr = errors.New("disabled_for_entries (candlestick_primary)")
	} else if selection, err := investingbulls.ResolveLive(ctx, sqliteStore, investingbulls.LiveRequest{
		Requested:        strategies.IBRequested,
		Symbol:           liveSymbol,
		MainTimeframe:    cfg.IBMainTimeframe,
		EntryTimeframe:   cfg.IBEntryTimeframe,
		ConfirmTimeframe: cfg.IBConfirmTimeframe,
		FeedTimeframes:   liveFeedTimeframes(cfg),
	}); err != nil {
		strategies.IBErr = err
	} else {
		ibSelection = &selection
	}
	if !strategies.CandlestickPrimary {
		if ibSelection != nil {
			explicitOther := cfg.LiveStrategy != "" &&
				!strings.EqualFold(cfg.LiveStrategy, ibSelection.Strategy.ID) &&
				!strings.EqualFold(cfg.LiveStrategy, investingbulls.LiveAlias)
			if explicitOther {
				strategies.IBErr = fmt.Errorf("LIVE_STRATEGY=%s tiene prioridad; Investing Bulls no se evalúa en paralelo", cfg.LiveStrategy)
				log.Printf("ADVERTENCIA: %v", strategies.IBErr)
			} else {
				strategies.IB = ibSelection
				strategies.Shared = ibSelection.Strategy.ID
				strategies.SharedReason = "Investing Bulls resuelto en el motor compartido"
				if symbol := strings.TrimSpace(ibSelection.Model.Symbol); symbol != "" {
					sharedSymbol = symbol
				} else {
					sharedSymbol = liveSymbol
				}
				sharedTimeframe = ibSelection.Model.Timeframes.EntryTimeframe
			}
		}
		if ibSelection == nil && strings.EqualFold(cfg.LiveStrategy, investingbulls.LiveAlias) {
			strategies.Shared = strategymanager.StrategyNone
			strategies.SharedReason = "alias Investing Bulls no resuelto: sin estrategia"
		}
	}
	for _, line := range strategies.LogLines() {
		log.Println(line)
	}
	evaluatorSvc := evaluator.NewWithPolicy(sqliteStore, evaluator.PolicyIdempotency)
	notifierSvc := notifier.New(telegram, userManager, notifier.Config{})
	notifierSvc.Start(ctx)

	// Gestión de riesgo y posiciones
	var riskManager *risk.Manager
	var paperEngine *paper.Engine
	ibProfile := risk.DefaultIBRiskProfile()
	if err := ibProfile.Validate(); err != nil {
		log.Fatalf("perfil de riesgo Investing Bulls inválido: %v", err)
	}
	if cfg.IBMaxStopPct > risk.IBStopMaxPct {
		log.Fatalf("INVESTING_BULLS_MAX_STOP=%.4f excede el tope del perfil IB %.4f", cfg.IBMaxStopPct, risk.IBStopMaxPct)
	}
	if cfg.RiskEnabled {
		riskCfg := risk.Config{
			RiskPct:          cfg.RiskPct,
			MinRR:            cfg.MinRR,
			MaxOpenPositions: cfg.MaxOpenPositions,
			KillSwitchPct:    cfg.KillSwitchPct,
			StartingBalance:  cfg.StartingBalance,
			DefaultStopPct:   cfg.DefaultStopPct,
		}
		riskManager = risk.New(sqliteStore, riskCfg)
		paperEngine = paper.New(sqliteStore, riskManager, paper.Config{}).
			SetMarkStore(sqliteStore).
			SetTracer(sqliteStore).
			SetCandlestickLinkRecorder(sqliteStore).
			SetCandlestickExecutionRecorder(sqliteStore).
			SetSessionGate(tradingSession).
			SetEntryGate(func() bool {
				return tradingSession == nil || tradingSession.IsActive()
			})
		if strategies.CandlestickPrimary {
			paperEngine.SetEntryStrategyFilter(func(strategyID string) bool {
				return strings.EqualFold(strategyID, domain.StrategyCandlestick)
			})
			log.Println("Paper: nuevas entradas limitadas a candlestick-patterns (candlestick_primary)")
		}
		// Inicializar la cuenta con Equity/PeakEquity en el primer arranque; no
		// esperar al primer cierre de posición.
		if _, err := sqliteStore.GetAccount(ctx); errors.Is(err, domain.ErrNotFound) {
			starting := cfg.StartingBalance
			if err := sqliteStore.UpdateAccount(ctx, domain.Account{
				Balance:        starting,
				Equity:         starting,
				InitialBalance: starting,
				PeakEquity:     starting,
				UpdatedAt:      time.Now(),
			}); err != nil {
				log.Fatalf("inicializando cuenta: %v", err)
			}
		}
		log.Printf("Gestión de riesgo activa: %d posiciones máx, R/R %v:1, kill-switch %.0f%%",
			cfg.MaxOpenPositions, cfg.MinRR, cfg.KillSwitchPct*100)
		if err := paperEngine.Recover(ctx); err != nil {
			log.Fatalf("recuperación segura de paper trading: %v", err)
		}
		if err := paperEngine.ReconcileOpenPositions(ctx); err != nil {
			log.Fatalf("reconciliación de posiciones paper: %v", err)
		}
		log.Printf("Paper trading activo: fees %.3f%%, slippage %.3f%% por operación (Simulado)",
			paper.Config{}.FeeRate*100, paper.Config{}.SlippageRate*100)
	}

	// El processor ejecuta señales a través del Paper Engine cuando existe;
	// así los cierres por señal contraria también aplican fees/slippage.
	processorPositionController := domain.PositionController(riskManager)
	if paperEngine != nil {
		processorPositionController = paperEngine
	}
	processorSvc := processor.New(eventBus, sqliteStore, evaluatorSvc, notifierSvc, processorPositionController, tradingSession, 10000)
	processorSvc.SetCandlestickExecutionRecorder(sqliteStore)
	processorSvc.SetCandlestickShadow(cfg.CandlestickShadow)
	if cfg.IBPersistenceEnabled {
		processorSvc.SetIBReceipts(sqliteStore)
		processorSvc.SetIBPaperLease(cfg.IBPaperLease)
	}
	processorSvc.Start(ctx)

	// Validador PAPER de Investing Bulls: la decisión definitiva se toma
	// únicamente al cerrar la muestra mínima configurada (100 por defecto).
	if strategies.CandlestickPrimary {
		log.Println("Validador IB: no iniciado (candlestick_primary)")
	} else if strategies.IB != nil && tradingSession != nil && paperEngine != nil {
		go monitorInvestingBullsPaperValidation(ctx, sqliteStore, tradingSession, strategies.IB.Strategy.ID, userManager, telegram, cfg)
	}

	// Motor de estrategia en vivo compartido: TradingView (webhook) y WEEX
	// (MarketDataService) alimentan el mismo motor; las señales se publican en
	// el mismo bus que ya consume el processor/paper engine. Su estrategia es
	// una decisión explícita (strategies.Shared), nunca un fallback.
	liveEngine := strategymanager.NewLiveEngine(sqliteStore, sqliteStore, eventBus)
	if cfg.IBPersistenceEnabled {
		liveEngine.SetIBRecorder(sqliteStore)
	}
	liveEngine.SetCandlestickRecorder(sqliteStore)
	cpCfg := candlestickpatterns.DefaultConfig()
	cpCfg.RiskMode = cfg.CandleRiskMode
	cpCfg.StopLossPct = cfg.CandleStopLossPct
	cpCfg.TakeProfitPct = cfg.CandleTakeProfitPct
	cpCfg.LookbackBars = cfg.CandleLookbackBars
	cpCfg.RiskReward = cfg.MinRR
	cpDetector, err := candlestickpatterns.New(cpCfg)
	if err != nil {
		log.Fatalf("Configuración de candlestick-patterns inválida: %v", err)
	}
	liveEngine.SetCandlestickDetector(cpDetector)
	log.Printf("Candlestick patterns: riesgo=%s SL=%.4f TP=%.4f R/R mínimo=%.2f velas=%d", cpCfg.EffectiveRiskMode(), cpCfg.StopLossPct, cpCfg.TakeProfitPct, cpCfg.RiskReward, cpCfg.LookbackBars)
	// Auditoría del motor: errores persistidos en ops_events y protección
	// frente a velas recuperadas demasiado tarde (no se opera con precios viejos).
	liveEngine.SetEngineEventRecorder(sqliteStore).SetMaxBarLag(cfg.IBMaxBarLag)
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := sqliteStore.PruneOps(ctx, time.Now().UTC(), cfg.OpsEventsRetention, cfg.OpsEventsMaxRows); err != nil {
					log.Printf("retención ops_events: %v", err)
				} else if n > 0 {
					log.Printf("retención ops_events: %d registros podados", n)
				}
			}
		}
	}()
	if err := liveEngine.SetSelection(strategies.Shared, sharedSymbol, sharedTimeframe); err != nil {
		log.Fatalf("estrategia del motor compartido inválida: %v", err)
	}
	// Outbox IB: publica en el mismo bus que consume el processor. Si el proceso
	// cae entre publicar y confirmar, el lease vence y se reintenta; el recibo
	// duradero evita duplicar notificación/PAPER.
	if cfg.IBPersistenceEnabled && !strategies.CandlestickPrimary {
		outboxWorker := ibeval.NewOutboxWorker(sqliteStore, eventBus, ibeval.WorkerConfig{
			Lease:        cfg.IBOutboxLease,
			Visibility:   cfg.IBOutboxVisibility,
			MaxAttempts:  cfg.IBOutboxMaxAttempts,
			PollInterval: cfg.IBOutboxWorkerInterval,
		})
		go outboxWorker.Run(ctx)
	} else if cfg.IBPersistenceEnabled {
		log.Println("Outbox IB pausado (candlestick_primary); sin publicaciones IB")
	}
	if cfg.IBPersistenceEnabled {
		go func() {
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					n, err := sqliteStore.PruneIB(ctx, time.Now().UTC(), cfg.IBOutboxRetention, cfg.IBEvaluationRetention)
					if err != nil {
						log.Printf("retención IB: %v", err)
					} else if n > 0 {
						log.Printf("retención IB: %d registros podados", n)
					}
				}
			}
		}()
	}

	// Modo de ejecución (Fase 6)
	if cfg.Mode == "live" {
		log.Fatalf("MODE=live requiere un adaptador de broker configurado; actualmente solo está disponible paper trading")
	}
	log.Printf("Modo %s: las señales generan posiciones en el libro de %s (sin broker externo)", cfg.Mode, cfg.DBFile)

	// Motor de señales con IA (Fase 5) → publica en el mismo bus
	var mlEngine *ml.Engine
	if cfg.MLEnabled && strategies.CandlestickPrimary {
		log.Println("Motor ML pausado (candlestick_primary); sin publicadores adicionales")
	} else if cfg.MLEnabled {
		mlClient := ml.NewClient(ml.Config{
			URL:        cfg.MLURL,
			StrategyID: cfg.MLStrategyID,
			Window:     cfg.MLWindow,
			Confidence: cfg.MLConfidence,
			Cooldown:   cfg.MLCooldown,
			Timeout:    cfg.MLTimeout,
		})
		if err := mlClient.Health(ctx); err != nil {
			log.Printf("advertencia ML: %v (el bot arranca igual)", err)
		}
		mlEngine = ml.New(ml.Config{
			URL:        cfg.MLURL,
			StrategyID: cfg.MLStrategyID,
			Window:     cfg.MLWindow,
			Confidence: cfg.MLConfidence,
			Cooldown:   cfg.MLCooldown,
			Timeout:    cfg.MLTimeout,
		}, mlClient)
		log.Printf("Motor de señales con IA activo: %s (ventana %d, confianza %.0f%%, cooldown %s)",
			cfg.MLStrategyID, cfg.MLWindow, cfg.MLConfidence*100, cfg.MLCooldown)
	}

	// Ingesta de mercado (Binance WS) → detector de eventos → notifier
	if cfg.IngestEnabled {
		ingestCfg := ingest.Config{
			WSURL:       cfg.BinanceWSURL,
			RestURL:     cfg.BinanceRestURL,
			Symbols:     cfg.Symbols,
			Timeframes:  cfg.Timeframes,
			WatchTrades: cfg.WatchTrades,
		}
		source := ingest.NewBinance(ingestCfg)
		detector := detect.New(detect.Config{WhaleUSD: cfg.WhaleUSD})

		for _, symbol := range cfg.Symbols {
			for _, timeframe := range cfg.Timeframes {
				history, err := sqliteStore.RecentCandles(ctx, symbol, timeframe, detector.Window())
				if err != nil {
					log.Printf("cargando historia %s %s: %v", symbol, timeframe, err)
					continue
				}
				if len(history) > 0 {
					detector.Seed(symbol, timeframe, history)
				}
				if mlEngine != nil {
					mlHistory, err := sqliteStore.RecentCandles(ctx, symbol, timeframe, mlEngine.Window())
					if err != nil {
						log.Printf("cargando historia ML %s %s: %v", symbol, timeframe, err)
						continue
					}
					if len(mlHistory) > 0 {
						mlEngine.Seed(symbol, timeframe, mlHistory)
					}
				}
			}
		}

		backfiller := ingest.NewBackfiller(sqliteStore, cfg.BinanceRestURL)
		go func() {
			since := time.Now().AddDate(0, -1, 0)
			for _, symbol := range cfg.Symbols {
				n, err := backfiller.Backfill(ctx, symbol, "1h", since)
				if err != nil {
					log.Printf("backfill %s 1h: %v", symbol, err)
					continue
				}
				log.Printf("backfill %s 1h completado: %d velas", symbol, n)
			}
		}()

		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case k, ok := <-source.Candles():
					if !ok {
						return
					}
					if err := sqliteStore.SaveCandle(ctx, k); err != nil && !errors.Is(err, domain.ErrDuplicate) {
						log.Printf("guardando vela %s %s: %v", k.Symbol, k.Timeframe, err)
					}
					if err := liveEngine.OnCandle(ctx, k); err != nil {
						log.Printf("motor compartido live %s %s: %v", k.Symbol, k.Timeframe, err)
					}
					if paperEngine != nil && k.Closed {
						paperEngine.OnCandle(ctx, k)
						if err := paperEngine.MarkPrice(ctx, k); err != nil {
							log.Printf("paper mark-price %s %s: %v", k.Symbol, k.Timeframe, err)
						}
						paperEngine.CheckStops(ctx, k)
					}
					for _, ev := range detector.OnCandle(k) {
						if err := notifierSvc.NotifyText(ctx, detect.Format(ev)); err != nil {
							log.Printf("notificando evento de mercado: %v", err)
						}
					}
					if mlEngine != nil {
						evs, err := mlEngine.OnCandle(ctx, k)
						if err != nil {
							log.Printf("ml %s %s: %v", k.Symbol, k.Timeframe, err)
						}
						for _, ev := range evs {
							if err := eventBus.Publish(ctx, ev); err != nil {
								log.Printf("publicando señal ML %s: %v", ev.Key(), err)
							}
						}
					}
				}
			}
		}()

		if cfg.WatchTrades {
			go func() {
				for {
					select {
					case <-ctx.Done():
						return
					case t, ok := <-source.Trades():
						if !ok {
							return
						}
						for _, ev := range detector.OnTrade(t) {
							if err := notifierSvc.NotifyText(ctx, detect.Format(ev)); err != nil {
								log.Printf("notificando whale trade: %v", err)
							}
						}
					}
				}
			}()
		}

		go func() {
			if err := source.Start(ctx); err != nil {
				log.Printf("Error iniciando ingesta (el bot continúa): %v", err)
			}
		}()
	}

	// Fuente de mercado WEEX (Fase 2): backfill + WebSocket alimentan
	// CandleStore y LiveEngine sin depender de TradingView. Activo solo con
	// MARKET_DATA_PROVIDER=weex.
	var marketDataService *ingest.MarketDataService
	var marketCommands *handlers.MarketCommands
	var feedMonitor *health.Monitor
	var weexProvider *ingest.WeexProvider
	if cfg.MarketDataProvider == "weex" {
		if cfg.IngestEnabled {
			log.Println("ADVERTENCIA: MARKET_DATA_PROVIDER=weex e INGEST_ENABLED=true; dos fuentes podrían escribir la misma serie")
		}
		weexProvider = ingest.NewWEEXProvider(sqliteStore, ingest.WeexConfig{
			RestURL:   cfg.WeexRestURL,
			WSURL:     cfg.WeexWSURL,
			PriceType: cfg.WeexPriceType,
		})
		// Eventos de ingestión (huecos, recuperaciones, desconexiones) en
		// ops_events para auditarlos desde Telegram tras un reinicio.
		weexProvider.SetEventSink(sqliteStore)
		// El motor compartido recibe el feed WEEX (incluido Investing Bulls ya
		// integrado en él). El motor ML se suscribe al timeframe primario para
		// no aplicar un modelo 1h a velas 5m/15m.
		var weexSink ingest.CandleSink = liveEngine
		feeds := make([]ingest.CandleSink, 0, 1)
		if mlEngine != nil {
			feeds = append(feeds, ml.NewSignalSink(mlEngine, eventBus, sqliteStore, cfg.TradingSymbol, cfg.TradingTimeframe))
		}
		if len(feeds) > 0 {
			weexSink = &candleFanout{primary: liveEngine, feed: feeds}
		}
		marketDataService = ingest.NewMarketDataService(weexProvider, sqliteStore, weexSink, cfg.WeexPriceType, cfg.WeexBackfillBars)
		if paperEngine != nil {
			marketDataService.SetRiskMonitor(paperEngine)
			log.Println("Paper SL/TP monitorizado con velas abiertas WEEX")
		}
		marketCommands = handlers.NewMarketCommands(telegram, marketDataService)
		marketCommands.SetSelectionGuard(func(strategyID, symbol, timeframe string) error {
			if !strategies.CandlestickPrimary {
				return nil
			}
			if !strings.EqualFold(strings.TrimSpace(strategyID), domain.StrategyCandlestick) {
				return fmt.Errorf("Candlestick Primary activo: %q no puede abrir nuevas entradas; requiere cambio explícito de PRIMARY_STRATEGY/CANDLESTICK_PRIMARY", strategyID)
			}
			if tf := strings.ToLower(strings.TrimSpace(timeframe)); tf != "" && tf != cfg.CandleDetectionTimeframe {
				return fmt.Errorf("Candlestick Primary activo: la temporalidad de detección debe ser %s", cfg.CandleDetectionTimeframe)
			}
			return nil
		}).SetStatusNote(func() string {
			return strings.Join(strategies.Lines(), "\n")
		})
		// Mantener siempre disponibles los timeframes MTF de Investing Bulls
		// (15m/5m) además del timeframe primario. El aprendizaje (/learnibmtf)
		// puede ejecutarse antes de activar una estrategia LIVE, por lo que el
		// backfill MTF no debe depender de investingBullsLive != nil.
		var extras []string
		for _, tf := range []string{cfg.TradingTimeframe, cfg.IBMainTimeframe, cfg.IBEntryTimeframe, cfg.IBConfirmTimeframe} {
			tf = strings.TrimSpace(tf)
			if tf != "" && !strings.EqualFold(tf, sharedTimeframe) {
				extras = append(extras, tf)
			}
		}
		if len(extras) > 0 {
			if err := marketDataService.SetTimeframes(extras); err != nil {
				log.Fatalf("timeframes MTF inválidos (%v): %v", extras, err)
			}
		}
		if err := marketDataService.SetSelection(strategies.Shared, sharedSymbol, sharedTimeframe); err != nil {
			log.Fatalf("selección de mercado WEEX inválida: %v", err)
		}
		liveEngine.SetSource("weex")
		go func() {
			if err := marketDataService.Run(ctx); err != nil {
				log.Printf("market data service finalizado: %v", err)
			}
		}()
		log.Printf("Fuente de mercado WEEX activa: %s %s %s (backfill %d velas)", sharedSymbol, sharedTimeframe, cfg.WeexPriceType, cfg.WeexBackfillBars)
		// Cortafuegos por feed stale (sec 32): si el feed no tiene datos
		// frescos, las señales se registran pero no abren posiciones nuevas.
		period, perr := health.ParsePeriod(sharedTimeframe)
		if perr != nil {
			period = time.Hour
		}
		mcfg := health.DefaultConfig()
		mcfg.StaleAfter = 5 * period
		mcfg.MaxTimestamps = 4 * period
		mcfg.MaxGap = 3 * period
		feedMonitor = health.NewMonitor(mcfg)
		processorSvc.SetFeedGate(feedMonitor)
		refreshFeedHealth := func() {
			m := marketDataService.Status()
			var recent []health.Candle
			if ks, err := sqliteStore.RecentCandles(ctx, m.Symbol, m.Timeframe, 6); err == nil {
				for _, k := range ks {
					if !k.Closed {
						continue
					}
					recent = append(recent, health.Candle{Start: k.Start, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close, Volume: k.Volume})
				}
			}
			snap := health.Snapshot{
				Provider:   m.Provider,
				Connected:  m.Connected,
				Symbol:     m.Symbol,
				Timeframe:  m.Timeframe,
				LastUpdate: m.LastUpdate,
				Recent:     recent,
			}
			if !m.LastCandle.Start.IsZero() {
				k := m.LastCandle
				snap.LastCandle = health.Candle{Start: k.Start, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close, Volume: k.Volume}
			}
			feedMonitor.Update(snap)
			if rep := feedMonitor.Latest(); rep.Stale {
				log.Printf("feed de mercado STALE (%s %s): %v", m.Symbol, m.Timeframe, rep.Reasons)
			}
		}
		refreshFeedHealth()
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					refreshFeedHealth()
				}
			}
		}()
	} else {
		log.Println("Fuente de mercado: TradingView (MARKET_DATA_PROVIDER vacío)")
	}

	// Sentimiento (Fear & Greed + CoinGecko trending) periódico
	if cfg.SentimentEnabled {
		sentimentClient := sentiment.New(sentiment.Config{CoinGeckoKey: cfg.CoinGeckoKey})
		go func() {
			ticker := time.NewTicker(cfg.SentimentInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					fg, err := sentimentClient.FearAndGreed(ctx)
					if err != nil {
						log.Printf("fear&greed: %v", err)
						continue
					}
					trending, err := sentimentClient.Trending(ctx)
					if err != nil {
						log.Printf("coingecko trending: %v", err)
						trending = nil
					}
					if err := notifierSvc.NotifyText(ctx, sentiment.BuildDigest(fg, trending)); err != nil {
						log.Printf("enviando digest de sentimiento: %v", err)
					}
				}
			}
		}()
	}

	// Dominancia BTC (rotación de riesgo altcoins) periódico
	if cfg.DominanceEnabled {
		sentimentClient := sentiment.New(sentiment.Config{CoinGeckoKey: cfg.CoinGeckoKey})
		go func() {
			ticker := time.NewTicker(cfg.SentimentInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					dom, err := sentimentClient.Dominance(ctx)
					if err != nil {
						log.Printf("dominancia: %v", err)
						continue
					}
					regime := "neutral"
					if dom.BTC >= cfg.DominanceBTCFloor {
						regime = "risk-off (BTC fuerte, reducir altcoins)"
					} else {
						regime = "risk-on (rotación hacia altcoins)"
					}
					if err := notifierSvc.NotifyText(ctx, fmt.Sprintf("🌐 <b>Regime BTC</b>: dominancia %.1f%% → %s", dom.BTC, regime)); err != nil {
						log.Printf("enviando régimen: %v", err)
					}
				}
			}
		}()
	}

	// Aprendizaje desde PDF (Fase 4): LLM + job queue + StrategyManager
	var strategyCommands *handlers.StrategyCommands
	if cfg.LLMEnabled {
		extractor := pdf.New()
		llmClient := llm.New(llm.Config{
			Provider: cfg.LLMProvider,
			APIKey:   cfg.LLMAPIKey,
			Model:    cfg.LLMModel,
			BaseURL:  cfg.LLMBaseURL,
		})
		thresholds := strategymanager.Thresholds{
			MinTrades:       cfg.MinTrades,
			MinWinRate:      cfg.MinWinRate,
			MinProfitFactor: cfg.MinProfitFactor,
			MinSharpe:       cfg.MinSharpe,
			MaxDrawdown:     cfg.MaxDrawdown,
		}
		sm := strategymanager.New(sqliteStore, sqliteStore, llmClient, thresholds)
		sc := handlers.NewStrategyCommands(telegram, sm, nil, extractor, cfg.UploadDir,
			func(ctx context.Context, fileID, destDir string) (string, error) {
				file, err := bot.GetFile(tgbotapi.FileConfig{FileID: fileID})
				if err != nil {
					return "", err
				}
				url := file.Link(bot.Token)
				path := filepath.Join(destDir, fmt.Sprintf("%s.pdf", fileID))
				if err := downloadFile(ctx, url, path); err != nil {
					return "", err
				}
				return path, nil
			})
		queue := jobqueue.New(jobqueue.Config{Workers: 1, QueueSize: 32, MaxAttempts: 3}, sc.JobHandler())
		sc.AttachQueue(queue)
		queue.OnDone(sc.OnDone())
		queue.OnFailed(sc.OnFailed())
		queue.Start(ctx)
		strategyCommands = sc
		log.Printf("Aprendizaje desde PDF activo (proveedor %s, modelo %s)", cfg.LLMProvider, cfg.LLMModel)
	}

	// Handlers
	positionsStore := domain.PositionStore(sqliteStore)
	if paperEngine != nil {
		positionsStore = paperEngine
	}
	workflowController := githubactions.NewFromEnv()
	commandsHandler := handlers.NewCommandsHandler(userManager, telegram, positionsStore, tradingSession, paperEngine, workflowController)
	feedTFs := liveFeedTimeframes(cfg)
	commandsHandler.SetSessionDetails(func() string {
		return sessionDetails(ctx, strategies, marketDataService, feedMonitor, sqliteStore, feedTFs, time.Now())
	})
	webhookHandler := handlers.NewWebhookHandler(eventBus, cfg.WebhookSecret, sqliteStore, sqliteStore, liveEngine)
	if strategies.CandlestickPrimary {
		strategies.CPSummary = candlestickSessionSummary(ctx, sqliteStore)
	}

	// Polling de Telegram. El listener (internal/telegram) conserva el offset
	// solo cuando el mensaje se ha gestionado con éxito: así ningún comando
	// se pierde y los errores de red se reintentan con backoff.
	dispatcher := &telegramDispatcher{
		commands:         commandsHandler,
		telegram:         telegram,
		strategyCommands: strategyCommands,
		marketCommands:   marketCommands,
		store:            sqliteStore,
		session:          tradingSession,
		cfg:              cfg,
	}
	if strategies.IB != nil {
		dispatcher.ibDiagDefault = strategies.IB.Strategy.ID + " " + liveSymbol
	}
	dispatcher.audit = newAuditSources(cfg, sqliteStore, liveEngine, weexProvider, marketDataService, tradingSession, strategies, liveSymbol)
	listener := tginternal.New(
		tginternal.NewBotFetcher(bot),
		dispatcher,
		tginternal.Options{
			PollTimeout: telegramPollTimeout,
			BaseBackoff: 2 * time.Second,
			MaxBackoff:  60 * time.Second,
			MaxAttempts: 3,
			Logf:        log.Printf,
		},
	)
	log.Println("Telegram polling iniciado; esperando mensajes...")
	go func() {
		if err := listener.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("Listener de Telegram finalizado: %v", err)
		}
	}()

	// Aviso de arranque: el usuario recibe la confirmación de que el bot está
	// trabajando aunque no haya conectado con Telegram durante la sesión.
	runID := ""
	if workflowController != nil {
		runID = workflowController.RunID()
	}
	notifyAdmin(telegram, cfg.TelegramAdminChatID,
		startupMessage(cfg, bot, tradingSession, runID, marketStatusOf(marketDataService))+
			"\n\n<b>Estrategias</b>\n"+strings.Join(strategies.Lines(), "\n"))

	// El feed de mercado es lo que respalda que el bot "empezó a trabajar":
	// cuando WEEX conecta se avisa con el dato real (una sola vez).  Si no
	// conecta en el margen, se avisa del problema en lugar de callarlo.
	if marketDataService != nil && !marketDataService.Status().Connected {
		service := marketDataService
		go waitForFeed(
			ctx,
			func() MarketStatus { return marketStatusOf(service) },
			feedReadyTimeout,
			feedPollInterval,
			func(text string) { notifyAdmin(telegram, cfg.TelegramAdminChatID, text) },
			log.Printf,
		)
	}

	// Servidor HTTP para webhooks
	mux := http.NewServeMux()
	mux.HandleFunc("/webhook", webhookHandler.HandleWebhook)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		status := map[string]any{"status": "ok", "paper": paperEngine != nil}
		if marketDataService != nil {
			m := marketDataService.Status()
			status["market_data"] = map[string]any{
				"provider":  m.Provider,
				"connected": m.Connected,
				"symbol":    m.Symbol,
				"timeframe": m.Timeframe,
			}
		}
		if feedMonitor != nil {
			rep := feedMonitor.Latest()
			status["market_health"] = map[string]any{
				"healthy": rep.Healthy,
				"stale":   rep.Stale,
				"reasons": rep.Reasons,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(status)
	})
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           recoverMiddleware(rateLimitMiddleware(maxBytesMiddleware(maxWebhookBody)(mux))),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	log.Printf("Bot iniciado: @%s", bot.Self.UserName)
	log.Printf("Servidor HTTP en puerto %s", cfg.Port)
	if cfg.WebhookSecret == "" {
		log.Println("AVISO: WEBHOOK_SECRET no configurado; POST /webhook rechazará alertas de TradingView")
	}
	log.Println("Endpoints:")
	log.Println("  POST /webhook - Recibir alertas de TradingView")
	log.Println("  GET /health - Health check")

	// Guardado periódico del estado de usuarios
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			saveUsers()
		}
	}()

	// Manejar señal de apagado o final de una ventana programada.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sessionDone := make(chan struct{})
	if tradingSession != nil && cfg.TradingSessionScheduleEnabled && cfg.TradingSessionExitAfterWindow {
		go func() {
			defer close(sessionDone)
			if tradingSession.IsActive() {
				if tradingSession.WaitUntilEnd(ctx) {
					log.Println("Ventana de trading finalizada; iniciando apagado limpio")
					cancel()
				}
				return
			}
			log.Println("Runner iniciado fuera de la ventana programada; apagado limpio")
			cancel()
		}()
	}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Error en servidor HTTP: %v", err)
		}
	}()
	select {
	case <-stop:
	case <-sessionDone:
	}
	log.Println("Apagando bot...")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Error en shutdown: %v", err)
	}
	saveUsers()
	checkpointCtx, checkpointCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := sqliteStore.Checkpoint(checkpointCtx); err != nil {
		log.Printf("checkpoint SQLite: %v", err)
	}
	checkpointCancel()
	// El listener se detiene con el contexto (cancel) y con el cierre del
	// servidor HTTP; no hace falta tocar el canal interno del bot.
	notifyAdmin(telegram, cfg.TelegramAdminChatID, shutdownMessage("fin de la sesión PAPER"))
}

// marketStatusOf adapta el estado del servicio de ingesta al resumen que usan
// los avisos, sin exponer el tipo concreto de WEEX.
func marketStatusOf(service *ingest.MarketDataService) MarketStatus {
	if service == nil {
		return MarketStatus{}
	}
	st := service.Status()
	return MarketStatus{
		Provider:  st.Provider,
		Connected: st.Connected,
		Symbol:    st.Symbol,
		Timeframe: st.Timeframe,
	}
}

func monitorInvestingBullsPaperValidation(
	ctx context.Context,
	store *store.Store,
	session *session.Manager,
	strategyID string,
	userManager *models.UserManager,
	telegram *services.TelegramService,
	cfg *config.Config,
) {
	minTrades := 100
	minWinRate := 0.75
	if cfg != nil {
		if cfg.IBValidationMinTrades > 0 {
			minTrades = cfg.IBValidationMinTrades
		}
		if cfg.IBValidationMinWinRate > 0 {
			minWinRate = cfg.IBValidationMinWinRate
		}
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	reportedPass := false
	notify := func(msg string) {
		sent := map[int64]bool{}
		if userManager != nil {
			for _, id := range userManager.ActiveUserIDs() {
				sent[id] = true
				telegram.SendMessage(id, msg)
			}
		}
		if cfg != nil && cfg.TelegramAdminChatID != 0 && !sent[cfg.TelegramAdminChatID] {
			telegram.SendMessage(cfg.TelegramAdminChatID, msg)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Cuentan todas las operaciones cerradas de esta estrategia, de
			// todas las sesiones: la base se restaura en cada ejecución de
			// GitHub Actions y el ID de la estrategia es único por aprendizaje.
			// Una ventana de 08:00-14:00 no basta para cerrar 100 operaciones.
			positions, err := store.ClosedPositions(ctx)
			if err != nil {
				log.Printf("IB paper validation: error leyendo operaciones cerradas: %v", err)
				continue
			}
			stats := computePaperValidation(positions, strategyID)
			if stats.Trades < minTrades {
				continue
			}
			report := formatPaperValidation(stats, minTrades, minWinRate)
			if stats.WinRate() < minWinRate {
				if session != nil && session.IsActive() {
					session.Stop()
				}
				st, err := store.GetStrategy(ctx, strategyID)
				if err == nil {
					st.Status = domain.StrategyRejected
					st.Error = fmt.Sprintf("PAPER rechazado tras %d operaciones: win rate %.2f%% < %.2f%%", stats.Trades, stats.WinRate()*100, minWinRate*100)
					st.UpdatedAt = time.Now().UTC()
					if err := store.UpsertStrategy(ctx, st); err != nil {
						log.Printf("IB paper validation: error rechazando %s: %v", strategyID, err)
					}
				}
				notify(fmt.Sprintf("🛑 <b>Investing Bulls rechazado</b>\n\nEstrategia: <code>%s</code>\n%s\n\n"+
					"La sesión PAPER fue detenida y no se abrirán nuevas operaciones.", strategyID, report))
				log.Printf("IB paper validation: REJECTED strategy=%s trades=%d winrate=%.2f%% net=%.2f pf=%.2f",
					strategyID, stats.Trades, stats.WinRate()*100, stats.NetPnL, stats.ProfitFactor())
				return
			}
			if reportedPass {
				continue
			}
			reportedPass = true
			st, err := store.GetStrategy(ctx, strategyID)
			if err != nil || strings.HasPrefix(st.Error, paperValidatedPrefix) {
				// Ya se informó en una sesión anterior.
				continue
			}
			st.Error = fmt.Sprintf("%s: %d operaciones, win rate %.2f%%, neto %.2f USDT (no habilita LIVE)",
				paperValidatedPrefix, stats.Trades, stats.WinRate()*100, stats.NetPnL)
			st.UpdatedAt = time.Now().UTC()
			if err := store.UpsertStrategy(ctx, st); err != nil {
				log.Printf("IB paper validation: error registrando la muestra de %s: %v", strategyID, err)
			}
			notify(fmt.Sprintf("✅ <b>Investing Bulls: muestra mínima completada</b>\n\nEstrategia: <code>%s</code>\n%s\n\n"+
				"La sesión PAPER continúa en observación.", strategyID, report))
			log.Printf("IB paper validation: muestra mínima superada strategy=%s trades=%d winrate=%.2f%% net=%.2f pf=%.2f",
				strategyID, stats.Trades, stats.WinRate()*100, stats.NetPnL, stats.ProfitFactor())
		}
	}
}

// downloadFile descarga una URL a un archivo local con límite de tamaño y
// timeout. Devuelve error si la descarga supera maxUploadBytes o no llega a
// completarse.

// runInvestingBullsLearn trains and persists the deterministic Investing Bulls
// candidate. OOS validation is intentionally a second step so the training
// result remains inspectable before promotion.
func runInvestingBullsLearn(ctx context.Context, store investingbulls.LearnerStore, telegram *services.TelegramService, chatID int64, args string, appCfg *config.Config) {
	parts := strings.Fields(args)
	if len(parts) < 2 {
		telegram.SendMessage(chatID, "Uso: /learnib BTCUSDT 1h [limite]")
		return
	}
	limit := 5000
	if len(parts) >= 3 {
		if n, err := strconv.Atoi(parts[2]); err == nil && n > 0 {
			limit = n
		}
	}
	symbol, timeframe := parts[0], parts[1]
	telegram.SendMessage(chatID, fmt.Sprintf("🧠 Aprendiendo Investing Bulls: %s %s...", symbol, timeframe))
	cfg := investingbulls.DefaultLearnConfig()
	if appCfg != nil && appCfg.IBMinTrades > 0 {
		cfg.MinTrades = appCfg.IBMinTrades
	}
	if appCfg != nil && appCfg.IBMaxStopPct > 0 {
		cfg.TradePlan.MaxStopPct = appCfg.IBMaxStopPct
	}
	strategy, result, err := investingbulls.LearnAndPersist(ctx, store, symbol, timeframe, limit, cfg)
	if err != nil {
		telegram.SendMessage(chatID, "❌ Learn: "+err.Error())
		return
	}
	telegram.SendMessage(chatID, fmt.Sprintf("✅ Candidato guardado: %s\nTrades: %d | WinRate: %.1f%% | PF: %.2f | Return: %.2f%% | DD: %.2f%%\nConfluencia: %s | componentes: %s | zona: %.2f%% | stop: %.2f%%\nConfigs evaluadas: %d | Estado: candidate. Usa /validateib %s %s %s", strategy.ID, result.Model.Trades, result.Model.WinRate*100, result.Model.ProfitFactor, result.Model.TotalReturn*100, result.Model.MaxDrawdown*100, result.Model.Confluence.Mode, result.Model.ConfluenceComponents, result.Model.Confluence.MaxZoneDistancePct*100, result.Model.TradePlan.MaxStopPct*100, result.Model.ConfigsEvaluated, strategy.ID, symbol, timeframe))
}

// runInvestingBullsValidate runs walk-forward OOS and changes the strategy
// state to active only when the configured validation criteria pass.
func runInvestingBullsValidate(ctx context.Context, store investingbulls.LearnerStore, telegram *services.TelegramService, chatID int64, args string, appCfg *config.Config) {
	parts := strings.Fields(args)
	if len(parts) < 3 {
		telegram.SendMessage(chatID, "Uso: /validateib <strategyID> BTCUSDT 1h [limite]")
		return
	}
	limit := 5000
	if len(parts) >= 4 {
		if n, err := strconv.Atoi(parts[3]); err == nil && n > 0 {
			limit = n
		}
	}
	strategyID, symbol, timeframe := parts[0], parts[1], parts[2]
	telegram.SendMessage(chatID, "🔬 Ejecutando Walk-Forward / OOS...")
	wcfg := investingbulls.DefaultWalkForwardConfig()
	if appCfg != nil {
		if appCfg.IBWFFolds > 0 {
			wcfg.Folds = appCfg.IBWFFolds
		}
		if appCfg.IBWFTrainPct > 0 {
			wcfg.TrainPct = appCfg.IBWFTrainPct
		}
		if appCfg.IBWFOOSPct > 0 {
			wcfg.OOSPct = appCfg.IBWFOOSPct
		}
		if appCfg.IBWFStepPct > 0 {
			wcfg.StepPct = appCfg.IBWFStepPct
		}
	}
	bt, err := investingbulls.ValidateAndPromote(ctx, store, strategyID, symbol, timeframe, limit, wcfg)
	if err != nil {
		telegram.SendMessage(chatID, "❌ OOS: "+err.Error())
		return
	}
	state := "REJECTED"
	if bt.Passed {
		state = "ACTIVE"
	}
	telegram.SendMessage(chatID, fmt.Sprintf("🔬 OOS %s\nEstado: %s\nFolds: %d | Trades: %d | WinRate: %.1f%% | PF: %.2f | Return: %.2f%% | DD: %.2f%%", strategyID, state, bt.Folds, bt.Trades, bt.WinRate*100, bt.ProfitFactor, bt.TotalReturn*100, bt.MaxDrawdown*100))
}

// runInvestingBullsLearnMTF trains the complete 1H -> 15m -> optional 5m pipeline.
func runInvestingBullsLearnMTF(ctx context.Context, store investingbulls.LearnerStore, telegram *services.TelegramService, chatID int64, args string, appCfg *config.Config) {
	parts := strings.Fields(args)
	if len(parts) < 1 {
		telegram.SendMessage(chatID, "Uso: /learnibmtf BTCUSDT [limite] [confirm5m]")
		return
	}
	limit := 5000
	if len(parts) >= 2 {
		if n, err := strconv.Atoi(parts[1]); err == nil && n > 0 {
			limit = n
		}
	}
	require5m := func() bool {
		if appCfg != nil {
			return appCfg.IBConfirm5M
		}
		return false
	}()
	if len(parts) >= 3 {
		require5m = strings.EqualFold(parts[2], "true") || parts[2] == "1" || strings.EqualFold(parts[2], "yes")
	}
	symbol := parts[0]
	mtf := investingbulls.DefaultMultiTimeframeConfig()
	if appCfg != nil {
		if appCfg.IBMainTimeframe != "" {
			mtf.MainTimeframe = appCfg.IBMainTimeframe
		}
		if appCfg.IBEntryTimeframe != "" {
			mtf.EntryTimeframe = appCfg.IBEntryTimeframe
		}
		if appCfg.IBConfirmTimeframe != "" {
			mtf.ConfirmTimeframe = appCfg.IBConfirmTimeframe
		}
	}
	mtf.RequireConfirm = require5m
	learnCfg := investingbulls.DefaultLearnConfig()
	if appCfg != nil {
		if appCfg.IBMinTrades > 0 {
			learnCfg.MinTrades = appCfg.IBMinTrades
		}
		if appCfg.IBMaxStopPct > 0 {
			learnCfg.TradePlan.MaxStopPct = appCfg.IBMaxStopPct
		}
	}
	telegram.SendMessage(chatID, fmt.Sprintf("🧠 Aprendiendo Investing Bulls MTF: %s (%s→%s→%s=%v)...", symbol, mtf.MainTimeframe, mtf.EntryTimeframe, mtf.ConfirmTimeframe, require5m))
	st, learned, err := investingbulls.LearnMultiTimeframeAndPersist(ctx, store, symbol, limit, learnCfg, mtf)
	if err != nil {
		msg := "❌ Learn MTF: " + err.Error()
		if learned.Diagnostics.EntryCandles > 0 || learned.Diagnostics.ConfigsEvaluated > 0 {
			msg += "\n\n<pre>" + learned.Diagnostics.Summary() + "</pre>"
		}
		telegram.SendMessage(chatID, msg)
		return
	}
	// El motivo de omisión de 5m debe verse en Telegram: si el modelo se aprendió
	// sin confirmación es un hecho relevante para interpretar el backtest.
	confirmNote := ""
	if learned.Model.ConfirmSkipReason != "" {
		confirmNote = "\n⚠️ " + learned.Model.ConfirmSkipReason
	}
	telegram.SendMessage(chatID, fmt.Sprintf("✅ Candidato MTF: %s\nTrades: %d | PF: %.2f | Return: %.2f%% | DD: %.2f%%\nConfluencia: %s | componentes: %s | zona: %.2f%% | stop: %.2f%%\nSetups: %v%s\n\n<pre>%s</pre>\nUsa /validateibmtf %s %s", st.ID, len(learned.Trades), learned.Model.Base.ProfitFactor, learned.Model.Base.TotalReturn*100, learned.Model.Base.MaxDrawdown*100, learned.Model.Base.Confluence.Mode, learned.Model.Base.ConfluenceComponents, learned.Model.Base.Confluence.MaxZoneDistancePct*100, learned.Model.Base.TradePlan.MaxStopPct*100, learned.Model.AllowedSetups, confirmNote, learned.Diagnostics.Summary(), st.ID, symbol))
}

// runInvestingBullsDiag explica las decisiones del pipeline para las últimas
// barras usando la MISMA ruta que PAPER/LIVE. Es de solo lectura: no crea,
// modifica ni cierra órdenes.
func runInvestingBullsDiag(ctx context.Context, store investingbulls.LearnerStore, telegram *services.TelegramService, chatID int64, args string) {
	parts := strings.Fields(args)
	if len(parts) < 2 {
		telegram.SendMessage(chatID, "Uso: /ibdiag <strategyID> <symbol> [barras]")
		return
	}
	strategyID, symbol := parts[0], parts[1]
	bars := 20
	if len(parts) >= 3 {
		if n, err := strconv.Atoi(parts[2]); err == nil && n > 0 {
			bars = n
		}
	}
	st, err := store.GetStrategy(ctx, strategyID)
	if err != nil {
		telegram.SendMessage(chatID, "❌ Estrategia no encontrada: "+err.Error())
		return
	}
	model, err := investingbulls.LoadMultiTimeframeModel(st.Spec)
	if err != nil {
		telegram.SendMessage(chatID, "❌ Spec inválido: "+err.Error())
		return
	}
	tf := model.Timeframes.EntryTimeframe
	if tf == "" {
		telegram.SendMessage(chatID, "❌ La estrategia no define timeframe de entrada")
		return
	}
	entry, err := store.RecentCandles(ctx, symbol, tf, 5000)
	if err != nil {
		telegram.SendMessage(chatID, "❌ Cargando velas: "+err.Error())
		return
	}
	if len(entry) == 0 {
		telegram.SendMessage(chatID, "❌ Sin velas para "+symbol+" "+tf)
		return
	}
	start := len(entry) - bars
	if start < 0 {
		start = 0
	}
	accepted := 0
	reasons := map[string]int{}
	var order []string
	lastRejected := ""
	for i := start; i < len(entry); i++ {
		k := entry[i]
		k.Closed = true
		_, ok, trace, err := investingbulls.EvaluateLiveWithTrace(ctx, store, st, k)
		if err != nil {
			telegram.SendMessage(chatID, "❌ Diagnóstico: "+err.Error())
			return
		}
		if ok {
			accepted++
			continue
		}
		r := trace.FinalReason
		if r == "" {
			r = "sin_motivo"
		}
		if _, seen := reasons[r]; !seen {
			order = append(order, r)
		}
		reasons[r]++
		lastRejected = trace.Summary()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🔎 <b>IB diag</b> %s\nEstrategia: %s · TF: %s\nBarras: %d · señales: %d\n", symbol, strategyID, tf, len(entry)-start, accepted)
	for _, r := range order {
		fmt.Fprintf(&b, "  %s: %d\n", r, reasons[r])
	}
	telegram.SendMessage(chatID, strings.TrimRight(b.String(), "\n"))
	if accepted == 0 && lastRejected != "" {
		telegram.SendMessage(chatID, "Última vela rechazada:\n<pre>"+lastRejected+"</pre>")
	}
}

func runInvestingBullsValidateMTF(ctx context.Context, store investingbulls.LearnerStore, telegram *services.TelegramService, chatID int64, args string, appCfg *config.Config, tradingSession *session.Manager) {
	parts := strings.Fields(args)
	if len(parts) < 2 {
		telegram.SendMessage(chatID, "Uso: /validateibmtf <strategyID> BTCUSDT [limite]")
		return
	}
	limit := 5000
	if len(parts) >= 3 {
		if n, err := strconv.Atoi(parts[2]); err == nil && n > 0 {
			limit = n
		}
	}
	// Preflight informativo: mostramos el histórico disponible por timeframe antes
	// de validar. ValidateMultiTimeframeCandidate vuelve a cargar y validar los
	// datos; este bloque no cambia los criterios ni los datos de la estrategia.
	dataNote := "Velas disponibles: no se pudo obtener el resumen previo."
	if st, getErr := store.GetStrategy(ctx, parts[0]); getErr == nil {
		if model, modelErr := investingbulls.LoadMultiTimeframeModel(st.Spec); modelErr == nil {
			var lines []string
			for _, tf := range []string{model.Timeframes.MainTimeframe, model.Timeframes.EntryTimeframe, model.Timeframes.ConfirmTimeframe} {
				if tf == "" || (tf == model.Timeframes.ConfirmTimeframe && !model.Timeframes.RequireConfirm) {
					continue
				}
				ks, candleErr := store.RecentCandles(ctx, parts[1], tf, limit)
				if candleErr != nil {
					lines = append(lines, fmt.Sprintf("%s: error (%v)", tf, candleErr))
					continue
				}
				if len(ks) == 0 {
					lines = append(lines, fmt.Sprintf("%s: 0 velas", tf))
					continue
				}
				lines = append(lines, fmt.Sprintf("%s: %d velas · %s → %s", tf, len(ks), ks[0].Start.UTC().Format("2006-01-02 15:04"), ks[len(ks)-1].Start.UTC().Format("2006-01-02 15:04")))
			}
			if len(lines) > 0 {
				dataNote = strings.Join(lines, "\\n")
			}
		}
	}
	telegram.SendMessage(chatID, "🔬 Validando candidato MTF con walk-forward OOS (reentrenando cada fold)...\\n\\n📚 <b>Histórico disponible (UTC)</b>\\n"+dataNote)
	wcfg := investingbulls.DefaultWalkForwardConfig()
	if appCfg != nil {
		if appCfg.IBWFFolds > 0 {
			wcfg.Folds = appCfg.IBWFFolds
		}
		if appCfg.IBWFTrainPct > 0 {
			wcfg.TrainPct = appCfg.IBWFTrainPct
		}
		if appCfg.IBWFOOSPct > 0 {
			wcfg.OOSPct = appCfg.IBWFOOSPct
		}
		if appCfg.IBWFStepPct > 0 {
			wcfg.StepPct = appCfg.IBWFStepPct
		}
	}
	bt, err := investingbulls.ValidateMultiTimeframeCandidate(ctx, store, parts[0], parts[1], limit, wcfg)
	if err != nil {
		telegram.SendMessage(chatID, "❌ OOS MTF: "+err.Error())
		return
	}

	paperTrades, paperWins := 0, 0
	if ps, ok := store.(domain.PositionStore); ok {
		if positions, err := ps.ClosedPositions(ctx); err == nil {
			var sessionStart time.Time
			if tradingSession != nil {
				sessionStart = tradingSession.StartedAt()
			}
			for _, p := range positions {
				if p.StrategyID != parts[0] {
					continue
				}
				// La validación PAPER empieza desde la sesión actual. El historial
				// anterior se conserva para aprendizaje, pero no contamina 0/100.
				if !sessionStart.IsZero() && p.EntryTS.Before(sessionStart) {
					continue
				}
				paperTrades++
				if p.NetPnL > 0 {
					paperWins++
				}
			}
		}
	}
	paperWR := 0.0
	if paperTrades > 0 {
		paperWR = float64(paperWins) / float64(paperTrades) * 100
	}
	minTrades, minWR := 100, 75.0
	if appCfg != nil {
		if appCfg.IBValidationMinTrades > 0 {
			minTrades = appCfg.IBValidationMinTrades
		}
		if appCfg.IBValidationMinWinRate > 0 {
			minWR = appCfg.IBValidationMinWinRate * 100
		}
	}
	telegram.SendMessage(chatID, fmt.Sprintf("🔬 <b>Validación MTF</b> %s\n\n"+
		"Estado: ACTIVE — PAPER en observación\n"+
		"OOS histórico: %d trades | WinRate %.1f%% | PF %.2f | Return %.2f%% | DD %.2f%%\n"+
		"Folds configurados: %d · mira los logs de Actions para el resultado y motivo de cada fold\n\n"+
		"📊 <b>Validación PAPER actual</b>\n"+
		"Operaciones: %d/%d\nWin rate: %.2f%%\n\n"+
		"⏳ La decisión definitiva se toma al cerrar %d operaciones. Si el win rate es menor de %.0f%%, la sesión se detiene y el candidato se rechaza.",
		parts[0], bt.Trades, bt.WinRate*100, bt.ProfitFactor, bt.TotalReturn*100, bt.MaxDrawdown*100, bt.Folds,
		paperTrades, minTrades, paperWR, minTrades, minWR))
}

// candleFanout reenvía velas cerradas a los motores en vivo adicionales además
// del motor compartido, manteniendo su propia selección intacta: solo OnCandle
// se propaga a todos; SetSelection se delega al motor primario.
type candleFanout struct {
	primary ingest.CandleSink
	feed    []ingest.CandleSink
}

func (f *candleFanout) OnCandle(ctx context.Context, k domain.Kline) error {
	if err := f.primary.OnCandle(ctx, k); err != nil {
		return err
	}
	for _, s := range f.feed {
		if err := s.OnCandle(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

func (f *candleFanout) SetSelection(strategyID, symbol, timeframe string) error {
	return f.primary.SetSelection(strategyID, symbol, timeframe)
}

func downloadFile(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: downloadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("descarga %s: http %d", url, resp.StatusCode)
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	written, err := io.Copy(out, io.LimitReader(resp.Body, maxUploadBytes+1))
	if err != nil {
		return err
	}
	if written > maxUploadBytes {
		return errors.New("descarga excede el tamaño máximo permitido")
	}
	return nil
}
