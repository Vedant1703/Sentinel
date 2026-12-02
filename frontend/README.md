# Sentinel dashboard

Next.js dashboard for Sentinel:

- `/`: cluster-wide traffic, per-node and per-route counters, Redis breaker state
- `/playground`: send 20 req/s at a route and watch it go from allowed to blocked
- `/config`: view and change rate-limit rules live (needs the admin token)

```bash
npm install
NEXT_PUBLIC_API_URL=http://localhost:8080 npm run dev
```

See the [main README](../README.md) for the full stack.
