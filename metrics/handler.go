package metrics

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
)

type RouteStat struct {
	Allowed uint64 `json:"allowed"`
	Blocked uint64 `json:"blocked"`
}

type Response struct {
	Allowed      uint64               `json:"allowed_requests"`
	Blocked      uint64               `json:"blocked_requests"`
	Errors       uint64               `json:"redis_errors"`
	RouteMetrics map[string]RouteStat `json:"route_metrics"`
}

func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		allowed := atomic.LoadUint64(&Allowed)
		blocked := atomic.LoadUint64(&Blocked)
		errors := atomic.LoadUint64(&Errors)
		routeAllowed, routeBlocked := GetRouteMetrics()

		accept := r.Header.Get("Accept")
		usePrometheus := r.URL.Query().Get("format") == "prometheus" ||
			strings.Contains(accept, "text/plain") ||
			strings.Contains(accept, "openmetrics")

		if usePrometheus {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			
			fmt.Fprintf(w, "# HELP sentinel_allowed_requests_total Total number of allowed requests\n")
			fmt.Fprintf(w, "# TYPE sentinel_allowed_requests_total counter\n")
			fmt.Fprintf(w, "sentinel_allowed_requests_total %d\n\n", allowed)

			fmt.Fprintf(w, "# HELP sentinel_blocked_requests_total Total number of blocked requests\n")
			fmt.Fprintf(w, "# TYPE sentinel_blocked_requests_total counter\n")
			fmt.Fprintf(w, "sentinel_blocked_requests_total %d\n\n", blocked)

			fmt.Fprintf(w, "# HELP sentinel_errors_total Total number of rate limiter errors\n")
			fmt.Fprintf(w, "# TYPE sentinel_errors_total counter\n")
			fmt.Fprintf(w, "sentinel_errors_total %d\n\n", errors)

			if len(routeAllowed) > 0 {
				fmt.Fprintf(w, "# HELP sentinel_route_allowed_requests_total Total allowed requests per route\n")
				fmt.Fprintf(w, "# TYPE sentinel_route_allowed_requests_total counter\n")
				for route, val := range routeAllowed {
					fmt.Fprintf(w, "sentinel_route_allowed_requests_total{route=%q} %d\n", route, val)
				}
				fmt.Fprintf(w, "\n")
			}

			if len(routeBlocked) > 0 {
				fmt.Fprintf(w, "# HELP sentinel_route_blocked_requests_total Total blocked requests per route\n")
				fmt.Fprintf(w, "# TYPE sentinel_route_blocked_requests_total counter\n")
				for route, val := range routeBlocked {
					fmt.Fprintf(w, "sentinel_route_blocked_requests_total{route=%q} %d\n", route, val)
				}
				fmt.Fprintf(w, "\n")
			}
			return
		}

		// Fallback to JSON for Next.js dashboard
		w.Header().Set("Content-Type", "application/json")
		
		routeStats := make(map[string]RouteStat)
		// Merge allowed
		for r, v := range routeAllowed {
			stat := routeStats[r]
			stat.Allowed = v
			routeStats[r] = stat
		}
		// Merge blocked
		for r, v := range routeBlocked {
			stat := routeStats[r]
			stat.Blocked = v
			routeStats[r] = stat
		}

		resp := Response{
			Allowed:      allowed,
			Blocked:      blocked,
			Errors:       errors,
			RouteMetrics: routeStats,
		}
		json.NewEncoder(w).Encode(resp)
	}
}
