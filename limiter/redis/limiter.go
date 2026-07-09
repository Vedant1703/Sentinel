package redislimiter

import (
	"context"
	_ "embed"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed ratelimit.lua
var rateLimitLuaScript string

type Limiter struct {
	client *redis.Client
	script *redis.Script
	limit  int
	window time.Duration
}

func NewLimiter(client *redis.Client, script *redis.Script, limit int, window time.Duration) *Limiter {
	return &Limiter{
		client: client,
		script: script,
		limit:  limit,
		window: window,
	}
}

// GetEmbeddedScript returns a loaded redis.Script from the embedded content
func GetEmbeddedScript() *redis.Script {
	return redis.NewScript(rateLimitLuaScript)
}

func (l *Limiter) Allow(key string) (bool, error) {
	ctx := context.Background()

	res, err := l.script.Run(
		ctx,
		l.client,
		[]string{key},
		int(l.window.Seconds()),
		l.limit,
	).Int()

	if err != nil {
		return false, err
	}

	return res == 1, nil
}
