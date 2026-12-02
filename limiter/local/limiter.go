// Package local is an in-memory, per-node token-bucket limiter. Sentinel uses
// it as the fast first layer (burst protection) and as the fallback when
// Redis is unreachable.
//
// State is split across shards, each with its own mutex, so concurrent
// requests for different keys rarely contend on the same lock.
package local

import (
	"context"
	"hash/maphash"
	"math"
	"sync"
	"time"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/limiter"
)

const shardCount = 64

type bucket struct {
	tokens float64
	last   time.Time
	// fullAt is when the bucket will be full again; after that it holds no
	// information and can be deleted.
	fullAt time.Time
}

type shard struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

// Limiter is safe for concurrent use.
type Limiter struct {
	shards [shardCount]shard
	seed   maphash.Seed
	now    func() time.Time
	stop   chan struct{}
	once   sync.Once
}

// Option configures a Limiter.
type Option func(*Limiter)

// WithClock replaces time.Now, for deterministic tests.
func WithClock(now func() time.Time) Option {
	return func(l *Limiter) { l.now = now }
}

// New starts a Limiter whose idle buckets are swept every sweepEvery.
// Pass 0 to disable the sweeper (tests call Sweep directly). Call Close to
// stop the sweeper.
func New(sweepEvery time.Duration, opts ...Option) *Limiter {
	l := &Limiter{seed: maphash.MakeSeed(), now: time.Now, stop: make(chan struct{})}
	for i := range l.shards {
		l.shards[i].buckets = make(map[string]*bucket)
	}
	for _, opt := range opts {
		opt(l)
	}
	if sweepEvery > 0 {
		go l.sweepLoop(sweepEvery)
	}
	return l
}

// Allow implements limiter.Limiter: a bucket of rule.Limit tokens refilled at
// rule.Limit per rule.Window, regardless of rule.Algorithm.
func (l *Limiter) Allow(_ context.Context, key string, rule config.Rule) (limiter.Result, error) {
	capacity := float64(rule.Limit)
	rate := capacity / float64(rule.Window) // tokens per nanosecond
	now := l.now()

	s := &l.shards[maphash.String(l.seed, key)%shardCount]
	s.mu.Lock()
	b, ok := s.buckets[key]
	if !ok {
		b = &bucket{tokens: capacity, last: now}
		s.buckets[key] = b
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = math.Min(capacity, b.tokens+float64(elapsed)*rate)
		b.last = now
	}
	res := limiter.Result{Limit: rule.Limit}
	if b.tokens >= 1 {
		b.tokens--
		res.Allowed = true
	} else {
		res.RetryAfter = time.Duration(math.Ceil((1 - b.tokens) / rate))
	}
	res.Remaining = int(b.tokens)
	res.ResetAfter = time.Duration(math.Ceil((capacity - b.tokens) / rate))
	b.fullAt = now.Add(res.ResetAfter)
	s.mu.Unlock()
	return res, nil
}

// Sweep deletes buckets that have refilled completely and reports how many
// keys remain.
func (l *Limiter) Sweep() int {
	now := l.now()
	remaining := 0
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		for k, b := range s.buckets {
			if !now.Before(b.fullAt) {
				delete(s.buckets, k)
			}
		}
		remaining += len(s.buckets)
		s.mu.Unlock()
	}
	return remaining
}

// Close stops the background sweeper. It is safe to call more than once.
func (l *Limiter) Close() {
	l.once.Do(func() { close(l.stop) })
}

func (l *Limiter) sweepLoop(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			l.Sweep()
		case <-l.stop:
			return
		}
	}
}
