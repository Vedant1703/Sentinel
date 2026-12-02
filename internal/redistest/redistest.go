// Package redistest provides Redis servers for tests.
package redistest

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// Fake is an in-process Redis with a controllable clock.
type Fake struct {
	*miniredis.Miniredis
	Client *redis.Client
	now    time.Time
}

// NewFake starts a miniredis whose TIME starts at a whole second.
func NewFake(t testing.TB) *Fake {
	t.Helper()
	m := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: m.Addr()})
	t.Cleanup(func() { _ = c.Close() })
	f := &Fake{Miniredis: m, Client: c, now: time.Unix(1_700_000_000, 0)}
	m.SetTime(f.now)
	return f
}

// Advance moves both Redis' TIME and its key expiry clock forward.
func (f *Fake) Advance(d time.Duration) {
	f.now = f.now.Add(d)
	f.SetTime(f.now)
	f.FastForward(d)
}

// Real returns a client for the Redis at REDIS_TEST_ADDR, or skips the test.
// Tests using it must use unique keys (see UniqueKey); nothing is flushed.
func Real(t testing.TB) *redis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("REDIS_TEST_ADDR not set; skipping test against a real Redis")
	}
	c := redis.NewClient(&redis.Options{Addr: addr, PoolSize: 256})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Ping(ctx).Err(); err != nil {
		t.Fatalf("REDIS_TEST_ADDR=%s: %v", addr, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// UniqueKey returns a key no other test run will use.
func UniqueKey(t testing.TB) string {
	return fmt.Sprintf("test:%s:%d", t.Name(), time.Now().UnixNano())
}
