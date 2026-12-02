package redislimiter_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/internal/redistest"
	"github.com/Vedant1703/Sentinel/limiter"
	redislimiter "github.com/Vedant1703/Sentinel/limiter/redis"
)

var ctx = context.Background()

type step struct {
	advance   time.Duration
	allowed   bool
	remaining int
	retry     time.Duration
}

func run(t *testing.T, f *redistest.Fake, rule config.Rule, steps []step) {
	t.Helper()
	l := redislimiter.New(f.Client)
	for i, s := range steps {
		f.Advance(s.advance)
		res, err := l.Allow(ctx, "client", rule)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if res.Allowed != s.allowed || res.Remaining != s.remaining || res.RetryAfter != s.retry {
			t.Fatalf("step %d: got allowed=%v remaining=%d retry=%v, want allowed=%v remaining=%d retry=%v",
				i, res.Allowed, res.Remaining, res.RetryAfter, s.allowed, s.remaining, s.retry)
		}
		if res.Limit != rule.Limit {
			t.Fatalf("step %d: limit %d, want %d", i, res.Limit, rule.Limit)
		}
	}
}

func TestFixedWindow(t *testing.T) {
	f := redistest.NewFake(t)
	rule := config.Rule{Limit: 3, Window: time.Second, Algorithm: config.FixedWindow}
	run(t, f, rule, []step{
		{0, true, 2, 0},
		{0, true, 1, 0},
		{0, true, 0, 0},
		{0, false, 0, time.Second},
		{400 * time.Millisecond, false, 0, 600 * time.Millisecond},
		{600 * time.Millisecond, true, 2, 0}, // window expired
	})
}

func TestSlidingWindow(t *testing.T) {
	f := redistest.NewFake(t)
	rule := config.Rule{Limit: 10, Window: 10 * time.Second, Algorithm: config.SlidingWindow}
	var steps []step
	for i := 9; i >= 0; i-- {
		steps = append(steps, step{0, true, i, 0})
	}
	steps = append(steps,
		// Window full: wait for the current window to end.
		step{0, false, 0, 10 * time.Second},
		// Next window: the previous 10 still count fully (weight 1.0), and
		// one request is allowed once 10% of them have slid out.
		step{10 * time.Second, false, 0, time.Second},
		step{time.Second, true, 0, 0},
		step{0, false, 0, time.Second},
		// Two windows later nothing counts any more.
		step{20 * time.Second, true, 9, 0},
	)
	run(t, f, rule, steps)
}

// The classic fixed-window flaw: a client fills the end of one window and the
// start of the next, sending ~2x the limit in a moment. The sliding window
// must not allow that.
func TestSlidingWindowSmoothsBoundary(t *testing.T) {
	for _, tc := range []struct {
		algo    config.Algorithm
		wantMin int // fixed window is expected to show the flaw
		wantMax int
	}{{config.FixedWindow, 19, 19}, {config.SlidingWindow, 0, 10}} {
		t.Run(string(tc.algo), func(t *testing.T) {
			f := redistest.NewFake(t)
			l := redislimiter.New(f.Client)
			rule := config.Rule{Limit: 10, Window: 10 * time.Second, Algorithm: tc.algo}
			_, _ = l.Allow(ctx, "c", rule) // t=0 starts the window
			burst := func() int {
				n := 0
				for range 15 {
					if res, _ := l.Allow(ctx, "c", rule); res.Allowed {
						n++
					}
				}
				return n
			}
			f.Advance(9500 * time.Millisecond)
			sent := burst()
			f.Advance(600 * time.Millisecond) // just past the boundary
			sent += burst()
			if sent < tc.wantMin || sent > tc.wantMax {
				t.Fatalf("allowed %d requests within 600ms, want %d..%d", sent, tc.wantMin, tc.wantMax)
			}
			t.Logf("%s allowed %d requests within 600ms around the window boundary (limit 10)", tc.algo, sent)
		})
	}
}

