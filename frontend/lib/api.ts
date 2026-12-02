export const API_URL = process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080";

export type Algorithm = "fixed_window" | "sliding_window" | "token_bucket";

export const ALGORITHMS: { value: Algorithm; label: string }[] = [
  { value: "sliding_window", label: "Sliding window (smooth, O(1) memory)" },
  { value: "fixed_window", label: "Fixed window (simplest, allows 2x at edges)" },
  { value: "token_bucket", label: "Token bucket (allows bursts, steady refill)" },
];

export interface Rule {
  path: string;
  limit: number;
  window: number;
  window_ms: number;
  algorithm: Algorithm;
  overridden: boolean;
}

export interface NodeStats {
  node: string;
  allowed_requests: number;
  blocked_requests: number;
  redis_errors: number;
  breaker_state: string;
}

export interface ClusterStats extends NodeStats {
  route_metrics?: Record<string, { allowed: number; blocked: number }>;
  nodes: NodeStats[];
  scope: "cluster" | "node";
}

export async function apiError(res: Response): Promise<string> {
  try {
    const body = await res.json();
    if (body?.error) return body.error;
  } catch {
    // not JSON
  }
  return `HTTP ${res.status}`;
}
