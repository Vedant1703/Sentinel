// Package redislimiter enforces global rate limits shared by every Sentinel
// node, using atomic Lua scripts in Redis.
package redislimiter

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/limiter"
)

var (
	//go:embed fixed_window.lua
	fixedWindowLua string
	//go:embed sliding_window.lua
	slidingWindowLua string
	//go:embed token_bucket.lua
	tokenBucketLua string
)

// KeyPrefix namespaces every key Sentinel writes.
const KeyPrefix = "sentinel"

// Limiter runs one Lua script per check. Scripts are sent with EVALSHA and
// fall back to EVAL once if Redis has not cached them yet.
type Limiter struct {
	client  redis.UniversalClient
	scripts map[config.Algorithm]*redis.Script
}

// New returns a Limiter that uses client.
func New(client redis.UniversalClient) *Limiter {
	return &Limiter{
		client: client,
		scripts: map[config.Algorithm]*redis.Script{
			config.FixedWindow:   redis.NewScript(fixedWindowLua),
			config.SlidingWindow: redis.NewScript(slidingWindowLua),
			config.TokenBucket:   redis.NewScript(tokenBucketLua),
		},
	}
}

// Key builds the Redis key for one client under one rule. The {...} hash tag
// keeps it on a single Redis Cluster slot; the algorithm and window are part
// of the key so changing a rule never reads state of the wrong shape.
func Key(key string, rule config.Rule) string {
	return fmt.Sprintf("%s:{%s}:%s:%d", KeyPrefix, key, rule.Algorithm, rule.Window.Milliseconds())
}

// Allow implements limiter.Limiter.
func (l *Limiter) Allow(ctx context.Context, key string, rule config.Rule) (limiter.Result, error) {
	script, ok := l.scripts[rule.Algorithm]
	if !ok {
		return limiter.Result{}, fmt.Errorf("unknown algorithm %q", rule.Algorithm)
	}
	vals, err := script.Run(ctx, l.client, []string{Key(key, rule)}, rule.Limit, rule.Window.Milliseconds()).Int64Slice()
	if err != nil {
		return limiter.Result{}, err
	}
	if len(vals) != 4 {
		return limiter.Result{}, fmt.Errorf("unexpected script reply of length %d", len(vals))
	}
	return limiter.Result{
		Allowed:    vals[0] == 1,
		Limit:      rule.Limit,
		Remaining:  int(vals[1]),
		ResetAfter: time.Duration(vals[2]) * time.Millisecond,
		RetryAfter: time.Duration(vals[3]) * time.Millisecond,
	}, nil
}

// Preload caches every script in Redis so the first requests skip EVAL.
func (l *Limiter) Preload(ctx context.Context) error {
	for _, s := range l.scripts {
		if err := s.Load(ctx, l.client).Err(); err != nil {
			return err
		}
	}
	return nil
}
