// Package config defines Sentinel's rate-limit rules and server settings and
// loads them from a YAML file plus environment-variable overrides.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Algorithm selects how a rule's limit is enforced.
type Algorithm string

// Supported algorithms. See the README for their tradeoffs.
const (
	FixedWindow   Algorithm = "fixed_window"
	SlidingWindow Algorithm = "sliding_window"
	TokenBucket   Algorithm = "token_bucket"
)

// DefaultRoute is the name of the rule applied when no route prefix matches.
const DefaultRoute = "default"

// Limits on rule values, so a bad admin request can never disable limiting.
const (
	MinWindow = 100 * time.Millisecond
	MaxWindow = 24 * time.Hour
	MaxLimit  = 10_000_000
)

// Rule is a per-route rate limit: at most Limit requests per Window.
type Rule struct {
	Limit     int           `yaml:"limit" json:"limit"`
	Window    time.Duration `yaml:"window" json:"-"`
	Algorithm Algorithm     `yaml:"algorithm" json:"algorithm"`
}

// Validate reports whether the rule can be safely enforced.
func (r Rule) Validate() error {
	if r.Limit < 1 || r.Limit > MaxLimit {
		return fmt.Errorf("limit must be between 1 and %d, got %d", MaxLimit, r.Limit)
	}
	if r.Window < MinWindow || r.Window > MaxWindow {
		return fmt.Errorf("window must be between %v and %v, got %v", MinWindow, MaxWindow, r.Window)
	}
	switch r.Algorithm {
	case FixedWindow, SlidingWindow, TokenBucket:
		return nil
	default:
		return fmt.Errorf("unknown algorithm %q (want fixed_window, sliding_window or token_bucket)", r.Algorithm)
	}
}

// WithDefaults fills in an empty algorithm.
func (r Rule) WithDefaults() Rule {
	if r.Algorithm == "" {
		r.Algorithm = SlidingWindow
	}
	return r
}

// FailureMode decides what happens to requests when Redis is unreachable.
type FailureMode string

// Supported failure modes.
const (
	FailOpen   FailureMode = "open"   // let every request through
	FailClosed FailureMode = "closed" // reject with 503
	FailLocal  FailureMode = "local"  // enforce the same rules per node, in memory
)

// Burst configures the per-node, in-memory first layer.
type Burst struct {
	Enabled  bool    `yaml:"enabled"`
	Capacity int     `yaml:"capacity"` // max requests in an instant
	Rate     float64 `yaml:"rate"`     // sustained requests per second per key
}

// Config is the full server configuration.
type Config struct {
	ListenAddr     string          `yaml:"listen_addr"`
	RedisAddr      string          `yaml:"redis_addr"`
	RedisTimeout   time.Duration   `yaml:"redis_timeout"`
	RedisPoolSize  int             `yaml:"redis_pool_size"`
	FailureMode    FailureMode     `yaml:"failure_mode"`
	AdminToken     string          `yaml:"-"` // only from the environment, never a file
	AllowedOrigins []string        `yaml:"allowed_origins"`
	TrustedProxies []string        `yaml:"trusted_proxies"`
	IdentityHeader string          `yaml:"identity_header"`
	UpstreamURL    string          `yaml:"upstream_url"`
	LogLevel       string          `yaml:"log_level"`
	Burst          Burst           `yaml:"burst"`
	Default        Rule            `yaml:"default"`
	Routes         map[string]Rule `yaml:"routes"`
}

// Defaults returns a working configuration for local development.
func Defaults() Config {
	return Config{
		ListenAddr:     ":8080",
		RedisAddr:      "localhost:6379",
		RedisTimeout:   50 * time.Millisecond,
		RedisPoolSize:  128,
		FailureMode:    FailLocal,
		AllowedOrigins: []string{"http://localhost:3000"},
		IdentityHeader: "X-User-ID",
		LogLevel:       "info",
		Burst:          Burst{Enabled: true, Capacity: 20, Rate: 100},
		Default:        Rule{Limit: 100, Window: time.Minute, Algorithm: SlidingWindow},
		Routes: map[string]Rule{
			"/login":      {Limit: 5, Window: time.Minute, Algorithm: FixedWindow},
			"/search":     {Limit: 50, Window: time.Minute, Algorithm: SlidingWindow},
			"/playground": {Limit: 100, Window: time.Minute, Algorithm: TokenBucket},
		},
	}
}

