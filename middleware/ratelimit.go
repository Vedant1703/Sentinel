// Package middleware contains Sentinel's HTTP middleware: client
// identification, CORS and the two-layer rate limiter.
package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/limiter"
	"github.com/Vedant1703/Sentinel/limiter/breaker"
	"github.com/Vedant1703/Sentinel/metrics"
	"github.com/Vedant1703/Sentinel/rules"
)

// RateLimiter checks each request in two layers:
//
//  1. Burst (optional): an in-memory token bucket per client on this node.
//     Costs nanoseconds and stops a single client's spike before it reaches
//     Redis.
//  2. Global: the matched route's rule, enforced in Redis so the quota is
//     shared by every node.
//
// If Redis fails or its circuit breaker is open, FailureMode decides: let the
// request through, reject it, or enforce the same rule per node in memory.
type RateLimiter struct {
	Rules     *rules.Store
	Global    limiter.Limiter // nil: no Redis, always use the failure mode
	Burst     limiter.Limiter // nil: burst layer disabled
	BurstRule config.Rule
	Fallback  limiter.Limiter // used in FailLocal mode
	Breaker   *breaker.Breaker
	Mode      config.FailureMode
	Timeout   time.Duration
	Keys      *KeyExtractor
	Metrics   *metrics.Metrics
	Log       *slog.Logger
}

// Wrap returns next guarded by the rate limiter.
func (rl *RateLimiter) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, rule := rl.Rules.Snapshot().Match(r.URL.Path)
		id := rl.Keys.Identity(r)

		if rl.Burst != nil {
			res, _ := rl.Burst.Allow(r.Context(), id, rl.BurstRule)
			if !res.Allowed {
				rl.reject(w, r, route, id, metrics.LayerBurst, res)
				return
			}
		}

		res, layer, err := rl.check(r.Context(), route+"|"+id, rule)
		if err != nil {
			rl.Metrics.Observe(route, metrics.Blocked, layer)
			writeJSONError(w, http.StatusServiceUnavailable, "rate limiter unavailable", 0)
			return
		}
		if !res.Allowed {
			rl.reject(w, r, route, id, layer, res)
			return
		}
		rl.Metrics.Observe(route, metrics.Allowed, layer)
		if layer != metrics.LayerFailOpen {
			setRateLimitHeaders(w.Header(), rule, res)
		}
		next.ServeHTTP(w, r)
	})
}

var errFailClosed = errors.New("redis unavailable and failure mode is closed")

// check runs the global limiter, falling back according to rl.Mode.
func (rl *RateLimiter) check(ctx context.Context, key string, rule config.Rule) (limiter.Result, string, error) {
	if rl.Global != nil && rl.Breaker.Allow() {
		cctx, cancel := context.WithTimeout(ctx, rl.Timeout)
		start := time.Now()
		res, err := rl.Global.Allow(cctx, key, rule)
		cancel()
		rl.Metrics.CheckDuration("redis", time.Since(start).Seconds())
		if err == nil {
			rl.Breaker.Success()
			return res, metrics.LayerGlobal, nil
		}
		if ctx.Err() != nil {
			// The client went away; that says nothing about Redis' health.
			rl.Breaker.Success()
			return limiter.Result{}, metrics.LayerGlobal, ctx.Err()
		}
		rl.Breaker.Failure()
		rl.Metrics.RedisError()
		rl.Log.Warn("redis check failed", "err", err, "mode", rl.Mode)
	}

	switch rl.Mode {
	case config.FailOpen:
		return limiter.Result{Allowed: true, Limit: rule.Limit}, metrics.LayerFailOpen, nil
	case config.FailLocal:
		start := time.Now()
		res, err := rl.Fallback.Allow(ctx, key, rule)
		rl.Metrics.CheckDuration("local", time.Since(start).Seconds())
		return res, metrics.LayerFallback, err
	default:
		return limiter.Result{}, metrics.LayerFailShut, errFailClosed
	}
}

func (rl *RateLimiter) reject(w http.ResponseWriter, r *http.Request, route, id, layer string, res limiter.Result) {
	rl.Metrics.Observe(route, metrics.Blocked, layer)
	rl.Log.Debug("blocked", "route", route, "client", id, "layer", layer, "path", r.URL.Path)
	rule := rl.BurstRule
	if layer != metrics.LayerBurst {
		_, rule = rl.Rules.Snapshot().Match(r.URL.Path)
	}
	setRateLimitHeaders(w.Header(), rule, res)
	w.Header().Set("Retry-After", strconv.Itoa(ceilSeconds(res.RetryAfter)))
	writeJSONError(w, http.StatusTooManyRequests, "rate limit exceeded", res.RetryAfter)
}

// setRateLimitHeaders follows the IETF RateLimit header fields draft.
func setRateLimitHeaders(h http.Header, rule config.Rule, res limiter.Result) {
	h.Set("RateLimit-Limit", strconv.Itoa(res.Limit))
	h.Set("RateLimit-Remaining", strconv.Itoa(max(res.Remaining, 0)))
	h.Set("RateLimit-Reset", strconv.Itoa(ceilSeconds(res.ResetAfter)))
	h.Set("RateLimit-Policy", fmt.Sprintf("%d;w=%d", rule.Limit, ceilSeconds(rule.Window)))
}

func ceilSeconds(d time.Duration) int {
	return int(math.Ceil(d.Seconds()))
}

func writeJSONError(w http.ResponseWriter, status int, msg string, retry time.Duration) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]any{"error": msg}
	if retry > 0 {
		body["retry_after_ms"] = retry.Milliseconds()
	}
	_ = json.NewEncoder(w).Encode(body)
}
