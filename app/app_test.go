package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/app"
	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/internal/redistest"
	"github.com/Vedant1703/Sentinel/metrics"
)

const token = "test-token"

func testConfig() config.Config {
	cfg := config.Defaults()
	cfg.AdminToken = token
	cfg.Burst.Enabled = false
	cfg.TrustedProxies = []string{"10.0.0.0/8"}
	cfg.Routes = map[string]config.Rule{
		"/login":  {Limit: 3, Window: time.Minute, Algorithm: config.FixedWindow},
		"/search": {Limit: 5, Window: time.Minute, Algorithm: config.SlidingWindow},
	}
	cfg.Default = config.Rule{Limit: 1000, Window: time.Minute, Algorithm: config.TokenBucket}
	return cfg
}

func newApp(t testing.TB, cfg config.Config, client redis.UniversalClient) *app.App {
	t.Helper()
	a, err := app.New(cfg, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

type reqOpt func(*http.Request)

func from(addr string) reqOpt { return func(r *http.Request) { r.RemoteAddr = addr } }
func header(k, v string) reqOpt {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

func do(h http.Handler, method, path, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.1:5000"
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func countAllowed(h http.Handler, path string, n int, opts ...reqOpt) int {
	ok := 0
	for range n {
		if do(h, "GET", path, "", opts...).Code == http.StatusOK {
			ok++
		}
	}
	return ok
}

func TestLimitHeadersAnd429(t *testing.T) {
	h := newApp(t, testConfig(), redistest.NewFake(t).Client).Handler()
	for i := 2; i >= 0; i-- {
		w := do(h, "GET", "/login", "")
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: code %d", 3-i, w.Code)
		}
		if got := w.Header().Get("RateLimit-Remaining"); got != fmt.Sprint(i) {
			t.Fatalf("RateLimit-Remaining = %q, want %d", got, i)
		}
		if w.Header().Get("RateLimit-Policy") != "3;w=60" {
			t.Fatalf("RateLimit-Policy = %q", w.Header().Get("RateLimit-Policy"))
		}
	}
	w := do(h, "GET", "/login", "")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("code=%d Retry-After=%q", w.Code, w.Header().Get("Retry-After"))
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["error"] != "rate limit exceeded" {
		t.Fatalf("body = %s", w.Body)
	}
}

// Regression: identified users used to share one counter across all routes.
func TestRoutesHaveSeparateQuotas(t *testing.T) {
	h := newApp(t, testConfig(), redistest.NewFake(t).Client).Handler()
	user := []reqOpt{from("10.0.0.1:1"), header("X-User-ID", "alice")}
	if n := countAllowed(h, "/login", 10, user...); n != 3 {
		t.Fatalf("/login allowed %d, want 3", n)
	}
	if n := countAllowed(h, "/search", 10, user...); n != 5 {
		t.Fatalf("/search allowed %d after /login was exhausted, want 5", n)
	}
	bob := []reqOpt{from("10.0.0.1:1"), header("X-User-ID", "bob")}
	if n := countAllowed(h, "/login", 10, bob...); n != 3 {
		t.Fatalf("bob allowed %d, want his own 3", n)
	}
}

// Regression: a direct client could bypass limits by sending a new
// X-User-ID (or X-Forwarded-For) on every request.
func TestSpoofedHeadersDoNotBypass(t *testing.T) {
	h := newApp(t, testConfig(), redistest.NewFake(t).Client).Handler()
	allowed := 0
	for i := range 20 {
		w := do(h, "GET", "/login", "", header("X-User-ID", fmt.Sprint("fake-", i)), header("X-Forwarded-For", fmt.Sprintf("1.1.1.%d", i)))
		if w.Code == http.StatusOK {
			allowed++
		}
	}
	if allowed != 3 {
		t.Fatalf("spoofing client got %d requests through, want 3", allowed)
	}
}

// Regression: metrics were keyed by raw path, so random URLs grew memory
// without bound.
func TestMetricsCardinalityIsBounded(t *testing.T) {
	h := newApp(t, testConfig(), redistest.NewFake(t).Client).Handler()
	for i := range 500 {
		do(h, "GET", fmt.Sprintf("/random/%d", i), "")
	}
	var s metrics.Summary
	_ = json.Unmarshal(do(h, "GET", "/api/stats", "").Body.Bytes(), &s)
	if len(s.Routes) != 1 || s.Routes[config.DefaultRoute].Allowed != 500 {
		t.Fatalf("route metrics = %v, want only default with 500", s.Routes)
	}
	prom := do(h, "GET", "/metrics", "").Body.String()
	if strings.Contains(prom, "/random/") || !strings.Contains(prom, `sentinel_requests_total{decision="allowed",layer="global",route="default"} 500`) {
		t.Fatalf("unexpected prometheus output:\n%s", prom)
	}
}

// Two nodes sharing one Redis enforce one global quota.
func TestGlobalLimitAcrossNodes(t *testing.T) {
	f := redistest.NewFake(t)
	a := newApp(t, testConfig(), f.Client).Handler()
	b := newApp(t, testConfig(), f.Client).Handler()
	allowed := 0
	for i := range 10 {
		h := a
		if i%2 == 1 {
			h = b
		}
		if do(h, "GET", "/search", "").Code == http.StatusOK {
			allowed++
		}
	}
	if allowed != 5 {
		t.Fatalf("two nodes allowed %d, want the global 5", allowed)
	}
}

func TestAdminAPI(t *testing.T) {
	f := redistest.NewFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nodeA, nodeB := newApp(t, testConfig(), f.Client), newApp(t, testConfig(), f.Client)
	go nodeB.Run(ctx)
	a, b := nodeA.Handler(), nodeB.Handler()
	auth := header("Authorization", "Bearer "+token)

	if w := do(a, "POST", "/api/config", `{"path":"/x","limit":1,"window":1}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := do(a, "POST", "/api/config", `{"path":"/x","limit":1,"window":1}`, header("Authorization", "Bearer wrong")); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", w.Code)
	}
	for _, body := range []string{
		`{"path":"/x","limit":0,"window":60}`,
		`{"path":"/x","limit":5,"window":0}`,
		`{"path":"x","limit":5,"window":60}`,
		`{"path":"/x","limit":5,"window":60,"algorithm":"magic"}`,
	} {
		if w := do(a, "POST", "/api/config", body, auth); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: code %d, want 422", body, w.Code)
		}
	}
	if w := do(a, "POST", "/api/config", `{"path":"/x","limit":1,"surprise":true}`, auth); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", w.Code)
	}

	w := do(a, "POST", "/api/config", `{"path":"/search","limit":2,"window":60,"algorithm":"fixed_window"}`, auth)
	if w.Code != http.StatusOK {
		t.Fatalf("valid update: %d %s", w.Code, w.Body)
	}
	if n := countAllowed(a, "/search", 5); n != 2 {
		t.Fatalf("node A allowed %d after update, want 2", n)
	}
	// Node B hears about it over Pub/Sub.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, r := nodeB.Rules().Snapshot().Match("/search"); r.Limit == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("node B never received the update")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := countAllowed(b, "/search", 5, from("203.0.113.99:1")); n != 2 {
		t.Fatalf("node B allowed %d for a new client, want 2", n)
	}

	var list []map[string]any
	_ = json.Unmarshal(do(a, "GET", "/api/config", "").Body.Bytes(), &list)
	if len(list) != 3 || list[0]["path"] != "default" {
		t.Fatalf("list = %v", list)
	}

	if w := do(a, "DELETE", "/api/config?path=/search", "", auth); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, r := nodeA.Rules().Snapshot().Match("/search"); r.Limit != 5 {
		t.Fatalf("delete did not revert: %+v", r)
	}
}

func TestAdminWritesDisabledWithoutToken(t *testing.T) {
	cfg := testConfig()
	cfg.AdminToken = ""
	h := newApp(t, cfg, redistest.NewFake(t).Client).Handler()
	if w := do(h, "POST", "/api/config", `{"path":"/x","limit":1,"window":1}`, header("Authorization", "Bearer ")); w.Code != http.StatusForbidden {
		t.Fatalf("code %d, want 403", w.Code)
	}
}

func TestFailureModes(t *testing.T) {
	for _, tc := range []struct {
		mode        config.FailureMode
		wantAllowed int
	}{
		{config.FailOpen, 10},
		{config.FailClosed, 0},
		{config.FailLocal, 3}, // same rule, enforced in memory
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			f := redistest.NewFake(t)
			cfg := testConfig()
			cfg.FailureMode = tc.mode
			a := newApp(t, cfg, f.Client)
			f.Close()
			if n := countAllowed(a.Handler(), "/login", 10); n != tc.wantAllowed {
				t.Fatalf("allowed %d, want %d", n, tc.wantAllowed)
			}
			var s metrics.Summary
			_ = json.Unmarshal(do(a.Handler(), "GET", "/api/stats", "").Body.Bytes(), &s)
			// The circuit breaker opens after 5 failures, so later requests
			// skip Redis entirely.
			if s.Errors != 5 || s.BreakerState != "open" {
				t.Fatalf("errors=%d breaker=%s, want 5 and open", s.Errors, s.BreakerState)
			}
		})
	}
}

func TestNoRedisUsesFailureMode(t *testing.T) {
	h := newApp(t, testConfig(), nil).Handler()
	if n := countAllowed(h, "/login", 10); n != 3 {
		t.Fatalf("allowed %d, want 3 from the local limiter", n)
	}
}

func TestBurstLayer(t *testing.T) {
	cfg := testConfig()
	cfg.Burst = config.Burst{Enabled: true, Capacity: 4, Rate: 0.001}
	h := newApp(t, cfg, redistest.NewFake(t).Client).Handler()
	if n := countAllowed(h, "/search", 3) + countAllowed(h, "/other", 3); n != 4 {
		t.Fatalf("allowed %d, want 4 (burst is per client across routes)", n)
	}
	prom := do(h, "GET", "/metrics", "").Body.String()
	if !strings.Contains(prom, `layer="burst"`) {
		t.Fatal("burst blocks not recorded")
	}
}

func TestReverseProxy(t *testing.T) {
	var gotXFF, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFF, gotPath = r.Header.Get("X-Forwarded-For"), r.URL.Path
		_, _ = io.WriteString(w, "from upstream")
	}))
	defer upstream.Close()
	cfg := testConfig()
	cfg.UpstreamURL = upstream.URL
	h := newApp(t, cfg, redistest.NewFake(t).Client).Handler()
	w := do(h, "GET", "/search/q", "")
	if w.Body.String() != "from upstream" || gotPath != "/search/q" || gotXFF != "203.0.113.1" {
		t.Fatalf("body=%q path=%q xff=%q", w.Body, gotPath, gotXFF)
	}
	if w.Header().Get("RateLimit-Limit") != "5" {
		t.Fatal("rate-limit headers missing on proxied response")
	}

	cfg.UpstreamURL = "not a url"
	if _, err := app.New(cfg, nil, slog.Default()); err == nil {
		t.Fatal("invalid upstream accepted")
	}
}

func TestHealth(t *testing.T) {
	f := redistest.NewFake(t)
	cfg := testConfig()
	cfg.FailureMode = config.FailClosed
	h := newApp(t, cfg, f.Client).Handler()
	if w := do(h, "GET", "/healthz", ""); w.Code != http.StatusOK {
		t.Fatalf("healthz %d", w.Code)
	}
	if w := do(h, "GET", "/readyz", ""); w.Code != http.StatusOK {
		t.Fatalf("readyz %d", w.Code)
	}
	f.Close()
	if w := do(h, "GET", "/readyz", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with redis down in closed mode: %d", w.Code)
	}
}

func BenchmarkRequest(b *testing.B) {
	cfg := testConfig()
	cfg.Default.Limit = 1 << 30
	h := newApp(b, cfg, redistest.Real(b)).Handler()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			do(h, "GET", "/bench", "")
		}
	})
}

// /api/stats on any node reports totals for the whole cluster.
func TestClusterStats(t *testing.T) {
	f := redistest.NewFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nodeA, nodeB := newApp(t, testConfig(), f.Client), newApp(t, testConfig(), f.Client)
	nodeA.SetNodeName("node-a")
	nodeB.SetNodeName("node-b")
	countAllowed(nodeA.Handler(), "/login", 2)
	countAllowed(nodeB.Handler(), "/login", 5) // 1 allowed, 4 blocked: the quota is shared
	go nodeB.Run(ctx)

	deadline := time.Now().Add(3 * time.Second)
	var s app.ClusterStats
	for {
		_ = json.Unmarshal(do(nodeA.Handler(), "GET", "/api/stats", "").Body.Bytes(), &s)
		if len(s.Nodes) == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s.Scope != "cluster" || len(s.Nodes) != 2 || s.Nodes[0].Node != "node-a" || s.Nodes[1].Node != "node-b" {
		t.Fatalf("stats = %+v", s)
	}
	if s.Allowed != 3 || s.Blocked != 4 || s.Routes["/login"].Blocked != 4 {
		t.Fatalf("totals allowed=%d blocked=%d routes=%v, want 3, 4", s.Allowed, s.Blocked, s.Routes)
	}
}

func TestStatsWithoutRedis(t *testing.T) {
	h := newApp(t, testConfig(), nil).Handler()
	var s app.ClusterStats
	_ = json.Unmarshal(do(h, "GET", "/api/stats", "").Body.Bytes(), &s)
	if s.Scope != "node" || len(s.Nodes) != 1 {
		t.Fatalf("stats = %+v", s)
	}
}
