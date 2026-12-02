// Package admin serves the rule-management API.
//
//	GET    /api/config              list every rule (public, read-only)
//	POST   /api/config              create or replace a rule (token required)
//	DELETE /api/config?path=/route  remove an override (token required)
//
// Writes need "Authorization: Bearer <ADMIN_TOKEN>". If no token is
// configured, writes are disabled.
package admin

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Vedant1703/Sentinel/config"
	"github.com/Vedant1703/Sentinel/metrics"
	"github.com/Vedant1703/Sentinel/rules"
)

const maxBody = 4 << 10

// RuleJSON is a rule as the API reads and writes it.
type RuleJSON struct {
	Path       string           `json:"path"`
	Limit      int              `json:"limit"`
	Window     float64          `json:"window,omitempty"`    // seconds
	WindowMS   int64            `json:"window_ms,omitempty"` // takes precedence over window
	Algorithm  config.Algorithm `json:"algorithm,omitempty"`
	Overridden bool             `json:"overridden"`
}

// Handler serves /api/config.
type Handler struct {
	Rules   *rules.Store
	Token   string
	Metrics *metrics.Metrics
	Log     *slog.Logger
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.list(w)
	case http.MethodPost:
		if h.authorize(w, r) {
			h.set(w, r)
		}
	case http.MethodDelete:
		if h.authorize(w, r) {
			h.delete(w, r)
		}
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) bool {
	if h.Token == "" {
		writeError(w, http.StatusForbidden, "rule changes are disabled: set ADMIN_TOKEN to enable them")
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	// Compare hashes so the comparison time does not leak the token length.
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(h.Token))
	if !ok || subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sentinel"`)
		writeError(w, http.StatusUnauthorized, "missing or invalid admin token")
		return false
	}
	return true
}

func (h *Handler) list(w http.ResponseWriter) {
	snap := h.Rules.Snapshot()
	out := []RuleJSON{toJSON(config.DefaultRoute, snap.Default, h.Rules.Overridden(config.DefaultRoute))}
	routes := make([]string, 0, len(snap.Routes))
	for route := range snap.Routes {
		routes = append(routes, route)
	}
	slices.Sort(routes)
	for _, route := range routes {
		out = append(out, toJSON(route, snap.Routes[route], h.Rules.Overridden(route)))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) set(w http.ResponseWriter, r *http.Request) {
	var req RuleJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	window := time.Duration(req.Window * float64(time.Second))
	if req.WindowMS > 0 {
		window = time.Duration(req.WindowMS) * time.Millisecond
	}
	rule := config.Rule{Limit: req.Limit, Window: window, Algorithm: req.Algorithm}.WithDefaults()
	if err := h.Rules.Set(r.Context(), req.Path, rule); err != nil {
		if errors.Is(err, rules.ErrNoStore) {
			h.Log.Error("saving rule failed", "err", err)
			writeError(w, http.StatusServiceUnavailable, "could not save rule: store unavailable")
			return
		}
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	h.Metrics.RuleUpdated()
	h.Log.Info("rule updated", "route", req.Path, "limit", rule.Limit, "window", rule.Window, "algorithm", rule.Algorithm)
	writeJSON(w, http.StatusOK, toJSON(req.Path, rule, true))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	route := r.URL.Query().Get("path")
	if err := rules.ValidateRoute(route); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := h.Rules.Delete(r.Context(), route); err != nil {
		h.Log.Error("deleting rule failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "could not delete rule: store unavailable")
		return
	}
	h.Metrics.RuleUpdated()
	h.Log.Info("rule override removed", "route", route)
	w.WriteHeader(http.StatusNoContent)
}

func toJSON(route string, r config.Rule, overridden bool) RuleJSON {
	return RuleJSON{
		Path:       route,
		Limit:      r.Limit,
		Window:     r.Window.Seconds(),
		WindowMS:   r.Window.Milliseconds(),
		Algorithm:  r.Algorithm,
		Overridden: overridden,
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
