package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	TelegramBotToken string
	// TelegramAdminChatID es el chat al que el runner avisa de su arranque y
	// de los errores de control. 0 = sin notificaciones de administración.
	TelegramAdminChatID int64
	WebhookSecret       string
	Port                string
	StorageFile         string
	DBFile              string
	Mode                string // paper | live
	Symbols             []string
	Timeframes          []string
	IngestEnabled       bool
	WatchTrades         bool
	WhaleUSD            float64
	BinanceWSURL        string
	BinanceRestURL      string
	SentimentEnabled    bool
	SentimentInterval   time.Duration
	CoinGeckoKey        string
	RiskEnabled         bool
	RiskPct             float64
	MinRR               float64
	MaxOpenPositions    int
	KillSwitchPct       float64
	StartingBalance     float64
	DefaultStopPct      float64
	DominanceEnabled    bool
	DominanceBTCFloor   float64

	// Aprendizaje desde PDF (Fase 4)
	LLMEnabled      bool
	LLMProvider     string
	LLMAPIKey       string
	LLMModel        string
	LLMBaseURL      string
	UploadDir       string
	BacktestBars    int
	MinTrades       int
	MinWinRate      float64
	MinProfitFactor float64
	MinSharpe       float64
	MaxDrawdown     float64

	// Motor de señales con IA (Fase 5)
	MLEnabled    bool
	MLURL        string
	MLStrategyID string
	MLWindow     int
	MLConfidence float64
	MLCooldown   time.Duration
	MLTimeout    time.Duration

	// Control de sesión de trading (Fase B)
	TradingSessionEnabled     bool
	TradingSessionStartActive bool

	// Horario automático (Fase E)
	TradingSessionScheduleEnabled bool
	TradingSessionStart           string
	TradingSessionEnd             string
	TradingSessionTimezone        string
	// ExitAfterWindow hace que un runner efímero termine al cerrar la ventana.
	// Las posiciones abiertas no se cierran automáticamente.
	TradingSessionExitAfterWindow bool

	// Fuente de mercado WEEX (Fase 2): provee velas REST+WS a LiveEngine.
	// Vacío = comportamiento legado (TradingView + adaptador Binance opcional).
	MarketDataProvider string
	WeexRestURL        string
	WeexWSURL          string
	WeexPriceType      string
	TradingSymbol      string
	TradingTimeframe   string
	// LiveStrategy es la estrategia del motor compartido (TradingView/WEEX):
	// "none", "chandelier" o un ID. Vacío = "none" si se pidió Investing Bulls
	// y "chandelier" en caso contrario (despliegues anteriores a IB).
	LiveStrategy string

	// Modo LIVE con broker real WEEX (Fases 6-7).
	WeexAPIKey         string
	WeexAPISecret      string
	WeexTestnet        bool
	WeexSymbol         string
	LiveTradingConfirm bool
	WeexBackfillBars   int

	// Investing Bulls multi-timeframe (configuración centralizada).
	IBMainTimeframe        string
	IBEntryTimeframe       string
	IBConfirmTimeframe     string
	IBConfirm5M            bool
	IBMinTrades            int
	IBValidationMinTrades  int
	IBValidationMinWinRate float64
	IBMaxStopPct           float64

	PrimaryStrategy          string
	CandlestickPrimary       bool
	CandleDetectionTimeframe string
	CandlestickShadow        bool

	// Candlestick Patterns: riesgo porcentual aislado del resto de estrategias.
	CandleRiskMode      string
	CandleStopLossPct   float64
	CandleTakeProfitPct float64
	CandleLookbackBars  int

	IBWFFolds      int
	IBWFTrainPct   float64
	IBWFOOSPct     float64
	IBWFStepPct    float64
	IBRetrainHours int

	// Persistencia V2 de evaluaciones, Outbox y recibos IB.
	IBPersistenceEnabled   bool
	IBOutboxLease          time.Duration
	IBOutboxVisibility     time.Duration
	IBOutboxMaxAttempts    int
	IBPaperLease           time.Duration
	IBRunningTTL           time.Duration
	IBOutboxRetention      time.Duration
	IBEvaluationRetention  time.Duration
	IBOutboxWorkerInterval time.Duration
	// IBMaxBarLag es la antigüedad máxima (desde el cierre) con la que una vela
	// se evalúa en vivo; una vela más vieja se registra como dato atrasado.
	IBMaxBarLag time.Duration
	// OpsEventsRetention es la retención de ops_events (eventos WEEX y errores
	// del motor) y OpsEventsMaxRows su tope de filas.
	OpsEventsRetention time.Duration
	OpsEventsMaxRows   int
}

