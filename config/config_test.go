package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearEnv(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("limpiando %s: %v", key, err)
		}
	}
}

func isolatedLoadEnv(t *testing.T) {
	t.Helper()
	clearEnv(t,
		"MODE",
		"TRADING_MODE",
		"WEBHOOK_SECRET",
		"TELEGRAM_ADMIN_CHAT_ID",
		"LIVE_TRADING_CONFIRM",
		"WEEX_API_KEY",
		"WEEX_API_SECRET",
		"PRIMARY_STRATEGY",
		"CANDLESTICK_PRIMARY",
		"CANDLESTICK_DETECTION_TIMEFRAME",
		"CANDLESTICK_SHADOW",
	)
}

func TestModeValidation(t *testing.T) {
	isolatedLoadEnv(t)

	if cfg, err := Load(); err != nil || cfg.Mode != "paper" {
		t.Fatalf("sin MODE: err=%v mode=%q, esperado paper", err, func() string {
			if cfg != nil {
				return cfg.Mode
			}
			return ""
		}())
	}

	// TRADING_MODE gana sobre MODE legacy.
	t.Setenv("MODE", "paper")
	t.Setenv("TRADING_MODE", "live")
	t.Setenv("LIVE_TRADING_CONFIRM", "true")
	t.Setenv("WEEX_API_KEY", "k")
	t.Setenv("WEEX_API_SECRET", "s")
	if cfg, err := Load(); err != nil || cfg.Mode != "live" {
		t.Fatalf("TRADING_MODE=live con confirmación y claves: err=%v mode=%q", err, func() string {
			if cfg != nil {
				return cfg.Mode
			}
			return ""
		}())
	}

	// LIVE sin confirmación debe fallar.
	t.Setenv("LIVE_TRADING_CONFIRM", "false")
	if _, err := Load(); err == nil {
		t.Fatal("TRADING_MODE=LIVE sin LIVE_TRADING_CONFIRM=true debería fallar")
	}
	// LIVE sin claves WEEX debe fallar.
	t.Setenv("LIVE_TRADING_CONFIRM", "true")
	t.Setenv("WEEX_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("TRADING_MODE=LIVE sin WEEX_API_KEY debería fallar")
	}

	clearEnv(t, "TRADING_MODE", "LIVE_TRADING_CONFIRM", "WEEX_API_KEY", "WEEX_API_SECRET")
	t.Setenv("MODE", "mars")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MODE inválido") {
		t.Fatalf("MODE=mars debería fallar por modo inválido: err=%v", err)
	}
}

func TestLoadWithoutWebhookSecret(t *testing.T) {
	isolatedLoadEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load sin WEBHOOK_SECRET: %v", err)
	}
	if cfg.WebhookSecret != "" {
		t.Fatalf("WebhookSecret = %q, esperado vacío", cfg.WebhookSecret)
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# comentario\n" +
		"FOO_BAR=valor simple\n" +
		"QUOTED=\"valor con espacios\"\n" +
		"export EXPORTED='otro valor'\n" +
		"SIN_IGUAL\n" +
		"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("escribiendo .env: %v", err)
	}

	clearEnv(t, "FOO_BAR", "QUOTED", "EXPORTED")
	t.Setenv("QUOTED", "prioridad")

	loadDotEnv(path)

	if got := os.Getenv("FOO_BAR"); got != "valor simple" {
		t.Errorf("FOO_BAR = %q, want valor simple", got)
	}
	if got := os.Getenv("EXPORTED"); got != "otro valor" {
		t.Errorf("EXPORTED = %q, want otro valor", got)
	}
	if got := os.Getenv("QUOTED"); got != "prioridad" {
		t.Errorf("QUOTED = %q, want prioridad (env real gana)", got)
	}
}

func TestLoadDotEnvMissingFile(t *testing.T) {
	loadDotEnv(filepath.Join(t.TempDir(), "no-existe.env"))
}

func TestPrimaryStrategyConfig(t *testing.T) {
	isolatedLoadEnv(t)

	cfg, err := Load()
	if err != nil || cfg.CandlestickPrimary || cfg.CandleDetectionTimeframe != "5m" || cfg.CandlestickShadow {
		t.Fatalf("defaults: err=%v cfg=%+v", err, cfg)
	}

	t.Setenv("PRIMARY_STRATEGY", "candlestick-patterns")
	cfg, err = Load()
	if err != nil || !cfg.CandlestickPrimary {
		t.Fatalf("PRIMARY_STRATEGY: err=%v primary=%t", err, cfg != nil && cfg.CandlestickPrimary)
	}

	t.Setenv("PRIMARY_STRATEGY", "")
	t.Setenv("CANDLESTICK_PRIMARY", "true")
	t.Setenv("CANDLESTICK_SHADOW", "true")
	cfg, err = Load()
	if err != nil || !cfg.CandlestickPrimary || !cfg.CandlestickShadow {
		t.Fatalf("CANDLESTICK_PRIMARY/SHADOW: err=%v cfg=%+v", err, cfg)
	}

	t.Setenv("CANDLESTICK_DETECTION_TIMEFRAME", "15m")
	if _, err := Load(); err == nil {
		t.Fatal("CANDLESTICK_DETECTION_TIMEFRAME=15m con Primary debe fallar")
	}

	t.Setenv("CANDLESTICK_DETECTION_TIMEFRAME", "5m")
	t.Setenv("TRADING_MODE", "live")
	t.Setenv("LIVE_TRADING_CONFIRM", "true")
	t.Setenv("WEEX_API_KEY", "k")
	t.Setenv("WEEX_API_SECRET", "s")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TRADING_MODE=paper") {
		t.Fatalf("Candlestick Primary con TRADING_MODE=live debe fallar por bloqueo PAPER: err=%v", err)
	}
}
