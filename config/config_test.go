package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vedant1703/Sentinel/config"
)

func TestDefaultsAreValid(t *testing.T) {
	if err := config.Defaults().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRuleValidate(t *testing.T) {
	ok := config.Rule{Limit: 10, Window: time.Second, Algorithm: config.FixedWindow}
	cases := map[string]config.Rule{
		"zero limit":     {Limit: 0, Window: time.Second, Algorithm: config.FixedWindow},
		"negative limit": {Limit: -1, Window: time.Second, Algorithm: config.FixedWindow},
		"zero window":    {Limit: 1, Window: 0, Algorithm: config.FixedWindow},
		"tiny window":    {Limit: 1, Window: time.Millisecond, Algorithm: config.FixedWindow},
		"huge window":    {Limit: 1, Window: 48 * time.Hour, Algorithm: config.FixedWindow},
		"bad algorithm":  {Limit: 1, Window: time.Second, Algorithm: "leaky"},
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}
	for name, r := range cases {
		if r.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadFileAndEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sentinel.yaml")
	yaml := `
failure_mode: closed
redis_timeout: 20ms
default:
  limit: 7
  window: 30s
routes:
  /api:
    limit: 3
    window: 1m
    algorithm: token_bucket
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDIS_ADDR", "redis:6379")
	t.Setenv("ALLOWED_ORIGINS", "https://a.example, https://b.example")
	t.Setenv("ADMIN_TOKEN", "s3cret")

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FailureMode != config.FailClosed || cfg.RedisTimeout != 20*time.Millisecond {
		t.Errorf("file settings not applied: %+v", cfg)
	}
	if cfg.Default.Limit != 7 || cfg.Default.Window != 30*time.Second || cfg.Default.Algorithm != config.SlidingWindow {
		t.Errorf("default rule = %+v", cfg.Default)
	}
	if len(cfg.Routes) != 1 || cfg.Routes["/api"].Algorithm != config.TokenBucket {
		t.Errorf("routes = %+v (file should replace the built-in routes)", cfg.Routes)
	}
	if cfg.RedisAddr != "redis:6379" || cfg.AdminToken != "s3cret" || len(cfg.AllowedOrigins) != 2 {
		t.Errorf("env not applied: %+v", cfg)
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(path, []byte("routes:\n  nope:\n    limit: 0\n    window: 1s\n"), 0o600)
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "must start with /") || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("err = %v, want both problems reported", err)
	}
	t.Setenv("FAILURE_MODE", "maybe")
	if _, err := config.Load(""); err == nil {
		t.Fatal("bad FAILURE_MODE accepted")
	}
}
