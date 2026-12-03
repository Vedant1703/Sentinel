# 🛡️ Sentinel: Distributed Rate Limiter

[![CI](https://github.com/Vedant1703/Sentinel/actions/workflows/ci.yml/badge.svg)](https://github.com/Vedant1703/Sentinel/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go)
![Redis](https://img.shields.io/badge/Redis-Lua-DC382D?logo=redis)

![Sentinel dashboard](image.png)

Sentinel is a rate limiter that runs as a fleet of stateless Go nodes sharing their counters in Redis. However many nodes sit behind your load balancer, a client gets one global quota. It can run as a reverse proxy in front of any HTTP service. Rules can be changed at runtime and reach every node within milliseconds.

**Highlights**

- **Three algorithms**, chosen per route: fixed window, sliding-window counter and token bucket. Each runs as one atomic Lua script on Redis' own clock.
- **Two layers**: a sharded in-memory token bucket (31 ns per check, zero allocations) absorbs bursts before they reach Redis.
- **Keeps working when Redis fails**: a circuit breaker plus a configurable failure mode (`local`, `open` or `closed`). When Redis goes down, nodes keep enforcing limits in memory, and check latency drops from the 50 ms timeout to about 1 ms.
- **Live configuration**: an authenticated admin API stores rules in Redis and pushes them to every node over Pub/Sub.
- **Observability**: Prometheus metrics with latency histograms, a provisioned Grafana dashboard and a Next.js dashboard showing cluster totals.
- **Tested**: race-detector-clean tests with 82% statement coverage, run against both miniredis and a real Redis; a k6 load test; CI on every push.

---

## Measured performance

All numbers come from an Apple M3 laptop (8 cores) with Redis 8.4, reproducible with `make bench` and `make loadtest`. The load test runs k6, nginx, all three Sentinel nodes and Redis on that **same laptop** (Docker Desktop), so treat them as lower bounds.

| Benchmark | Result |
| --- | --- |
| Cluster throughput (k6 → nginx → 3 nodes → Redis, burst layer **off**, so every request runs a Lua script) | **34,400 req/s**, 0 errors in 1.55M requests |
| End-to-end latency at that load (includes nginx and k6) | p50 3.2 ms · p95 11.3 ms · **p99 20.1 ms** |
| Redis check latency inside Sentinel (Prometheus histogram, same run) | p50 0.6 ms · p99 6.2 ms |
| In-memory burst limiter, 10k clients, 8 goroutines (`BenchmarkAllow`) | **31 ns/op, 0 allocs** (previous sliding-log version: 368 ns/op, 1 alloc, so ~12× faster) |
| Redis limiter, one process, 8 goroutines (`BenchmarkAllow`) | ~19–21 µs/op (≈50k checks/s per process) |
| Redis outage, per request (breaker open, `local` mode) | 53 ms → **~1 ms** |

---

## Architecture

```mermaid
graph LR
    C([Clients]) --> LB[nginx<br/>trusted proxy]
    LB --> N1[Sentinel node 1]
    LB --> N2[Sentinel node 2]
    LB --> N3[Sentinel node 3]
    N1 & N2 & N3 -->|Lua scripts| R[(Redis)]
    R -. Pub/Sub rule updates .-> N1 & N2 & N3
    N1 & N2 & N3 -->|allowed requests| U[Your service]
    P[Prometheus] -->|/metrics| N1 & N2 & N3
    G[Grafana] --> P
```

Every request goes through this path:

```mermaid
graph TD
    A[Request] --> K[Identify client<br/>IP, or user ID from a trusted proxy]
    K --> M[Match rule<br/>longest path-segment prefix]
    M --> B{Burst layer<br/>in-memory, per node}
    B -- over --> X[429 + Retry-After]
    B -- ok --> CB{Circuit breaker<br/>closed?}
    CB -- yes --> RL{Redis Lua script<br/>global quota}
    RL -- over --> X
    RL -- ok --> F[Forward + RateLimit-* headers]
    RL -- error/timeout --> FM
    CB -- open --> FM{Failure mode}
    FM -- local --> L{In-memory rule} --> F
    FM -- open --> F
    FM -- closed --> E[503]
```

| Package | Responsibility |
| --- | --- |
| [`limiter/redis`](limiter/redis) | Global limits: three Lua scripts using Redis `TIME`, so all nodes share one clock |
| [`limiter/local`](limiter/local) | In-memory token bucket split across 64 shards (one lock each); burst layer and Redis fallback |
| [`limiter/breaker`](limiter/breaker) | Circuit breaker (closed → open → half-open) |
| [`rules`](rules) | Rule table on an atomic, immutable snapshot (lock-free reads) plus Redis/Pub/Sub sync |
| [`middleware`](middleware) | Client identification, CORS, the two-layer limiter and `RateLimit-*` headers |
| [`admin`](admin) | Authenticated rule API |
| [`app`](app) | Wiring: routes, reverse proxy, health checks, cluster stats |

---

## Algorithms and tradeoffs

| | Fixed window | Sliding-window counter | Token bucket |
| --- | --- | --- | --- |
| State per client | 1 integer | 3 hash fields | 2 hash fields |
| Redis commands per check | 3–4 | 4 | 4 |
| Boundary bursts | **Up to 2× the limit** | Smoothed | Up to the bucket size, by design |
| Best for | Login attempts, simple quotas | General API limits (default) | Bursty clients with a steady average |

The boundary problem is checked by a test, not just stated. In [`TestSlidingWindowSmoothsBoundary`](limiter/redis/limiter_test.go), with a limit of 10 per 10 s, a client that bursts just before and just after a window boundary gets **19** requests through a fixed window but only **9** through the sliding window.

The sliding window is an approximation (the one Cloudflare uses): it assumes the previous window's requests were spread evenly. An exact sliding log would need O(limit) memory per client. That's the tradeoff.

### Design decisions

- **Redis `TIME` instead of node clocks.** Window boundaries and refills use one clock, so clock drift between nodes can't let extra requests through.
- **One key per (route, client, algorithm, window), with a hash tag.** Routes have independent quotas. Changing a rule's algorithm never reads state stored in the wrong format, and `{…}` keeps each key on one slot in Redis Cluster.
- **Fail-local by default.** Allowing everything when Redis is down (fail-open) removes all protection; rejecting everything (fail-closed) turns a Redis outage into a full outage. Enforcing each rule per node keeps protection in place, and the worst case is N× the limit with N nodes.
- **Short timeout plus a circuit breaker.** A 50 ms Redis timeout bounds the damage of a slow Redis. After 5 consecutive failures the breaker stops calling Redis for 2 s, then lets one probe request through.
- **Forwarding headers are only trusted from trusted proxies.** `X-Forwarded-For` and the identity header (`X-User-ID`) are ignored unless the TCP peer is in `TRUSTED_PROXIES`. Otherwise any client could pick a new identity on every request and bypass its limit.
- **Bounded metric cardinality.** Metrics are labelled with the matched rule (`/login`, `default`), never the raw path, so requests for random URLs can't grow memory without bound.

### Known limitations

- In `local` failure mode, limits are per node, so the effective limit is up to N× during a Redis outage.
- Rule overrides live in Redis. If Redis runs without persistence and restarts, the overrides are lost and nodes revert to the config file at their next resync (30 s).
- Each check is a Redis round trip. At much higher scale, the next step would be local token leasing (each node takes a batch of quota at a time), trading some accuracy for fewer round trips.

---

## Quick start

### Full cluster (recommended)

```bash
docker compose up -d --build     # or: make up
```

| URL | What |
| --- | --- |
| http://localhost:8080 | nginx → 3 Sentinel nodes |
| http://localhost:3000 | Dashboard, Playground, Config |
| http://localhost:9090 | Prometheus |
| http://localhost:3001 | Grafana (dashboard provisioned) |

The admin token defaults to `change-me`; set `ADMIN_TOKEN` to override it. If port 6379 is taken, set `REDIS_PORT`.

### Local development

```bash
docker compose up -d redis
go run ./cmd/server                       # :8080, or: go run ./cmd/server -config config/sentinel.example.yaml
cd frontend && npm install && npm run dev # :3000
```

### Demo: from allowed to blocked

1. Open http://localhost:3000/playground and click **Start simulation** (20 req/s). Each log line shows the response status, `RateLimit-Remaining` and which node answered.
2. In http://localhost:3000/config, set `/playground` to 5 requests / 10 s and enter the admin token.
3. The playground starts returning 429s immediately, from every node.
4. Stop Redis (`docker compose stop redis`). Requests are still limited, in memory, and the dashboard shows the breaker open. Start Redis again and the breaker closes.

---

## API

Every response carries `X-Sentinel-Node`. Limited routes also carry the IETF draft headers `RateLimit-Limit`, `RateLimit-Remaining`, `RateLimit-Reset` and `RateLimit-Policy`, plus `Retry-After` on a 429.

```http
HTTP/1.1 429 Too Many Requests
RateLimit-Limit: 5
RateLimit-Remaining: 0
RateLimit-Reset: 42
RateLimit-Policy: 5;w=60
Retry-After: 42

{"error":"rate limit exceeded","retry_after_ms":41873}
```

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/config` | List rules (`overridden: true` = changed at runtime) |
| `POST` | `/api/config` | Create or replace a rule. Requires `Authorization: Bearer $ADMIN_TOKEN` |
| `DELETE` | `/api/config?path=/route` | Remove a runtime override. Requires the token |
| `GET` | `/api/stats` | Cluster-wide counters plus a per-node breakdown (JSON) |
| `GET` | `/metrics` | Prometheus metrics |
| `GET` | `/healthz`, `/readyz` | Liveness, and readiness (includes Redis and breaker state) |

```bash
curl -X POST localhost:8080/api/config \
  -H "Authorization: Bearer change-me" \
  -d '{"path":"/api/payments","limit":100,"window":60,"algorithm":"token_bucket"}'
```

Invalid rules (limit < 1, window outside 100 ms–24 h, unknown algorithm or field) are rejected with 422 or 400. Without `ADMIN_TOKEN`, writes are disabled.

**Metrics:** `sentinel_requests_total{route,decision,layer}`, `sentinel_check_duration_seconds{backend}`, `sentinel_redis_errors_total`, `sentinel_redis_breaker_state` and `sentinel_rule_updates_total`, plus Go runtime and process metrics.

---

## Configuration

Settings come from built-in defaults, then a YAML file ([example](config/sentinel.example.yaml)) passed with `-config` or `CONFIG_FILE`, then environment variables.

| Env var | Default | |
| --- | --- | --- |
| `REDIS_ADDR` | `localhost:6379` | `host:port` or `redis://` / `rediss://` URL. Set it to an empty string to run without Redis |
| `REDIS_TIMEOUT` | `50ms` | Per-check timeout |
| `REDIS_POOL_SIZE` | `128` | Max Redis connections per node |
| `FAILURE_MODE` | `local` | `local`, `open` or `closed` |
| `UPSTREAM_URL` | *(none)* | Reverse-proxy allowed requests here |
| `ADMIN_TOKEN` | *(none)* | Enables rule changes |
| `TRUSTED_PROXIES` | *(none)* | Comma-separated IPs/CIDRs allowed to set `X-Forwarded-For` and the identity header |
| `IDENTITY_HEADER` | `X-User-ID` | Per-user limits when set by a trusted proxy; `none` keys clients by IP only |
| `ALLOWED_ORIGINS` | `http://localhost:3000` | CORS origins; `*` allows any |
| `BURST_ENABLED` | `true` | Per-node burst layer (capacity and rate in the YAML file) |
| `LISTEN_ADDR`, `LOG_LEVEL` | `:8080`, `info` | `PORT` (set by most hosts) is used when `LISTEN_ADDR` is not |

---

## Testing

```bash
make test         # race detector, in-process miniredis with a controllable clock
make test-redis   # same tests, plus atomicity checks against a real Redis
make cover        # 82% of statements
make bench        # set REDIS_TEST_ADDR for the Redis benchmarks
make loadtest     # k6 against the docker compose cluster
```

Highlights:

- Deterministic tests for every algorithm, driven by a fake Redis clock.
- 500 concurrent requests allow **exactly** the limit on a real Redis, for every algorithm.
- Two nodes share one quota.
- A rule change on one node reaches another over Pub/Sub.
- Each failure mode is tested with Redis killed mid-test.
- Regression tests for spoofed headers, per-route quotas and metric cardinality.

CI ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) runs gofmt, vet, golangci-lint, the tests against a Redis service container, the frontend lint and build, and a 3-node docker compose smoke test.

---

## Deployment

The dashboard is on Vercel. The API and Redis deploy to Render from [`render.yaml`](render.yaml), redeploying on every push to `main`:

1. In Render, choose **New → Blueprint** and select this repository. This creates `sentinel-api` (Docker, free plan) and `sentinel-redis` (Key Value, free plan, private network only).
2. When prompted, set `ALLOWED_ORIGINS` to the dashboard's URL, e.g. `https://sentinel.vercel.app`. Separate several URLs with commas.
3. In Vercel, set `NEXT_PUBLIC_API_URL` to the API's URL (e.g. `https://sentinel-api.onrender.com`) and redeploy. The value is baked in at build time.
4. To edit rules from the Config page, copy `ADMIN_TOKEN` from the API's **Environment** tab in Render.

Free-tier caveats: the API sleeps after 15 minutes without traffic and takes about a minute to wake. Free Key Value has no persistence, so runtime rule overrides reset when it restarts (rules from the config file are unaffected).

## License

MIT
