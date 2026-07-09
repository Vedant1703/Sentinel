package burst

import (
	"sync"
	"time"
)

type Limiter struct {
	mu       sync.Mutex
	requests map[string][]time.Time
	limit    int
	window   time.Duration
	stopChan chan struct{}
}

func NewLimiter(limit int, window time.Duration) *Limiter {
	l := &Limiter{
		requests: make(map[string][]time.Time),
		limit:    limit,
		window:   window,
		stopChan: make(chan struct{}),
	}
	go l.startCleanupSweeper(1 * time.Minute)
	return l
}

// Close stops the background cleanup sweeper goroutine
func (l *Limiter) Close() {
	close(l.stopChan)
}

func (l *Limiter) startCleanupSweeper(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			l.sweep()
		case <-l.stopChan:
			return
		}
	}
}

func (l *Limiter) sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	for key, timestamps := range l.requests {
		validCount := 0
		for _, ts := range timestamps {
			if now.Sub(ts) <= l.window {
				validCount++
			}
		}
		if validCount == 0 {
			delete(l.requests, key)
		} else if validCount < len(timestamps) {
			// Compact the slice
			valid := make([]time.Time, 0, validCount)
			for _, ts := range timestamps {
				if now.Sub(ts) <= l.window {
					valid = append(valid, ts)
				}
			}
			l.requests[key] = valid
		}
	}
}

func (l *Limiter) Allow(key string) (bool, error) {
	return l.allow(key), nil
}

func (l *Limiter) allow(key string) bool {	
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	timestamps := l.requests[key]
	valid := make([]time.Time, 0, len(timestamps))

	for _, ts := range timestamps {
		if now.Sub(ts) <= l.window {
			valid = append(valid, ts)
		}
	}

	if len(valid) >= l.limit {
		l.requests[key] = valid
		return false
	}

	valid = append(valid, now)
	l.requests[key] = valid
	return true
}