func TestTokenBucket(t *testing.T) {
	f := redistest.NewFake(t)
	rule := config.Rule{Limit: 10, Window: 10 * time.Second, Algorithm: config.TokenBucket} // 1 token/s
	var steps []step
	for i := 9; i >= 0; i-- {
		steps = append(steps, step{0, true, i, 0})
	}
	steps = append(steps,
		step{0, false, 0, time.Second},
		step{500 * time.Millisecond, false, 0, 500 * time.Millisecond},
		step{500 * time.Millisecond, true, 0, 0},
		step{0, false, 0, time.Second},
		step{time.Hour, true, 9, 0}, // refills to capacity, never beyond
	)
	run(t, f, rule, steps)
}

func TestKeysAreIndependent(t *testing.T) {
	f := redistest.NewFake(t)
	l := redislimiter.New(f.Client)
	rule := config.Rule{Limit: 1, Window: time.Minute, Algorithm: config.FixedWindow}
	for _, key := range []string{"a", "b"} {
		if res, _ := l.Allow(ctx, key, rule); !res.Allowed {
			t.Fatalf("first request for %q blocked", key)
		}
	}
	if res, _ := l.Allow(ctx, "a", rule); res.Allowed {
		t.Fatal("second request for a allowed")
	}
}

// Changing a rule's algorithm must not hit WRONGTYPE on the old key.
func TestRuleChangeUsesFreshKey(t *testing.T) {
	f := redistest.NewFake(t)
	l := redislimiter.New(f.Client)
	for _, algo := range []config.Algorithm{config.FixedWindow, config.SlidingWindow, config.TokenBucket} {
		if _, err := l.Allow(ctx, "k", config.Rule{Limit: 5, Window: time.Minute, Algorithm: algo}); err != nil {
			t.Fatalf("%s: %v", algo, err)
		}
	}
}

func TestRedisDown(t *testing.T) {
	f := redistest.NewFake(t)
	l := redislimiter.New(f.Client)
	f.Close()
	if _, err := l.Allow(ctx, "k", config.Rule{Limit: 1, Window: time.Second, Algorithm: config.FixedWindow}); err == nil {
		t.Fatal("expected an error with Redis down")
	}
}

// Many goroutines hammering one key must never exceed the limit: the Lua
// scripts are atomic. Runs on miniredis and, if REDIS_TEST_ADDR is set, on a
// real Redis.
func TestConcurrentExactness(t *testing.T) {
	clients := map[string]func(t *testing.T) *redis.Client{
		"miniredis": func(t *testing.T) *redis.Client { return redistest.NewFake(t).Client },
		"real":      func(t *testing.T) *redis.Client { return redistest.Real(t) },
	}
	for name, newClient := range clients {
		for _, algo := range []config.Algorithm{config.FixedWindow, config.SlidingWindow, config.TokenBucket} {
			t.Run(name+"/"+string(algo), func(t *testing.T) {
				l := redislimiter.New(newClient(t))
				rule := config.Rule{Limit: 100, Window: time.Hour, Algorithm: algo}
				key := redistest.UniqueKey(t)
				var allowed atomic.Int64
				var wg sync.WaitGroup
				for range 50 {
					wg.Go(func() {
						for range 10 {
							res, err := l.Allow(ctx, key, rule)
							if err != nil {
								t.Error(err)
								return
							}
							if res.Allowed {
								allowed.Add(1)
							}
						}
					})
				}
				wg.Wait()
				if got := allowed.Load(); got != 100 {
					t.Fatalf("allowed %d of 500 requests, want exactly 100", got)
				}
			})
		}
	}
}

func BenchmarkAllow(b *testing.B) {
	c := redistest.Real(b)
	l := redislimiter.New(c)
	if err := l.Preload(ctx); err != nil {
		b.Fatal(err)
	}
	for _, algo := range []config.Algorithm{config.FixedWindow, config.SlidingWindow, config.TokenBucket} {
		b.Run(string(algo), func(b *testing.B) {
			rule := config.Rule{Limit: 1 << 30, Window: time.Minute, Algorithm: algo}
			key := redistest.UniqueKey(b)
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if _, err := l.Allow(ctx, key, rule); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}

var _ limiter.Limiter = (*redislimiter.Limiter)(nil)
