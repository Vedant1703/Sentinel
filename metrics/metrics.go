package metrics

import (
	"sync"
	"sync/atomic"
)

var Allowed uint64
var Blocked uint64
var Errors uint64

var (
	mu           sync.RWMutex
	routeAllowed = make(map[string]*uint64)
	routeBlocked = make(map[string]*uint64)
)

func IncAllowed() {
	atomic.AddUint64(&Allowed, 1)
}

func IncBlocked() {
	atomic.AddUint64(&Blocked, 1)
}

func IncErrors() {
	atomic.AddUint64(&Errors, 1)
}

func getCounter(m map[string]*uint64, key string) *uint64 {
	mu.RLock()
	val, ok := m[key]
	mu.RUnlock()
	if ok {
		return val
	}

	mu.Lock()
	defer mu.Unlock()
	val, ok = m[key]
	if !ok {
		var n uint64
		m[key] = &n
		val = &n
	}
	return val
}

func IncRouteAllowed(route string) {
	counter := getCounter(routeAllowed, route)
	atomic.AddUint64(counter, 1)
}

func IncRouteBlocked(route string) {
	counter := getCounter(routeBlocked, route)
	atomic.AddUint64(counter, 1)
}

func GetRouteMetrics() (map[string]uint64, map[string]uint64) {
	mu.RLock()
	defer mu.RUnlock()

	allowed := make(map[string]uint64)
	for k, v := range routeAllowed {
		allowed[k] = atomic.LoadUint64(v)
	}

	blocked := make(map[string]uint64)
	for k, v := range routeBlocked {
		blocked[k] = atomic.LoadUint64(v)
	}

	return allowed, blocked
}