func Load() (*Config, error) {
	loadDotEnv(".env")
	cfg := &Config{
		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		WebhookSecret:    os.Getenv("WEBHOOK_SECRET"),
		Port:             getEnv("PORT", "8080"),
		StorageFile:      getEnv("STORAGE_FILE", "data/users.json"),
		DBFile:           getEnv("DB_FILE", "data/bot.db"),
		Mode:             getEnv("TRADING_MODE", getEnv("MODE", "paper")),
		Symbols:          splitCSV(getEnv("SYMBOLS", "BTCUSDT,ETHUSDT")),
		Timeframes:       splitCSV(getEnv("TIMEFRAMES", "1m,1h")),
		// TradingView es ahora la fuente de mercado principal. Binance queda
		// disponible como adaptador legado, pero no se inicia por defecto para
		// evitar mezclar dos fuentes de datos.
		IngestEnabled:     getEnvBool("INGEST_ENABLED", false),
		WatchTrades:       getEnvBool("WATCH_TRADES", true),
		WhaleUSD:          getEnvFloat("WHALE_USD", 100000),
		BinanceWSURL:      getEnv("BINANCE_WS_URL", "wss://stream.binance.com:9443"),
		BinanceRestURL:    getEnv("BINANCE_REST_URL", "https://api.binance.com"),
		SentimentEnabled:  getEnvBool("SENTIMENT_ENABLED", false),
		SentimentInterval: time.Duration(getEnvInt("SENTIMENT_INTERVAL_HOURS", 6)) * time.Hour,
		CoinGeckoKey:      os.Getenv("COINGECKO_API_KEY"),
		RiskEnabled:       getEnvBool("RISK_ENABLED", true),
		RiskPct:           getEnvFloat("RISK_PCT", 0.01),
		MinRR:             getEnvFloat("RISK_MIN_RR", 2.0),
		MaxOpenPositions:  getEnvInt("RISK_MAX_OPEN_POSITIONS", 3),
		KillSwitchPct:     getEnvFloat("RISK_KILL_SWITCH_PCT", 0.15),
		StartingBalance:   getEnvFloat("RISK_STARTING_BALANCE", 10000),
		DefaultStopPct:    getEnvFloat("RISK_DEFAULT_STOP_PCT", 0.03),
		DominanceEnabled:  getEnvBool("DOMINANCE_ENABLED", false),
		DominanceBTCFloor: getEnvFloat("DOMINANCE_BTC_FLOOR", 40),

		// Aprendizaje desde PDF (Fase 4)
		LLMEnabled:      getEnvBool("LLM_ENABLED", false),
		LLMProvider:     getEnv("LLM_PROVIDER", "openai"),
		LLMAPIKey:       os.Getenv("LLM_API_KEY"),
		LLMModel:        getEnv("LLM_MODEL", "gpt-4o-mini"),
		LLMBaseURL:      os.Getenv("LLM_BASE_URL"),
		UploadDir:       getEnv("UPLOAD_DIR", "data/uploads"),
		BacktestBars:    getEnvInt("STRATEGY_BACKTEST_BARS", 3000),
		MinTrades:       getEnvInt("STRATEGY_MIN_TRADES", 8),
		MinWinRate:      getEnvFloat("STRATEGY_MIN_WIN_RATE", 0.45),
		MinProfitFactor: getEnvFloat("STRATEGY_MIN_PROFIT_FACTOR", 1.2),
		MinSharpe:       getEnvFloat("STRATEGY_MIN_SHARPE", 0.5),
		MaxDrawdown:     getEnvFloat("STRATEGY_MAX_DRAWDOWN", 0.30),

		// Motor de señales con IA (Fase 5)
		MLEnabled:    getEnvBool("ML_ENABLED", false),
		MLURL:        getEnv("ML_URL", "http://127.0.0.1:8099"),
		MLStrategyID: getEnv("ML_STRATEGY_ID", "ml-xgboost"),
		MLWindow:     getEnvInt("ML_WINDOW", 64),
		MLConfidence: getEnvFloat("ML_CONFIDENCE", 0.6),
		MLCooldown:   time.Duration(getEnvInt("ML_COOLDOWN_HOURS", 4)) * time.Hour,
		MLTimeout:    time.Duration(getEnvInt("ML_TIMEOUT_SECONDS", 5)) * time.Second,

		// Control de sesión de trading (Fase B)
		TradingSessionEnabled:     getEnvBool("TRADING_SESSION_ENABLED", true),
		TradingSessionStartActive: getEnvBool("TRADING_SESSION_START_ACTIVE", false),

		// Horario automático (Fase E)
		TradingSessionScheduleEnabled: getEnvBool("TRADING_SESSION_SCHEDULE_ENABLED", false),
		TradingSessionStart:           getEnv("TRADING_SESSION_START", "09:00"),
		TradingSessionEnd:             getEnv("TRADING_SESSION_END", "17:00"),
		TradingSessionTimezone:        getEnv("TRADING_SESSION_TIMEZONE", "America/Havana"),
		TradingSessionExitAfterWindow: getEnvBool("TRADING_SESSION_EXIT_AFTER_WINDOW", false),

		// Fuente de mercado WEEX (Fase 2)
		MarketDataProvider: getEnv("MARKET_DATA_PROVIDER", ""),
		WeexRestURL:        getEnv("WEEX_CONTRACT_REST_URL", "https://api-contract.weex.com"),
		WeexWSURL:          getEnv("WEEX_CONTRACT_WS_URL", "wss://ws-contract.weex.com/v3/ws/public"),
		WeexPriceType:      getEnv("WEEX_PRICE_TYPE", "LAST_PRICE"),
		TradingSymbol:      getEnv("TRADING_SYMBOL", "BTCUSDT"),
		TradingTimeframe:   getEnv("TRADING_TIMEFRAME", "1h"),
		LiveStrategy:       strings.TrimSpace(os.Getenv("LIVE_STRATEGY")),
		WeexAPIKey:         os.Getenv("WEEX_API_KEY"),
		WeexAPISecret:      os.Getenv("WEEX_API_SECRET"),
		WeexTestnet:        getEnvBool("WEEX_TESTNET", false),
		WeexSymbol:         getEnv("WEEX_SYMBOL", "BTCUSDT"),
		LiveTradingConfirm: getEnvBool("LIVE_TRADING_CONFIRM", false),
		WeexBackfillBars:   getEnvInt("WEEX_BACKFILL_BARS", 1000),

		// Investing Bulls multi-timeframe (Fase 7)
		IBMainTimeframe:        getEnv("INVESTING_BULLS_MAIN_TIMEFRAME", "1h"),
		IBEntryTimeframe:       getEnv("INVESTING_BULLS_ENTRY_TIMEFRAME", "15m"),
		IBConfirmTimeframe:     getEnv("INVESTING_BULLS_CONFIRM_TIMEFRAME", "5m"),
		IBConfirm5M:            getEnvBool("INVESTING_BULLS_CONFIRM_5M", true),
		IBMinTrades:            getEnvInt("INVESTING_BULLS_MIN_TRADES", 8),
		IBValidationMinTrades:  getEnvInt("INVESTING_BULLS_VALIDATION_MIN_TRADES", 100),
		IBValidationMinWinRate: getEnvFloat("INVESTING_BULLS_VALIDATION_MIN_WIN_RATE", 0.75),
		IBMaxStopPct:           getEnvFloat("INVESTING_BULLS_MAX_STOP", 0.02),

		PrimaryStrategy:          strings.TrimSpace(getEnv("PRIMARY_STRATEGY", "")),
		CandlestickPrimary:       getEnvBool("CANDLESTICK_PRIMARY", false),
		CandleDetectionTimeframe: strings.ToLower(strings.TrimSpace(getEnv("CANDLESTICK_DETECTION_TIMEFRAME", "5m"))),
		CandlestickShadow:        getEnvBool("CANDLESTICK_SHADOW", false),

		CandleRiskMode:      getEnv("CANDLESTICK_RISK_MODE", "percent"),
		CandleStopLossPct:   getEnvFloat("CANDLESTICK_STOP_LOSS_PCT", 0.0015),
		CandleTakeProfitPct: getEnvFloat("CANDLESTICK_TAKE_PROFIT_PCT", 0.003),
		CandleLookbackBars:  getEnvInt("CANDLESTICK_LOOKBACK_BARS", 3),

		IBWFFolds:      getEnvInt("INVESTING_BULLS_WF_FOLDS", 4),
		IBWFTrainPct:   getEnvFloat("INVESTING_BULLS_WF_TRAIN_PCT", 0.60),
		IBWFOOSPct:     getEnvFloat("INVESTING_BULLS_WF_OOS_PCT", 0.10),
		IBWFStepPct:    getEnvFloat("INVESTING_BULLS_WF_STEP_PCT", 0.10),
		IBRetrainHours: getEnvInt("INVESTING_BULLS_RETRAIN_HOURS", 24),

		// Persistencia V2 de Investing Bulls. Activa por defecto: la rama de
		// integración necesita recuperación de señales, no solo un bus en memoria.
		IBPersistenceEnabled:   getEnvBool("IB_PERSISTENCE_ENABLED", true),
		IBOutboxLease:          time.Duration(getEnvInt("IB_OUTBOX_LEASE_SECONDS", 30)) * time.Second,
		IBOutboxVisibility:     time.Duration(getEnvInt("IB_OUTBOX_VISIBILITY_SECONDS", 60)) * time.Second,
		IBOutboxMaxAttempts:    getEnvInt("IB_OUTBOX_MAX_ATTEMPTS", 10),
		IBPaperLease:           time.Duration(getEnvInt("IB_PAPER_LEASE_SECONDS", 120)) * time.Second,
		IBRunningTTL:           time.Duration(getEnvInt("IB_RUNNING_TTL_MINUTES", 30)) * time.Minute,
		IBOutboxRetention:      time.Duration(getEnvInt("IB_OUTBOX_RETENTION_DAYS", 7)) * 24 * time.Hour,
		IBEvaluationRetention:  time.Duration(getEnvInt("IB_EVALUATION_RETENTION_DAYS", 90)) * 24 * time.Hour,
		IBOutboxWorkerInterval: time.Duration(getEnvInt("IB_OUTBOX_WORKER_SECONDS", 1)) * time.Second,
		IBMaxBarLag:            time.Duration(getEnvInt("IB_MAX_BAR_LAG_MINUTES", 15)) * time.Minute,
		OpsEventsRetention:     time.Duration(getEnvInt("OPS_EVENTS_RETENTION_DAYS", 30)) * 24 * time.Hour,
		OpsEventsMaxRows:       getEnvInt("OPS_EVENTS_MAX_ROWS", 50000),
	}
	if cfg.Mode == "" {
		cfg.Mode = "paper"
	}
	if cfg.Mode != "paper" && cfg.Mode != "live" {
		return nil, fmt.Errorf("TRADING_MODE/MODE inválido: use paper o live (dado %q)", cfg.Mode)
	}
	if cfg.CandleDetectionTimeframe == "" {
		cfg.CandleDetectionTimeframe = "5m"
	}
	if cfg.PrimaryStrategy != "" && !strings.EqualFold(cfg.PrimaryStrategy, "candlestick-patterns") {
		return nil, fmt.Errorf("PRIMARY_STRATEGY inválido: solo se admite candlestick-patterns (dado %q)", cfg.PrimaryStrategy)
	}
	if strings.EqualFold(cfg.PrimaryStrategy, "candlestick-patterns") {
		cfg.CandlestickPrimary = true
	}
	if cfg.CandlestickPrimary && cfg.CandleDetectionTimeframe != "5m" {
		return nil, fmt.Errorf("CANDLESTICK_DETECTION_TIMEFRAME=%q no válido con Candlestick Primary: use 5m", cfg.CandleDetectionTimeframe)
	}
	if cfg.CandlestickPrimary && cfg.Mode != "paper" {
		return nil, errors.New("Candlestick Primary solo puede ejecutarse en TRADING_MODE=paper")
	}
	adminChatID, err := getEnvInt64("TELEGRAM_ADMIN_CHAT_ID", 0)
	if err != nil {
		return nil, fmt.Errorf("TELEGRAM_ADMIN_CHAT_ID inválido: %w", err)
	}
	cfg.TelegramAdminChatID = adminChatID
	if cfg.Mode == "live" {
		if !cfg.LiveTradingConfirm {
			return nil, errors.New("TRADING_MODE=LIVE exige LIVE_TRADING_CONFIRM=true")
		}
		if cfg.WeexAPIKey == "" || cfg.WeexAPISecret == "" {
			return nil, errors.New("TRADING_MODE=LIVE exige WEEX_API_KEY y WEEX_API_SECRET")
		}
	}
	return cfg, nil
}

// loadDotEnv lee un archivo .env y define las variables que no estén ya
// presentes en el entorno. Las variables del entorno real tienen prioridad.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		os.Setenv(key, value)
	}
}

func getEnv(key, fallback string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return fallback
}

func splitCSV(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func getEnvBool(key string, fallback bool) bool {
	value, exists := os.LookupEnv(key)
	if !exists || value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func getEnvFloat(key string, fallback float64) float64 {
	value, exists := os.LookupEnv(key)
	if !exists || value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func getEnvInt(key string, fallback int) int {
	value, exists := os.LookupEnv(key)
	if !exists || value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

// getEnvInt64 lee un entero de 64 bits. A diferencia de getEnvInt, un valor
// mal formado es un error: un chat id corrupto desactivaría en silencio las
// notificaciones de administración.
func getEnvInt64(key string, fallback int64) (int64, error) {
	value, exists := os.LookupEnv(key)
	if !exists || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s=%q no es un entero válido", key, value)
	}
	return parsed, nil
}
