// Package metrics exposes Sentinel's Prometheus metrics and the JSON summary
// the dashboard polls.
//
// Every per-route series is labelled with the matched rule name (e.g. "/login"
// or "default"), never the raw request path, so a client requesting millions
// of distinct URLs cannot create millions of series.
package metrics

import (
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Decision labels.
const (
	Allowed = "allowed"
	Blocked = "blocked"
)

// Layer labels: which part of Sentinel made the decision.
const (
	LayerBurst    = "burst"    // per-node burst limiter
	LayerGlobal   = "global"   // Redis
	LayerFallback = "fallback" // in-memory, because Redis was unavailable
	LayerFailOpen = "fail_open"
	LayerFailShut = "fail_closed"
)

// Metrics holds every collector. Create one per process with New.
type Metrics struct {
	registry  *prometheus.Registry
	requests  *prometheus.CounterVec
	errors    prometheus.Counter
	duration  *prometheus.HistogramVec
	breaker   prometheus.Gauge
	ruleSyncs prometheus.Counter

	totalAllowed atomic.Uint64
	totalBlocked atomic.Uint64
	totalErrors  atomic.Uint64
	routes       sync.Map // route -> *routeStat
}

type routeStat struct{ allowed, blocked atomic.Uint64 }

// New registers all collectors on a fresh registry.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sentinel_requests_total",
			Help: "Requests checked, by matched route, decision and deciding layer.",
		}, []string{"route", "decision", "layer"}),
		errors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "sentinel_redis_errors_total",
			Help: "Failed Redis rate-limit checks.",
		}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "sentinel_check_duration_seconds",
			Help:    "Time spent in a rate-limit check, by backend.",
			Buckets: []float64{.00005, .0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1},
		}, []string{"backend"}),
		breaker: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "sentinel_redis_breaker_state",
			Help: "Redis circuit breaker: 0 closed, 1 open, 2 half-open.",
		}),
		ruleSyncs: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "sentinel_rule_updates_total",
			Help: "Rule changes applied through the admin API on this node.",
		}),
	}
	m.registry.MustRegister(m.requests, m.errors, m.duration, m.breaker, m.ruleSyncs,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Observe records one decision.
func (m *Metrics) Observe(route, decision, layer string) {
	m.requests.WithLabelValues(route, decision, layer).Inc()
	v, _ := m.routes.LoadOrStore(route, &routeStat{})
	rs := v.(*routeStat)
	if decision == Allowed {
		m.totalAllowed.Add(1)
		rs.allowed.Add(1)
	} else {
		m.totalBlocked.Add(1)
		rs.blocked.Add(1)
	}
}

// RedisError records a failed Redis call.
func (m *Metrics) RedisError() {
	m.errors.Inc()
	m.totalErrors.Add(1)
}

// CheckDuration records how long a check took, in seconds.
func (m *Metrics) CheckDuration(backend string, seconds float64) {
	m.duration.WithLabelValues(backend).Observe(seconds)
}

// BreakerState records the circuit breaker state.
func (m *Metrics) BreakerState(state int) { m.breaker.Set(float64(state)) }

// RuleUpdated counts an admin rule change.
func (m *Metrics) RuleUpdated() { m.ruleSyncs.Inc() }

// Handler serves the Prometheus exposition format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{Registry: m.registry})
}

// RouteStat is one route's counters in the JSON summary.
type RouteStat struct {
	Allowed uint64 `json:"allowed"`
	Blocked uint64 `json:"blocked"`
}

// Summary is one node's counters, or the sum over a cluster.
type Summary struct {
	Node         string               `json:"node,omitempty"`
	Allowed      uint64               `json:"allowed_requests"`
	Blocked      uint64               `json:"blocked_requests"`
	Errors       uint64               `json:"redis_errors"`
	BreakerState string               `json:"breaker_state,omitempty"`
	Routes       map[string]RouteStat `json:"route_metrics,omitempty"`
}

// Add merges o's counters into s.
func (s *Summary) Add(o Summary) {
	s.Allowed += o.Allowed
	s.Blocked += o.Blocked
	s.Errors += o.Errors
	if s.Routes == nil {
		s.Routes = map[string]RouteStat{}
	}
	for route, rs := range o.Routes {
		cur := s.Routes[route]
		cur.Allowed += rs.Allowed
		cur.Blocked += rs.Blocked
		s.Routes[route] = cur
	}
}

// Summary returns this node's counters.
func (m *Metrics) Summary() Summary {
	s := Summary{
		Allowed: m.totalAllowed.Load(),
		Blocked: m.totalBlocked.Load(),
		Errors:  m.totalErrors.Load(),
		Routes:  map[string]RouteStat{},
	}
	m.routes.Range(func(k, v any) bool {
		rs := v.(*routeStat)
		s.Routes[k.(string)] = RouteStat{rs.allowed.Load(), rs.blocked.Load()}
		return true
	})
	return s
}
