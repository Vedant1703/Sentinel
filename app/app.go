// Package app wires Sentinel's components into a single http.Handler.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/admin"
	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/limiter/breaker"
	"github.com/Vedant1703/Sentinel/limiter/local"
	redislimiter "github.com/Vedant1703/Sentinel/limiter/redis"
	"github.com/Vedant1703/Sentinel/metrics"
	"github.com/Vedant1703/Sentinel/middleware"
	"github.com/Vedant1703/Sentinel/rules"
)

// Breaker settings: open after 5 straight Redis failures, retry after 2s.
const (
	breakerThreshold = 5
	breakerCooldown  = 2 * time.Second
)

// App is a configured Sentinel node.
type App struct {
	cfg      config.Config
	node     string
	client   redis.UniversalClient
	log      *slog.Logger
	rules    *rules.Store
	metrics  *metrics.Metrics
	breaker  *breaker.Breaker
	handler  http.Handler
	limiters []*local.Limiter
}

// New builds an App. client may be nil, in which case every request is
// handled by cfg.FailureMode.
func New(cfg config.Config, client redis.UniversalClient, log *slog.Logger) (*App, error) {
	a := &App{cfg: cfg, client: client, log: log, metrics: metrics.New()}
	a.breaker = breaker.New(breakerThreshold, breakerCooldown, nil, func(s breaker.State) {
		a.metrics.BreakerState(int(s))
		log.Warn("redis circuit breaker changed state", "state", s.String())
	})
	a.rules = rules.New(cfg.Default, cfg.Routes, client, log)

	keys, err := middleware.NewKeyExtractor(cfg.TrustedProxies, cfg.IdentityHeader)
	if err != nil {
		return nil, err
	}

	fallback := local.New(time.Minute)
	a.limiters = append(a.limiters, fallback)
	rl := &middleware.RateLimiter{
		Rules:    a.rules,
		Fallback: fallback,
		Breaker:  a.breaker,
		Mode:     cfg.FailureMode,
		Timeout:  cfg.RedisTimeout,
		Keys:     keys,
		Metrics:  a.metrics,
		Log:      log,
	}
	if client != nil {
		rl.Global = redislimiter.New(client)
	}
	if cfg.Burst.Enabled {
		burst := local.New(time.Minute)
		a.limiters = append(a.limiters, burst)
		rl.Burst = burst
		rl.BurstRule = config.Rule{
			Limit:  cfg.Burst.Capacity,
			Window: time.Duration(float64(cfg.Burst.Capacity) / cfg.Burst.Rate * float64(time.Second)),
		}
	}

	upstream, err := a.upstream()
	if err != nil {
		return nil, err
	}

	a.node, _ = os.Hostname()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", a.ready)
	mux.Handle("GET /metrics", a.metrics.Handler())
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, _ *http.Request) {
		s := a.metrics.Summary()
		s.Node, s.BreakerState = a.node, a.breaker.State().String()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s)
	})
	mux.Handle("/api/config", rl.Wrap(&admin.Handler{Rules: a.rules, Token: cfg.AdminToken, Metrics: a.metrics, Log: log}))
	mux.Handle("/", rl.Wrap(upstream))

	a.handler = middleware.CORS(cfg.AllowedOrigins)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Sentinel-Node", a.node)
		mux.ServeHTTP(w, r)
	}))
	return a, nil
}

// upstream is where allowed requests go: a reverse proxy to UPSTREAM_URL, or
// a small echo handler for demos.
func (a *App) upstream() (http.Handler, error) {
	if a.cfg.UpstreamURL == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "request allowed", "path": r.URL.Path})
		}), nil
	}
	target, err := url.Parse(a.cfg.UpstreamURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("invalid UPSTREAM_URL %q", a.cfg.UpstreamURL)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			a.log.Error("upstream request failed", "path", r.URL.Path, "err", err)
			w.WriteHeader(http.StatusBadGateway)
		},
	}, nil
}

func (a *App) ready(w http.ResponseWriter, r *http.Request) {
	status, redisState := http.StatusOK, "disabled"
	if a.client != nil {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		redisState = "ok"
		if err := a.client.Ping(ctx).Err(); err != nil {
			redisState = "down"
			// Only a node that cannot serve without Redis is unready.
			if a.cfg.FailureMode == config.FailClosed {
				status = http.StatusServiceUnavailable
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"redis":        redisState,
		"breaker":      a.breaker.State().String(),
		"failure_mode": string(a.cfg.FailureMode),
	})
}

// Handler returns the root handler.
func (a *App) Handler() http.Handler { return a.handler }

// Rules exposes the rule store (used by tests).
func (a *App) Rules() *rules.Store { return a.rules }

// Run keeps rules in sync with other nodes until ctx is cancelled.
func (a *App) Run(ctx context.Context) { a.rules.Watch(ctx) }

// Close stops background goroutines.
func (a *App) Close() {
	for _, l := range a.limiters {
		l.Close()
	}
}
