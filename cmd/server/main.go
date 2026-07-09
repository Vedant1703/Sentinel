package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant/distributed-rate-limiter/config"
	burstlimiter "github.com/Vedant/distributed-rate-limiter/limiter/burst"
	redislimiter "github.com/Vedant/distributed-rate-limiter/limiter/redis"
	"github.com/Vedant/distributed-rate-limiter/metrics"
	"github.com/Vedant/distributed-rate-limiter/middleware"
)

func initRedis(failOpen bool) *redis.Client {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}

	var opts *redis.Options
	var err error

	if strings.HasPrefix(addr, "redis://") || strings.HasPrefix(addr, "rediss://") {
		opts, err = redis.ParseURL(addr)
		if err != nil {
			log.Fatalf("invalid redis url: %v", err)
		}
	} else {
		opts = &redis.Options{
			Addr: addr,
		}
	}

	rdb := redis.NewClient(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		if failOpen {
			log.Printf("WARNING: redis connection failed: %v. Running in FAIL-OPEN mode.", err)
		} else {
			log.Fatalf("redis connection failed: %v", err)
		}
	}

	return rdb
}

func main() {
	failOpen := true

	// Initialize shared Redis client and loaded script
	rdb := initRedis(failOpen)
	script := redislimiter.GetEmbeddedScript()

	// Burst limiter (local)
	burstLimiter := burstlimiter.NewLimiter(20, 50*time.Millisecond)

	// Configurable per-route rules
	cfg := config.Config{
		Routes: map[string]config.Rule{
			"/login":      {Limit: 5, Window: time.Minute},
			"/search":     {Limit: 50, Window: time.Minute},
			"/playground": {Limit: 100, Window: time.Minute}, // Add playground route default configuration
		},
		Default: config.Rule{
			Limit:  100,
			Window: time.Minute,
		},
	}

	rateLimiter := middleware.NewRateLimitMiddleware(
		rdb,
		script,
		burstLimiter,
		cfg,
		failOpen,
	)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "Request allowed")
	})
	http.Handle("/", middleware.CORSMiddleware(rateLimiter.Middleware(handler)))
	http.Handle("/metrics", middleware.CORSMiddleware(metrics.Handler()))

	// Dynamic Config Endpoint
	http.Handle("/api/config", middleware.CORSMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req struct {
			Path   string `json:"path"`
			Limit  int    `json:"limit"`
			Window int    `json:"window"` // seconds
		}

		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		rateLimiter.UpdateConfig(req.Path, req.Limit, time.Duration(req.Window)*time.Second)
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "Updated %s: %d reqs / %ds", req.Path, req.Limit, req.Window)
	})))

	fmt.Println("Server running on :8080")
	http.ListenAndServe(":8080", nil)
}
