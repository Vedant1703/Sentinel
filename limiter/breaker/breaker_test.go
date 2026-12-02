package breaker_test

import (
	"testing"
	"time"

	"github.com/Vedant1703/Sentinel/limiter/breaker"
)

func TestLifecycle(t *testing.T) {
	now := time.Unix(0, 0)
	var changes []breaker.State
	b := breaker.New(3, time.Second, func() time.Time { return now }, func(s breaker.State) { changes = append(changes, s) })

	for range 2 {
		if !b.Allow() {
			t.Fatal("closed breaker rejected a call")
		}
		b.Failure()
	}
	if b.State() != breaker.Closed {
		t.Fatal("opened before the threshold")
	}
	b.Allow()
	b.Failure()
	if b.State() != breaker.Open || b.Allow() {
		t.Fatal("did not open at the threshold")
	}

	now = now.Add(time.Second)
	if !b.Allow() || b.State() != breaker.HalfOpen {
		t.Fatal("did not let a probe through after the cooldown")
	}
	if b.Allow() {
		t.Fatal("let a second concurrent probe through")
	}
	b.Failure()
	if b.State() != breaker.Open {
		t.Fatal("failed probe did not reopen")
	}

	now = now.Add(time.Second)
	b.Allow()
	b.Success()
	if b.State() != breaker.Closed || !b.Allow() {
		t.Fatal("successful probe did not close")
	}

	want := []breaker.State{breaker.Open, breaker.HalfOpen, breaker.Open, breaker.HalfOpen, breaker.Closed}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Fatalf("changes = %v, want %v", changes, want)
		}
	}
}

func TestSuccessResetsFailureCount(t *testing.T) {
	b := breaker.New(2, time.Second, nil, nil)
	b.Failure()
	b.Success()
	b.Failure()
	if b.State() != breaker.Closed {
		t.Fatal("non-consecutive failures opened the breaker")
	}
}

func TestStateString(t *testing.T) {
	for s, want := range map[breaker.State]string{breaker.Closed: "closed", breaker.Open: "open", breaker.HalfOpen: "half_open"} {
		if s.String() != want {
			t.Errorf("%d.String() = %q, want %q", s, s.String(), want)
		}
	}
}
