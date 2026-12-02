package app

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Vedant1703/Sentinel/metrics"
)

// Each node publishes its counters to Redis every statsEvery; entries expire
// after statsTTL so stopped nodes drop out of the cluster view.
const (
	statsEvery  = time.Second
	statsTTL    = 5 * time.Second
	statsPrefix = "sentinel:node:"
)

// ClusterStats is the body of GET /api/stats.
type ClusterStats struct {
	metrics.Summary
	// Nodes is every live node's own counters, this node included.
	Nodes []metrics.Summary `json:"nodes"`
	// Scope is "cluster" when the totals cover every node, or "node" when
	// Redis is unavailable and only this node's counters are shown.
	Scope string `json:"scope"`
}

func (a *App) localSummary() metrics.Summary {
	s := a.metrics.Summary()
	s.Node = a.node
	s.BreakerState = a.breaker.State().String()
	return s
}

// reportStats publishes this node's counters until ctx is cancelled.
func (a *App) reportStats(ctx context.Context) {
	if a.client == nil {
		return
	}
	t := time.NewTicker(statsEvery)
	defer t.Stop()
	for {
		a.publishStats(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) publishStats(ctx context.Context) {
	data, _ := json.Marshal(a.localSummary())
	cctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = a.client.Set(cctx, statsPrefix+a.node, data, statsTTL).Err()
}

func (a *App) clusterStats(ctx context.Context) ClusterStats {
	self := a.localSummary()
	out := ClusterStats{Scope: "node", Nodes: []metrics.Summary{self}}
	out.Summary = self
	if a.client == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	iter := a.client.Scan(ctx, 0, statsPrefix+"*", 100).Iterator()
	keys := slices.Collect(iter.Vals(ctx))
	if iter.Err() != nil {
		return out
	}
	vals := []any{}
	if len(keys) > 0 {
		var err error
		if vals, err = a.client.MGet(ctx, keys...).Result(); err != nil {
			return out
		}
	}
	nodes := []metrics.Summary{self}
	for i, v := range vals {
		str, ok := v.(string)
		if !ok || strings.TrimPrefix(keys[i], statsPrefix) == a.node {
			continue // expired, or ourselves (use live counters instead)
		}
		var s metrics.Summary
		if json.Unmarshal([]byte(str), &s) == nil {
			nodes = append(nodes, s)
		}
	}
	slices.SortFunc(nodes, func(x, y metrics.Summary) int { return strings.Compare(x.Node, y.Node) })

	total := metrics.Summary{BreakerState: self.BreakerState, Node: a.node}
	for _, n := range nodes {
		total.Add(n)
	}
	return ClusterStats{Summary: total, Nodes: nodes, Scope: "cluster"}
}

func (a *App) statsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a.clusterStats(r.Context()))
}