// Load reads defaults, then the YAML file at path (if non-empty), then
// environment variables, and validates the result.
func Load(path string) (Config, error) {
	cfg := Defaults()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("reading config: %w", err)
		}
		// A file replaces the built-in route table rather than merging with it.
		cfg.Routes = nil
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("parsing config: %w", err)
		}
	}
	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}
	cfg.Default = cfg.Default.WithDefaults()
	for route, rule := range cfg.Routes {
		cfg.Routes[route] = rule.WithDefaults()
	}
	return cfg, cfg.Validate()
}

// Validate checks every rule and setting.
func (c Config) Validate() error {
	var errs []error
	if err := c.Default.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("default rule: %w", err))
	}
	for route, rule := range c.Routes {
		if !strings.HasPrefix(route, "/") {
			errs = append(errs, fmt.Errorf("route %q must start with /", route))
		}
		if err := rule.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("route %q: %w", route, err))
		}
	}
	switch c.FailureMode {
	case FailOpen, FailClosed, FailLocal:
	default:
		errs = append(errs, fmt.Errorf("failure_mode must be open, closed or local, got %q", c.FailureMode))
	}
	if c.RedisTimeout <= 0 {
		errs = append(errs, errors.New("redis_timeout must be positive"))
	}
	if c.RedisPoolSize < 1 {
		errs = append(errs, errors.New("redis_pool_size must be positive"))
	}
	if c.Burst.Enabled && (c.Burst.Capacity < 1 || c.Burst.Rate <= 0) {
		errs = append(errs, errors.New("burst capacity and rate must be positive"))
	}
	return errors.Join(errs...)
}

func applyEnv(c *Config) error {
	// Hosting platforms (Render, Heroku, Cloud Run, ...) say which port to
	// listen on in PORT. An explicit LISTEN_ADDR still wins.
	if v, ok := os.LookupEnv("PORT"); ok && v != "" {
		c.ListenAddr = ":" + v
	}
	str := map[string]*string{
		"LISTEN_ADDR":     &c.ListenAddr,
		"REDIS_ADDR":      &c.RedisAddr,
		"ADMIN_TOKEN":     &c.AdminToken,
		"IDENTITY_HEADER": &c.IdentityHeader,
		"UPSTREAM_URL":    &c.UpstreamURL,
		"LOG_LEVEL":       &c.LogLevel,
	}
	for name, dst := range str {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
		}
	}
	// "none" turns per-user identities off: clients are keyed by IP only.
	if strings.EqualFold(c.IdentityHeader, "none") {
		c.IdentityHeader = ""
	}
	if v, ok := os.LookupEnv("FAILURE_MODE"); ok {
		c.FailureMode = FailureMode(v)
	}
	if v, ok := os.LookupEnv("ALLOWED_ORIGINS"); ok {
		c.AllowedOrigins = splitList(v)
	}
	if v, ok := os.LookupEnv("TRUSTED_PROXIES"); ok {
		c.TrustedProxies = splitList(v)
	}
	if v, ok := os.LookupEnv("REDIS_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("REDIS_TIMEOUT: %w", err)
		}
		c.RedisTimeout = d
	}
	if v, ok := os.LookupEnv("REDIS_POOL_SIZE"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("REDIS_POOL_SIZE: %w", err)
		}
		c.RedisPoolSize = n
	}
	if v, ok := os.LookupEnv("BURST_ENABLED"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("BURST_ENABLED: %w", err)
		}
		c.Burst.Enabled = b
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
