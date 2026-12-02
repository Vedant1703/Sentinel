// Package breaker is a minimal circuit breaker. After Threshold consecutive
// failures it opens and rejects calls for Cooldown, so a dead Redis costs
// nothing per request instead of a full timeout. Then it lets one probe
// through (half-open); success closes it, failure opens it again.
package breaker

import (
	"sync"
	"time"
)

// State of the breaker.
type State int

// Breaker states.
const (
	Closed State = iota
	Open
	HalfOpen
)

func (s State) String() string {
	switch s {
	case Closed:
		return "closed"
	case Open:
		return "open"
	default:
		return "half_open"
	}
}

// Breaker is safe for concurrent use.
type Breaker struct {
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	onChange  func(State)

	mu       sync.Mutex
	state    State
	failures int
	openedAt time.Time
	probing  bool
}

// New returns a closed Breaker. onChange, if not nil, is called (without the
// lock held) whenever the state changes.
func New(threshold int, cooldown time.Duration, now func() time.Time, onChange func(State)) *Breaker {
	if now == nil {
		now = time.Now
	}
	return &Breaker{threshold: threshold, cooldown: cooldown, now: now, onChange: onChange}
}

// Allow reports whether a call may proceed. Every Allow that returns true
// must be followed by exactly one Success or Failure.
func (b *Breaker) Allow() bool {
	b.mu.Lock()
	var changed bool
	defer func() {
		st := b.state
		b.mu.Unlock()
		if changed && b.onChange != nil {
			b.onChange(st)
		}
	}()
	switch b.state {
	case Closed:
		return true
	case Open:
		if b.now().Sub(b.openedAt) < b.cooldown {
			return false
		}
		b.state, changed = HalfOpen, true
		b.probing = true
		return true
	default: // HalfOpen: only one probe at a time
		if b.probing {
			return false
		}
		b.probing = true
		return true
	}
}

// Success records a successful call.
func (b *Breaker) Success() {
	b.mu.Lock()
	changed := b.state != Closed
	b.state, b.failures, b.probing = Closed, 0, false
	b.mu.Unlock()
	if changed && b.onChange != nil {
		b.onChange(Closed)
	}
}

// Failure records a failed call.
func (b *Breaker) Failure() {
	b.mu.Lock()
	b.failures++
	changed := false
	if b.state == HalfOpen || b.failures >= b.threshold {
		changed = b.state != Open
		b.state, b.openedAt, b.probing = Open, b.now(), false
	}
	b.mu.Unlock()
	if changed && b.onChange != nil {
		b.onChange(Open)
	}
}

// State returns the current state.
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}
