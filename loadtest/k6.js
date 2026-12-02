// Load test for a Sentinel cluster.
//
//   docker compose up -d --build
//   docker run --rm -i --network sentinel_sentinel -e TARGET=http://lb:8080 \
//     grafana/k6 run - < loadtest/k6.js
//
// Each virtual user acts as a separate client IP (sent in X-Forwarded-For;
// the k6 container is inside the trusted proxy subnet), so the test exercises
// many independent Redis keys as well as blocking.
import http from "k6/http";
import { check } from "k6";
import { Counter } from "k6/metrics";

const TARGET = __ENV.TARGET || "http://localhost:8080";
const PATHS = ["/api/items", "/search", "/login", "/playground"];

const allowed = new Counter("sentinel_allowed");
const blocked = new Counter("sentinel_blocked");

export const options = {
  scenarios: {
    ramp: {
      executor: "ramping-vus",
      startVUs: 0,
      stages: [
        { duration: "10s", target: Number(__ENV.VUS || 200) },
        { duration: __ENV.DURATION || "30s", target: Number(__ENV.VUS || 200) },
        { duration: "5s", target: 0 },
      ],
    },
  },
  thresholds: {
    // Only 200 and 429 are acceptable; anything else is a failure.
    checks: ["rate>0.999"],
    http_req_duration: ["p(99)<100"],
  },
  summaryTrendStats: ["avg", "med", "p(95)", "p(99)", "max"],
};

export default function () {
  const ip = `198.51.${(__VU >> 8) & 255}.${__VU & 255}`;
  const path = PATHS[__ITER % PATHS.length];
  const res = http.get(`${TARGET}${path}`, {
    headers: { "X-Forwarded-For": ip },
    responseCallback: http.expectedStatuses(200, 429),
  });
  check(res, { "200 or 429": (r) => r.status === 200 || r.status === 429 });
  if (res.status === 200) allowed.add(1);
  if (res.status === 429) blocked.add(1);
}
