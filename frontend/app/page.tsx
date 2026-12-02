"use client";

import { useEffect, useRef, useState } from "react";
import { Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis, Legend } from "recharts";
import { Activity, ShieldAlert, ShieldCheck, Server } from "lucide-react";
import { motion } from "framer-motion";
import { API_URL, ClusterStats } from "@/lib/api";

interface DataPoint {
  time: string;
  allowed: number;
  blocked: number;
}

const EMPTY: ClusterStats = {
  node: "",
  allowed_requests: 0,
  blocked_requests: 0,
  redis_errors: 0,
  breaker_state: "closed",
  nodes: [],
  scope: "node",
};

// Counters can go down when a node restarts or drops out; treat that as 0.
const delta = (now: number, prev: number) => Math.max(0, now - prev);

export default function Home() {
  const [stats, setStats] = useState<ClusterStats>(EMPTY);
  const [history, setHistory] = useState<DataPoint[]>([]);
  const [isConnected, setIsConnected] = useState(false);
  const last = useRef<ClusterStats | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    const fetchData = async () => {
      try {
        const res = await fetch(`${API_URL}/api/stats`, { signal: controller.signal });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const data: ClusterStats = await res.json();
        const prev = last.current;
        last.current = data;
        setStats(data);
        setIsConnected(true);
        setHistory((h) =>
          [
            ...h,
            {
              time: new Date().toLocaleTimeString(),
              allowed: prev ? delta(data.allowed_requests, prev.allowed_requests) : 0,
              blocked: prev ? delta(data.blocked_requests, prev.blocked_requests) : 0,
            },
          ].slice(-30),
        );
      } catch (err) {
        if (!controller.signal.aborted) {
          console.error("Failed to fetch stats", err);
          setIsConnected(false);
        }
      }
    };
    fetchData();
    const interval = setInterval(fetchData, 1000);
    return () => {
      clearInterval(interval);
      controller.abort();
    };
  }, []);

  const total = stats.allowed_requests + stats.blocked_requests;
  const blockRate = total ? ((stats.blocked_requests / total) * 100).toFixed(1) : "0.0";

  return (
    <div className="min-h-screen bg-background p-8 font-sans">
      <header className="mb-8 flex items-center justify-between">
        <div>
          <h1 className="text-4xl font-bold tracking-tight text-white">
            Dashboard <span className="text-primary">Overview</span>
          </h1>
          <p className="text-gray-400">
            {!isConnected
              ? `Cannot reach the Sentinel API at ${API_URL}/api/stats`
              : stats.scope === "cluster"
                ? `Cluster-wide totals across ${stats.nodes.length} node${stats.nodes.length === 1 ? "" : "s"}`
                : "Single node (Redis unavailable, cluster view off)"}
          </p>
        </div>
        <div
          className={`flex items-center gap-2 rounded-full px-4 py-1 text-sm font-medium ${
            isConnected ? "bg-primary/20 text-primary" : "bg-danger/20 text-danger"
          }`}
        >
          <div className={`h-2 w-2 rounded-full ${isConnected ? "bg-primary animate-pulse" : "bg-danger"}`} />
          {isConnected ? "System Online" : "System Offline"}
        </div>
      </header>

      <div className="mb-8 grid gap-6 md:grid-cols-4">
        <MetricCard title="Allowed Requests" value={stats.allowed_requests.toLocaleString()} icon={<ShieldCheck className="h-6 w-6 text-primary" />} color="text-primary" />
        <MetricCard title="Blocked Requests" value={stats.blocked_requests.toLocaleString()} icon={<ShieldAlert className="h-6 w-6 text-danger" />} color="text-danger" />
        <MetricCard title="Block Rate" value={`${blockRate}%`} icon={<ShieldAlert className="h-6 w-6 text-warning" />} color="text-warning" />
        <MetricCard title="Redis Errors" value={stats.redis_errors.toLocaleString()} icon={<Activity className="h-6 w-6 text-warning" />} color="text-warning" />
      </div>

      <div className="mb-8 rounded-xl border border-border bg-surface p-6 shadow-2xl">
        <h2 className="mb-6 text-xl font-semibold text-white">Requests per Second</h2>
        <div className="h-[360px] w-full">
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={history}>
              <XAxis dataKey="time" stroke="#666" fontSize={12} tickLine={false} axisLine={false} />
              <YAxis stroke="#666" fontSize={12} tickLine={false} axisLine={false} allowDecimals={false} />
              <Tooltip contentStyle={{ backgroundColor: "#111", border: "1px solid #333" }} itemStyle={{ color: "#fff" }} />
              <Legend />
              <Line type="monotone" dataKey="allowed" name="Allowed" stroke="#39FF14" strokeWidth={2} dot={false} animationDuration={300} />
              <Line type="monotone" dataKey="blocked" name="Blocked" stroke="#FF3B3B" strokeWidth={2} dot={false} animationDuration={300} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      </div>

      <div className="grid gap-6 lg:grid-cols-2">
        <Table
          title="Nodes"
          icon={<Server className="h-5 w-5 text-gray-400" />}
          headers={["Node", "Allowed", "Blocked", "Redis errors", "Redis breaker"]}
          rows={stats.nodes.map((n) => [
            n.node,
            n.allowed_requests.toLocaleString(),
            n.blocked_requests.toLocaleString(),
            n.redis_errors.toLocaleString(),
            <span key="b" className={n.breaker_state === "closed" ? "text-primary" : "text-danger"}>
              {n.breaker_state}
            </span>,
          ])}
        />
        <Table
          title="Routes"
          headers={["Rule", "Allowed", "Blocked"]}
          rows={Object.entries(stats.route_metrics ?? {})
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([route, s]) => [route, s.allowed.toLocaleString(), s.blocked.toLocaleString()])}
        />
      </div>
    </div>
  );
}

function MetricCard({ title, value, icon, color }: { title: string; value: string; icon: React.ReactNode; color: string }) {
  return (
    <motion.div initial={{ opacity: 0, y: 20 }} animate={{ opacity: 1, y: 0 }} className="rounded-xl border border-border bg-surface p-6 shadow-lg">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium text-gray-400">{title}</h3>
        {icon}
      </div>
      <div className={`mt-2 text-3xl font-bold ${color}`}>{value}</div>
    </motion.div>
  );
}

function Table({ title, icon, headers, rows }: { title: string; icon?: React.ReactNode; headers: string[]; rows: React.ReactNode[][] }) {
  return (
    <div className="rounded-xl border border-border bg-surface p-6 shadow-lg">
      <h2 className="mb-4 flex items-center gap-2 text-lg font-semibold text-white">
        {icon}
        {title}
      </h2>
      <table className="w-full text-left text-sm">
        <thead className="text-gray-500">
          <tr>
            {headers.map((h) => (
              <th key={h} className="pb-2 font-medium">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="font-mono text-gray-300">
          {rows.length === 0 && (
            <tr>
              <td colSpan={headers.length} className="py-3 italic text-gray-600">
                No traffic yet
              </td>
            </tr>
          )}
          {rows.map((row, i) => (
            <tr key={i} className="border-t border-white/5">
              {row.map((cell, j) => (
                <td key={j} className="py-2">
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
