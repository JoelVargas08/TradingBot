package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModeValidation(t *testing.T) {
	os.Unsetenv("WEBHOOK_SECRET")
	t.Cleanup(func() {
		os.Unsetenv("WEBHOOK_SECRET")
		os.Unsetenv("MODE")
		os.Unsetenv("TRADING_MODE")
		os.Unsetenv("LIVE_TRADING_CONFIRM")
		os.Unsetenv("WEEX_API_KEY")
		os.Unsetenv("WEEX_API_SECRET")
	})

	os.Unsetenv("MODE")
	os.Unsetenv("TRADING_MODE")
	if cfg, err := Load(); err != nil || cfg.Mode != "paper" {
		t.Fatalf("sin MODE: err=%v mode=%q, esperado paper", err, func() string {
			if cfg != nil {
				return cfg.Mode
			}
			return ""
		}())
	}

	// TRADING_MODE gana sobre MODE legacy.
	os.Setenv("MODE", "paper")
	os.Setenv("TRADING_MODE", "live")
	os.Setenv("LIVE_TRADING_CONFIRM", "true")
	os.Setenv("WEEX_API_KEY", "k")
	os.Setenv("WEEX_API_SECRET", "s")
	if cfg, err := Load(); err != nil || cfg.Mode != "live" {
		t.Fatalf("TRADING_MODE=live con confirmación y claves: err=%v mode=%q", err, func() string {
			if cfg != nil {
				return cfg.Mode
			}
			return ""
		}())
	}

	// LIVE sin confirmación debe fallar.
	os.Setenv("LIVE_TRADING_CONFIRM", "false")
	if _, err := Load(); err == nil {
		t.Fatal("TRADING_MODE=LIVE sin LIVE_TRADING_CONFIRM=true debería fallar")
	}
	// LIVE sin claves WEEX debe fallar.
	os.Setenv("LIVE_TRADING_CONFIRM", "true")
	os.Unsetenv("WEEX_API_KEY")
	if _, err := Load(); err == nil {
		t.Fatal("TRADING_MODE=LIVE sin WEEX_API_KEY debería fallar")
	}

	os.Setenv("MODE", "mars")
	if _, err := Load(); err == nil {
		t.Fatal("MODE=mars debería fallar")
	}
}

func TestLoadWithoutWebhookSecret(t *testing.T) {
	os.Unsetenv("WEBHOOK_SECRET")
	os.Unsetenv("MODE")
	t.Cleanup(func() {
		os.Unsetenv("WEBHOOK_SECRET")
		os.Unsetenv("MODE")
	})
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

	os.Unsetenv("FOO_BAR")
	os.Unsetenv("QUOTED")
	os.Unsetenv("EXPORTED")
	os.Setenv("QUOTED", "prioridad")
	t.Cleanup(func() {
		os.Unsetenv("FOO_BAR")
		os.Unsetenv("QUOTED")
		os.Unsetenv("EXPORTED")
	})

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
	t.Cleanup(func() {
		for _, key := range []string{"PRIMARY_STRATEGY", "CANDLESTICK_PRIMARY", "CANDLESTICK_DETECTION_TIMEFRAME", "CANDLESTICK_SHADOW", "TRADING_MODE", "MODE", "LIVE_TRADING_CONFIRM", "WEEX_API_KEY", "WEEX_API_SECRET"} {
			os.Unsetenv(key)
		}
	})
	for _, key := range []string{"PRIMARY_STRATEGY", "CANDLESTICK_PRIMARY", "CANDLESTICK_DETECTION_TIMEFRAME", "CANDLESTICK_SHADOW", "TRADING_MODE", "MODE"} {
		os.Unsetenv(key)
	}

	cfg, err := Load()
	if err != nil || cfg.CandlestickPrimary || cfg.CandleDetectionTimeframe != "5m" || cfg.CandlestickShadow {
		t.Fatalf("defaults: err=%v cfg=%+v", err, cfg)
	}

	os.Setenv("PRIMARY_STRATEGY", "candlestick-patterns")
	cfg, err = Load()
	if err != nil || !cfg.CandlestickPrimary {
		t.Fatalf("PRIMARY_STRATEGY: err=%v primary=%t", err, cfg != nil && cfg.CandlestickPrimary)
	}

	os.Setenv("PRIMARY_STRATEGY", "")
	os.Setenv("CANDLESTICK_PRIMARY", "true")
	os.Setenv("CANDLESTICK_SHADOW", "true")
	cfg, err = Load()
	if err != nil || !cfg.CandlestickPrimary || !cfg.CandlestickShadow {
		t.Fatalf("CANDLESTICK_PRIMARY/SHADOW: err=%v cfg=%+v", err, cfg)
	}

	os.Setenv("CANDLESTICK_DETECTION_TIMEFRAME", "15m")
	if _, err := Load(); err == nil {
		t.Fatal("CANDLESTICK_DETECTION_TIMEFRAME=15m con Primary debe fallar")
	}

	os.Setenv("CANDLESTICK_DETECTION_TIMEFRAME", "5m")
	os.Setenv("TRADING_MODE", "live")
	os.Setenv("LIVE_TRADING_CONFIRM", "true")
	os.Setenv("WEEX_API_KEY", "k")
	os.Setenv("WEEX_API_SECRET", "s")
	if _, err := Load(); err == nil {
		t.Fatal("Candlestick Primary con TRADING_MODE=live debe fallar")
	}
}
