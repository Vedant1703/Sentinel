// Command server runs a Sentinel node.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/app"
	"github.com/Vedant1703/Sentinel/config"
	redislimiter "github.com/Vedant1703/Sentinel/limiter/redis"
)

func main() {
	if err := run(); err != nil {
		slog.Error("sentinel stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", os.Getenv("CONFIG_FILE"), "path to a YAML config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := newRedis(cfg)
	if err != nil {
		return err
	}
	if client != nil {
		defer client.Close()
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := client.Ping(pctx).Err(); err != nil {
			log.Warn("redis not reachable at startup", "addr", cfg.RedisAddr, "err", err, "failure_mode", cfg.FailureMode)
		} else if err := redislimiter.New(client).Preload(pctx); err != nil {
			log.Warn("preloading lua scripts failed", "err", err)
		}
		cancel()
	}

	a, err := app.New(cfg, client, log)
	if err != nil {
		return err
	}
	defer a.Close()
	go a.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("sentinel listening", "addr", cfg.ListenAddr, "failure_mode", cfg.FailureMode,
			"upstream", cfg.UpstreamURL, "admin_api_writes", cfg.AdminToken != "")
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			return err
		}
	}
	return nil
}

// newRedis returns a nil interface when REDIS_ADDR is set to an empty
// string. It returns the interface type, not *redis.Client, on purpose: a
// nil *redis.Client stored in an interface is not == nil, and the app would
// then try to use it.
func newRedis(cfg config.Config) (redis.UniversalClient, error) {
	if cfg.RedisAddr == "" {
		return nil, nil
	}
	opts := &redis.Options{Addr: cfg.RedisAddr}
	if strings.HasPrefix(cfg.RedisAddr, "redis://") || strings.HasPrefix(cfg.RedisAddr, "rediss://") {
		var err error
		if opts, err = redis.ParseURL(cfg.RedisAddr); err != nil {
			return nil, err
		}
	}
	opts.DialTimeout = time.Second
	opts.ReadTimeout = cfg.RedisTimeout
	opts.WriteTimeout = cfg.RedisTimeout
	opts.PoolSize = cfg.RedisPoolSize
	opts.MinIdleConns = min(16, cfg.RedisPoolSize/4)
	return redis.NewClient(opts), nil
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
	slog.SetDefault(log)
	return log
}
