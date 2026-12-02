"use client";

import { useState, useRef, useEffect } from "react";
import { Play, Square, Zap } from "lucide-react";
import { motion, AnimatePresence } from "framer-motion";
import { API_URL } from "@/lib/api";

interface Log {
  id: number;
  status: number;
  time: string;
  msg: string;
  remaining: string | null;
  node: string | null;
}

const MESSAGES: Record<number, string> = {
  200: "Request Allowed",
  429: "Rate Limit Exceeded",
  503: "Rate Limiter Unavailable",
  0: "Network Error",
};

export default function Playground() {
  const [logs, setLogs] = useState<Log[]>([]);
  const [isAttacking, setIsAttacking] = useState(false);
  const [targetPath, setTargetPath] = useState("/playground");
  const [stats, setStats] = useState({ sent: 0, allowed: 0, blocked: 0 });
  const attackRef = useRef<NodeJS.Timeout | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);

  // Auto-scroll logs
  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [logs]);

  const addLog = (status: number, remaining: string | null = null, node: string | null = null) => {
    const now = new Date().toLocaleTimeString();
    const msg = MESSAGES[status] ?? `HTTP ${status}`;

    setLogs((prev) => {
      const newLog = { id: Date.now() + Math.random(), status, time: now, msg, remaining, node };
      return [...prev.slice(-49), newLog]; // Keep last 50 logs
    });

    setStats(prev => ({
      sent: prev.sent + 1,
      allowed: status === 200 ? prev.allowed + 1 : prev.allowed,
      blocked: status !== 200 ? prev.blocked + 1 : prev.blocked
    }));
  };

  const fireRequest = async () => {
    try {
      const res = await fetch(`${API_URL}${targetPath}`);
      addLog(res.status, res.headers.get("RateLimit-Remaining"), res.headers.get("X-Sentinel-Node"));
    } catch (error) {
      console.error(error);
      addLog(0);
    }
  };

  // Stop firing if the user navigates away mid-simulation.
  useEffect(() => () => {
    if (attackRef.current) clearInterval(attackRef.current);
  }, []);

  const toggleAttack = () => {
    if (isAttacking) {
      if (attackRef.current) clearInterval(attackRef.current);
      setIsAttacking(false);
    } else {
      setIsAttacking(true);
      // Fire a request every 50ms (20 RPS) -> Should trigger limit quickly
      attackRef.current = setInterval(fireRequest, 50);
    }
  };

  return (
    <div className="min-h-screen bg-background p-8 font-sans">
      <div className="mx-auto max-w-5xl">
        <header className="mb-12 text-center">
          <h1 className="text-4xl font-bold tracking-tight text-white mb-2">
            Traffic <span className="text-danger">Playground</span>
          </h1>
          <p className="text-gray-400">
            Simulate high-concurrency traffic to test the rate limiter.
          </p>
        </header>

        <div className="grid gap-8 md:grid-cols-2">
          {/* Controls Section */}
          <div className="space-y-6">
            <div className="rounded-xl border border-border bg-surface p-8 shadow-2xl text-center">
              <div className="mb-8 flex justify-center">
                <div className={`relative flex h-32 w-32 items-center justify-center rounded-full border-4 ${isAttacking ? "border-danger animate-pulse bg-danger/10" : "border-gray-700 bg-surface"}`}>
                  <Zap className={`h-16 w-16 ${isAttacking ? "text-danger" : "text-gray-600"}`} />
                </div>
              </div>

              <div className="mb-6 text-left">
                <label className="block text-sm font-medium text-gray-400 mb-2">Simulated Target Path</label>
                <select 
                  value={targetPath}
                  onChange={(e) => setTargetPath(e.target.value)}
                  disabled={isAttacking}
                  className="w-full rounded-lg bg-black/50 border border-border px-4 py-3 text-white focus:border-primary focus:outline-none disabled:opacity-50"
                >
                  <option value="/playground">/playground (Test Route)</option>
                  <option value="/login">/login</option>
                  <option value="/search">/search</option>
                  <option value="/random">/random (Default / Fallback Route)</option>
                </select>
              </div>

              <button
                onClick={toggleAttack}
                className={`group relative flex w-full items-center justify-center gap-3 rounded-lg px-8 py-4 text-lg font-bold transition-all ${
                  isAttacking
                    ? "bg-danger hover:bg-danger/90 text-white shadow-[0_0_20px_rgba(255,0,0,0.5)]"
                    : "bg-primary hover:bg-primary/90 text-black shadow-[0_0_20px_rgba(57,255,20,0.3)]"
                }`}
              >
                {isAttacking ? (
                  <>
                    <Square className="h-6 w-6 fill-current" /> STOP ATTACK
                  </>
                ) : (
                  <>
                    <Play className="h-6 w-6 fill-current" /> START SIMULATION
                  </>
                )}
              </button>
              <p className="mt-4 text-sm text-gray-500">
                Sends 20 requests/second to {API_URL}{targetPath}
              </p>
            </div>

            {/* Stats */}
            <div className="grid grid-cols-3 gap-4">
              <StatBox label="Sent" value={stats.sent} color="text-white" />
              <StatBox label="Allowed" value={stats.allowed} color="text-primary" />
              <StatBox label="Blocked" value={stats.blocked} color="text-danger" />
            </div>
          </div>

          {/* Terminal / Logs */}
          <div className="rounded-xl border border-border bg-[#0a0a0a] p-1 shadow-2xl overflow-hidden flex flex-col h-[500px]">
             <div className="flex items-center gap-2 border-b border-white/5 bg-white/5 px-4 py-3">
                <div className="flex gap-1.5">
                  <div className="h-3 w-3 rounded-full bg-red-500/50" />
                  <div className="h-3 w-3 rounded-full bg-yellow-500/50" />
                  <div className="h-3 w-3 rounded-full bg-green-500/50" />
                </div>
                <span className="ml-2 text-xs font-mono text-gray-500">live_traffic_logs</span>
             </div>
             
             <div 
               ref={scrollRef}
               className="flex-1 overflow-y-auto p-4 font-mono text-xs space-y-1 scrollbar-hide"
             >
               <AnimatePresence initial={false}>
                 {logs.map((log) => (
                   <motion.div
                      key={log.id}
                      initial={{ opacity: 0, x: -10 }}
                      animate={{ opacity: 1, x: 0 }}
                      className={`flex items-center gap-3 ${log.status === 200 ? "text-primary/80" : "text-danger/80"}`}
                   >
                      <span className="text-gray-600">[{log.time}]</span>
                      <span className={`font-bold ${log.status === 200 ? "bg-primary/20 px-1 rounded text-primary" : "bg-danger/20 px-1 rounded text-danger"}`}>
                        {log.status}
                      </span>
                      <span>{log.msg}</span>
                      {log.remaining !== null && <span className="text-gray-500">remaining={log.remaining}</span>}
                      {log.node && <span className="ml-auto text-gray-600">{log.node}</span>}
                   </motion.div>
                 ))}
                 {logs.length === 0 && (
                   <div className="text-gray-600 italic">Waiting for traffic...</div>
                 )}
               </AnimatePresence>
             </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function StatBox({ label, value, color }: { label: string, value: number, color: string }) {
  return (
    <div className="rounded-lg border border-border bg-surface p-4 text-center">
      <div className="text-xs text-gray-500 uppercase tracking-wider">{label}</div>
      <div className={`text-2xl font-bold ${color}`}>{value}</div>
    </div>
  )
}
