// Package rules holds the live route → rule table and keeps it in sync across
// every Sentinel node.
//
// Rules from the config file are the base. Changes made through the admin API
// are stored as overrides in a Redis hash and announced on a Pub/Sub channel;
// every node reloads the hash when it hears the announcement (and every
// ResyncEvery, in case a message was missed). Lookups read an immutable
// snapshot through an atomic pointer, so the request path never takes a lock.
package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/config"
)

// Redis names used to share rules between nodes.
const (
	HashKey     = "sentinel:rules"
	Channel     = "sentinel:rules:updates"
	ResyncEvery = 30 * time.Second
)

// ErrNoStore is returned when a change cannot be persisted.
var ErrNoStore = errors.New("rule store unavailable")

// Snapshot is an immutable view of the rule table.
type Snapshot struct {
	Default  config.Rule
	Routes   map[string]config.Rule
	prefixes []string // longest first
}

func newSnapshot(def config.Rule, routes map[string]config.Rule) *Snapshot {
	prefixes := slices.Collect(maps.Keys(routes))
	slices.SortFunc(prefixes, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return &Snapshot{Default: def, Routes: routes, prefixes: prefixes}
}

// Match returns the route whose prefix best matches path, and its rule.
// Matching is by path segment: "/api" matches "/api" and "/api/users" but not
// "/apiary". Unmatched paths get config.DefaultRoute.
func (s *Snapshot) Match(path string) (string, config.Rule) {
	for _, p := range s.prefixes {
		if matches(path, p) {
			return p, s.Routes[p]
		}
	}
	return config.DefaultRoute, s.Default
}

func matches(path, prefix string) bool {
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return len(path) == len(prefix) || strings.HasSuffix(prefix, "/") || path[len(prefix)] == '/'
}

// storedRule is the JSON form kept in Redis.
type storedRule struct {
	Limit     int              `json:"limit"`
	WindowMS  int64            `json:"window_ms"`
	Algorithm config.Algorithm `json:"algorithm"`
}

// Store is safe for concurrent use.
type Store struct {
	baseDefault config.Rule
	baseRoutes  map[string]config.Rule
	client      redis.UniversalClient // nil: local only
	log         *slog.Logger

	mu        sync.Mutex // serialises reloads
	overrides map[string]config.Rule
	current   atomic.Pointer[Snapshot]
}

// New builds a Store from the config file's rules. client may be nil.
func New(def config.Rule, routes map[string]config.Rule, client redis.UniversalClient, log *slog.Logger) *Store {
	s := &Store{
		baseDefault: def,
		baseRoutes:  maps.Clone(routes),
		client:      client,
		log:         log,
		overrides:   map[string]config.Rule{},
	}
	s.rebuild()
	return s
}

// Snapshot returns the current rule table.
func (s *Store) Snapshot() *Snapshot { return s.current.Load() }

// Overridden reports whether route has an admin override.
func (s *Store) Overridden(route string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.overrides[route]
	return ok
}

func (s *Store) rebuild() {
	routes := maps.Clone(s.baseRoutes)
	if routes == nil {
		routes = map[string]config.Rule{}
	}
	def := s.baseDefault
	for route, rule := range s.overrides {
		if route == config.DefaultRoute {
			def = rule
		} else {
			routes[route] = rule
		}
	}
	s.current.Store(newSnapshot(def, routes))
}

// ValidateRoute checks a route name given to the admin API.
func ValidateRoute(route string) error {
	if route == config.DefaultRoute {
		return nil
	}
	if !strings.HasPrefix(route, "/") || len(route) > 256 {
		return fmt.Errorf("route must start with / and be at most 256 characters, or be %q", config.DefaultRoute)
	}
	return nil
}

// Set stores an override for route on every node.
func (s *Store) Set(ctx context.Context, route string, rule config.Rule) error {
	if err := ValidateRoute(route); err != nil {
		return err
	}
	rule = rule.WithDefaults()
	if err := rule.Validate(); err != nil {
		return err
	}
	if s.client != nil {
		data, _ := json.Marshal(storedRule{rule.Limit, rule.Window.Milliseconds(), rule.Algorithm})
		if err := s.client.HSet(ctx, HashKey, route, data).Err(); err != nil {
			return fmt.Errorf("%w: %w", ErrNoStore, err)
		}
		s.publish(ctx, route)
	}
	s.mu.Lock()
	s.overrides[route] = rule
	s.rebuild()
	s.mu.Unlock()
	return nil
}

// Delete removes route's override on every node. A route from the config
// file reverts to its file value; any other route stops being limited
// separately and falls under the default rule.
func (s *Store) Delete(ctx context.Context, route string) error {
	if s.client != nil {
		if err := s.client.HDel(ctx, HashKey, route).Err(); err != nil {
			return fmt.Errorf("%w: %w", ErrNoStore, err)
		}
		s.publish(ctx, route)
	}
	s.mu.Lock()
	delete(s.overrides, route)
	s.rebuild()
	s.mu.Unlock()
	return nil
}

func (s *Store) publish(ctx context.Context, route string) {
	if err := s.client.Publish(ctx, Channel, route).Err(); err != nil {
		// Other nodes still pick the change up at their next resync.
		s.log.Warn("publishing rule change failed", "route", route, "err", err)
	}
}

// Reload replaces all overrides with the contents of the Redis hash.
func (s *Store) Reload(ctx context.Context) error {
	if s.client == nil {
		return nil
	}
	raw, err := s.client.HGetAll(ctx, HashKey).Result()
	if err != nil {
		return err
	}
	overrides := make(map[string]config.Rule, len(raw))
	for route, data := range raw {
		var sr storedRule
		if err := json.Unmarshal([]byte(data), &sr); err != nil {
			s.log.Warn("skipping unreadable rule", "route", route, "err", err)
			continue
		}
		rule := config.Rule{Limit: sr.Limit, Window: time.Duration(sr.WindowMS) * time.Millisecond, Algorithm: sr.Algorithm}
		if err := rule.Validate(); err != nil || ValidateRoute(route) != nil {
			s.log.Warn("skipping invalid rule", "route", route, "err", err)
			continue
		}
		overrides[route] = rule
	}
	s.mu.Lock()
	s.overrides = overrides
	s.rebuild()
	s.mu.Unlock()
	return nil
}

// Watch keeps the store in sync until ctx is cancelled.
func (s *Store) Watch(ctx context.Context) {
	if s.client == nil {
		return
	}
	if err := s.Reload(ctx); err != nil {
		s.log.Warn("initial rule load failed; using config file rules", "err", err)
	}
	sub := s.client.Subscribe(ctx, Channel)
	defer sub.Close()
	msgs := sub.Channel()
	tick := time.NewTicker(ResyncEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-msgs:
			if !ok {
				return
			}
		case <-tick.C:
		}
		if err := s.Reload(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("rule reload failed", "err", err)
		}
	}
}
