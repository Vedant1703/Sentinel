package rules_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/internal/redistest"
	"github.com/Vedant1703/Sentinel/rules"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	def   = config.Rule{Limit: 100, Window: time.Minute, Algorithm: config.SlidingWindow}
	base  = map[string]config.Rule{
		"/api":       {Limit: 10, Window: time.Minute, Algorithm: config.FixedWindow},
		"/api/admin": {Limit: 2, Window: time.Minute, Algorithm: config.FixedWindow},
		"/static/":   {Limit: 1000, Window: time.Minute, Algorithm: config.TokenBucket},
	}
)

func TestMatch(t *testing.T) {
	s := rules.New(def, base, nil, quiet)
	cases := map[string]string{
		"/api":             "/api",
		"/api/users":       "/api",
		"/api/admin":       "/api/admin",
		"/api/admin/users": "/api/admin",
		"/apiary":          config.DefaultRoute, // not a path-segment match
		"/static/app.js":   "/static/",
		"/":                config.DefaultRoute,
		"/other":           config.DefaultRoute,
	}
	for path, want := range cases {
		if got, _ := s.Snapshot().Match(path); got != want {
			t.Errorf("Match(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestSetValidates(t *testing.T) {
	s := rules.New(def, base, nil, quiet)
	ctx := context.Background()
	bad := []struct {
		route string
		rule  config.Rule
	}{
		{"no-slash", config.Rule{Limit: 1, Window: time.Second}},
		{"/x", config.Rule{Limit: 0, Window: time.Second}},
		{"/x", config.Rule{Limit: 1, Window: 0}},
	}
	for _, b := range bad {
		if err := s.Set(ctx, b.route, b.rule); err == nil {
			t.Errorf("Set(%q, %+v) accepted", b.route, b.rule)
		}
	}
}

func TestOverrideAndRevert(t *testing.T) {
	s := rules.New(def, base, nil, quiet)
	ctx := context.Background()
	if err := s.Set(ctx, "/api", config.Rule{Limit: 1, Window: time.Second}); err != nil {
		t.Fatal(err)
	}
	if _, r := s.Snapshot().Match("/api/x"); r.Limit != 1 || r.Algorithm != config.SlidingWindow {
		t.Fatalf("override not applied: %+v", r)
	}
	if err := s.Set(ctx, config.DefaultRoute, config.Rule{Limit: 3, Window: time.Second}); err != nil {
		t.Fatal(err)
	}
	if _, r := s.Snapshot().Match("/nothing"); r.Limit != 3 {
		t.Fatalf("default override not applied: %+v", r)
	}
	if err := s.Delete(ctx, "/api"); err != nil {
		t.Fatal(err)
	}
	if _, r := s.Snapshot().Match("/api/x"); r.Limit != 10 {
		t.Fatalf("delete did not revert to the file rule: %+v", r)
	}
}

// A change made on one node reaches another through Redis Pub/Sub.
func TestPropagatesAcrossNodes(t *testing.T) {
	f := redistest.NewFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nodeA := rules.New(def, base, f.Client, quiet)
	nodeB := rules.New(def, base, f.Client, quiet)
	go nodeB.Watch(ctx)
	waitFor(t, func() bool { return f.PubSubNumSub(rules.Channel)[rules.Channel] == 1 })

	if err := nodeA.Set(ctx, "/new", config.Rule{Limit: 42, Window: time.Second}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		route, r := nodeB.Snapshot().Match("/new/thing")
		return route == "/new" && r.Limit == 42
	})

	if err := nodeA.Delete(ctx, "/new"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { route, _ := nodeB.Snapshot().Match("/new"); return route == config.DefaultRoute })

	// A node that starts later loads existing overrides.
	_ = nodeA.Set(ctx, "/late", config.Rule{Limit: 5, Window: time.Second})
	nodeC := rules.New(def, base, f.Client, quiet)
	if err := nodeC.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if route, _ := nodeC.Snapshot().Match("/late"); route != "/late" {
		t.Fatal("late node did not load overrides")
	}
}

func TestReloadSkipsCorruptEntries(t *testing.T) {
	f := redistest.NewFake(t)
	f.HSet(rules.HashKey, "/bad-json", "{")
	f.HSet(rules.HashKey, "/zero", `{"limit":0,"window_ms":1000,"algorithm":"fixed_window"}`)
	f.HSet(rules.HashKey, "/good", `{"limit":9,"window_ms":1000,"algorithm":"fixed_window"}`)
	s := rules.New(def, nil, f.Client, quiet)
	if err := s.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.Snapshot().Routes) != 1 {
		t.Fatalf("routes = %v, want only /good", s.Snapshot().Routes)
	}
}

func TestSetFailsWhenRedisDown(t *testing.T) {
	f := redistest.NewFake(t)
	s := rules.New(def, base, f.Client, quiet)
	f.Close()
	if err := s.Set(context.Background(), "/x", config.Rule{Limit: 1, Window: time.Second}); err == nil {
		t.Fatal("Set succeeded with Redis down")
	}
	if route, _ := s.Snapshot().Match("/x"); route != config.DefaultRoute {
		t.Fatal("a rule that was not saved was applied locally")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 2s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
