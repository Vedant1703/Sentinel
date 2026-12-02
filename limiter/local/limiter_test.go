package local_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/limiter"
	"github.com/Vedant1703/Sentinel/limiter/local"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Add(d time.Duration)     { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }
func newClock() *clock                   { return &clock{now: time.Unix(0, 0)} }
func newLimiter(c *clock) *local.Limiter { return local.New(0, local.WithClock(c.Now)) }

var rule = config.Rule{Limit: 5, Window: 5 * time.Second} // 1 token/s

func TestBurstThenRefill(t *testing.T) {
	c := newClock()
	l := newLimiter(c)
	for i := 4; i >= 0; i-- {
		res, _ := l.Allow(context.Background(), "k", rule)
		if !res.Allowed || res.Remaining != i {
			t.Fatalf("got %+v, want allowed with %d remaining", res, i)
		}
	}
	res, _ := l.Allow(context.Background(), "k", rule)
	if res.Allowed || res.RetryAfter != time.Second {
		t.Fatalf("got %+v, want blocked with 1s retry", res)
	}
	c.Add(time.Second)
	if res, _ := l.Allow(context.Background(), "k", rule); !res.Allowed {
		t.Fatal("blocked after refill")
	}
	if res, _ := l.Allow(context.Background(), "other", rule); !res.Allowed {
		t.Fatal("another key was affected")
	}
}

func TestNeverExceedsCapacity(t *testing.T) {
	c := newClock()
	l := newLimiter(c)
	c.Add(time.Hour)
	n := 0
	for range 20 {
		if res, _ := l.Allow(context.Background(), "k", rule); res.Allowed {
			n++
		}
	}
	if n != 5 {
		t.Fatalf("allowed %d after a long idle period, want 5", n)
	}
}

func TestSweepRemovesOnlyFullBuckets(t *testing.T) {
	c := newClock()
	l := newLimiter(c)
	_, _ = l.Allow(context.Background(), "idle", rule)
	c.Add(time.Second)
	_, _ = l.Allow(context.Background(), "busy", rule)
	if n := l.Sweep(); n != 1 {
		t.Fatalf("after 1s: %d keys remain, want 1 (idle refilled)", n)
	}
	c.Add(time.Second)
	if n := l.Sweep(); n != 0 {
		t.Fatalf("after 2s: %d keys remain, want 0", n)
	}
}

func TestConcurrentExactness(t *testing.T) {
	l := local.New(0, local.WithClock(func() time.Time { return time.Unix(0, 0) }))
	r := config.Rule{Limit: 1000, Window: time.Hour}
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			for range 50 {
				if res, _ := l.Allow(context.Background(), "k", r); res.Allowed {
					allowed.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 1000 {
		t.Fatalf("allowed %d, want 1000", allowed.Load())
	}
}

func TestCloseIsIdempotent(_ *testing.T) {
	l := local.New(time.Millisecond)
	l.Close()
	l.Close()
}

func BenchmarkAllow(b *testing.B) {
	r := config.Rule{Limit: 1 << 30, Window: time.Second}
	for _, keys := range []int{1, 10_000} {
		b.Run(fmt.Sprintf("keys=%d", keys), func(b *testing.B) {
			l := local.New(0)
			names := make([]string, keys)
			for i := range names {
				names[i] = fmt.Sprintf("ip:10.0.%d.%d", i/256, i%256)
			}
			var n atomic.Uint64
			b.RunParallel(func(pb *testing.PB) {
				i := int(n.Add(1))
				for pb.Next() {
					_, _ = l.Allow(context.Background(), names[i%keys], r)
					i++
				}
			})
		})
	}
}

var _ limiter.Limiter = (*local.Limiter)(nil)
