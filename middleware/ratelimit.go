package middleware

import (
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant/distributed-rate-limiter/config"
	"github.com/Vedant/distributed-rate-limiter/limiter"
	burstlimiter "github.com/Vedant/distributed-rate-limiter/limiter/burst"
	redislimiter "github.com/Vedant/distributed-rate-limiter/limiter/redis"
	"github.com/Vedant/distributed-rate-limiter/metrics"
)

type RateLimitMiddleware struct {
	mu            sync.RWMutex
	burstLimiter  limiter.RateLimiter
	redisLimiters map[string]limiter.RateLimiter
	cfg           config.Config
	failOpen      bool
	client        *redis.Client
	script        *redis.Script
}

func NewRateLimitMiddleware(
	client *redis.Client,
	script *redis.Script,
	burst *burstlimiter.Limiter,
	cfg config.Config,
	failOpen bool,
) *RateLimitMiddleware {

	redisLimiters := make(map[string]limiter.RateLimiter)

	for route, rule := range cfg.Routes {
		redisLimiters[route] = redislimiter.NewLimiter(client, script, rule.Limit, rule.Window)
	}

	// default limiter
	redisLimiters["default"] = redislimiter.NewLimiter(
		client,
		script,
		cfg.Default.Limit,
		cfg.Default.Window,
	)

	return &RateLimitMiddleware{
		burstLimiter:  burst,
		redisLimiters: redisLimiters,
		cfg:           cfg,
		failOpen:      failOpen,
		client:        client,
		script:        script,
	}
}

// UpdateConfig dynamically updates the rate limit for a specific route
func (rl *RateLimitMiddleware) UpdateConfig(path string, limit int, window time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.redisLimiters[path] = redislimiter.NewLimiter(rl.client, rl.script, limit, window)
	log.Printf("UPDATED config for path=%s: limit=%d window=%v\n", path, limit, window)
}

func (rl *RateLimitMiddleware) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		path := r.URL.Path

		// Choose route limiter (using longest prefix matching)
		rl.mu.RLock()
		limiter, ok := rl.redisLimiters[path]
		matchedPath := path
		if !ok {
			// Find longest prefix match
			longestPrefix := ""
			for prefix := range rl.redisLimiters {
				if prefix != "default" && len(prefix) > len(longestPrefix) && len(path) >= len(prefix) && path[:len(prefix)] == prefix {
					longestPrefix = prefix
				}
			}
			if longestPrefix != "" {
				limiter = rl.redisLimiters[longestPrefix]
				matchedPath = longestPrefix
			} else {
				limiter = rl.redisLimiters["default"]
				matchedPath = "default"
			}
		}
		rl.mu.RUnlock()

		key := ExtractKey(r, matchedPath)

		// 1️⃣ Burst limiter
		allowedBurst, err := rl.burstLimiter.Allow(key)
		if err != nil {
			log.Printf("BURST ERROR key=%s path=%s err=%v\n", key, path, err)
			metrics.IncErrors()
			if !rl.failOpen {
				http.Error(w, "rate limiter unavailable", http.StatusServiceUnavailable)
				return
			}
		} else if !allowedBurst {
			log.Printf("BLOCKED burst key=%s path=%s\n", key, path)
			metrics.IncBlocked()
			metrics.IncRouteBlocked(path)
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}

		// 2️⃣ Redis limiter check
		allowed, err := limiter.Allow(key)
		if err != nil {
			log.Printf("REDIS ERROR key=%s path=%s err=%v\n", key, path, err)
			metrics.IncErrors()

			if !rl.failOpen {
				http.Error(w, "rate limiter unavailable", http.StatusServiceUnavailable)
				return
			}
		} else if !allowed {
			log.Printf("BLOCKED redis key=%s path=%s\n", key, path)
			metrics.IncBlocked()
			metrics.IncRouteBlocked(path)
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}

		metrics.IncAllowed()
		metrics.IncRouteAllowed(path)
		next.ServeHTTP(w, r)
	})
}
