// Package limiter defines the interface shared by Sentinel's rate-limiting
// backends (Redis for global limits, in-memory for burst and fallback).
package limiter

import (
	"context"
	"time"

	"github.com/Vedant1703/Sentinel/config"
)

// Result is the outcome of one rate-limit check.
type Result struct {
	Allowed bool
	// Limit is the rule's request quota.
	Limit int
	// Remaining is how many more requests would be allowed right now.
	Remaining int
	// ResetAfter is how long until the quota is fully available again.
	ResetAfter time.Duration
	// RetryAfter is how long a blocked caller should wait (0 if allowed).
	RetryAfter time.Duration
}

// Limiter checks and records one request for key under rule.
type Limiter interface {
	Allow(ctx context.Context, key string, rule config.Rule) (Result, error)
}
