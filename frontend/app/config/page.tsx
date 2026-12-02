"use client";

import { useCallback, useEffect, useState } from "react";
import { Save, RefreshCw, CheckCircle2, RotateCcw, KeyRound } from "lucide-react";
import { ALGORITHMS, API_URL, Algorithm, Rule, apiError } from "@/lib/api";

const TOKEN_KEY = "sentinel-admin-token";

export default function ConfigPage() {
  const [rules, setRules] = useState<Rule[]>([]);
  const [token, setToken] = useState("");
  const [loading, setLoading] = useState(false);
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null);
  const [form, setForm] = useState<{ path: string; limit: number; window: number; algorithm: Algorithm }>({
    path: "/playground",
    limit: 10,
    window: 60,
    algorithm: "sliding_window",
  });

  useEffect(() => {
    setToken(localStorage.getItem(TOKEN_KEY) ?? "");
  }, []);

  const loadRules = useCallback(async () => {
    try {
      const res = await fetch(`${API_URL}/api/config`);
      if (res.ok) setRules(await res.json());
    } catch (err) {
      console.error(err);
    }
  }, []);

  useEffect(() => {
    loadRules();
  }, [loadRules]);

  const flash = (ok: boolean, text: string) => {
    setMessage({ ok, text });
    setTimeout(() => setMessage(null), 4000);
  };

  const send = async (method: "POST" | "DELETE", body?: object, path?: string) => {
    setLoading(true);
    try {
      localStorage.setItem(TOKEN_KEY, token);
      const url = method === "DELETE" ? `${API_URL}/api/config?path=${encodeURIComponent(path!)}` : `${API_URL}/api/config`;
      const res = await fetch(url, {
        method,
        headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
        body: body ? JSON.stringify(body) : undefined,
      });
      if (!res.ok) {
        flash(false, await apiError(res));
        return;
      }
      flash(true, method === "POST" ? `Updated rule for ${form.path} on every node` : `Reset ${path} to its configured default`);
      await loadRules();
    } catch {
      flash(false, "Could not reach the server");
    } finally {
      setLoading(false);
    }
  };

  const edit = (r: Rule) => setForm({ path: r.path, limit: r.limit, window: r.window, algorithm: r.algorithm });

  return (
    <div className="min-h-screen bg-background p-8 font-sans">
      <div className="mx-auto max-w-5xl">
        <header className="mb-10 text-center">
          <h1 className="mb-2 text-4xl font-bold tracking-tight text-white">
            System <span className="text-warning">Configuration</span>
          </h1>
          <p className="text-gray-400">Changes apply to every node within milliseconds, without a restart.</p>
        </header>

        <div className="grid gap-8 lg:grid-cols-2">
          <div className="rounded-xl border border-border bg-surface p-8 shadow-2xl">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                send("POST", form);
              }}
              className="space-y-5"
            >
              <Field label="Route (path prefix, or 'default')">
                <input value={form.path} onChange={(e) => setForm({ ...form, path: e.target.value.trim() })} className={inputClass} required />
              </Field>
              <div className="grid grid-cols-2 gap-4">
                <Field label="Requests per window">
                  <input type="number" min={1} value={form.limit} onChange={(e) => setForm({ ...form, limit: Number(e.target.value) })} className={inputClass} required />
                </Field>
                <Field label="Window (seconds)">
                  <input type="number" min={0.1} step={0.1} value={form.window} onChange={(e) => setForm({ ...form, window: Number(e.target.value) })} className={inputClass} required />
                </Field>
              </div>
              <Field label="Algorithm">
                <select value={form.algorithm} onChange={(e) => setForm({ ...form, algorithm: e.target.value as Algorithm })} className={inputClass}>
                  {ALGORITHMS.map((a) => (
                    <option key={a.value} value={a.value}>
                      {a.label}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="Admin token">
                <div className="relative">
                  <KeyRound className="absolute left-3 top-3.5 h-5 w-5 text-gray-500" />
                  <input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="ADMIN_TOKEN" className={`${inputClass} pl-11`} />
                </div>
              </Field>

              <button
                type="submit"
                disabled={loading}
                className="flex w-full items-center justify-center gap-2 rounded-lg bg-white py-4 text-lg font-bold text-black transition-all hover:bg-gray-200 disabled:opacity-60"
              >
                {loading ? <RefreshCw className="h-6 w-6 animate-spin" /> : <Save className="h-6 w-6" />} Save Rule
              </button>
              {message && (
                <div className={`flex items-center gap-2 rounded-lg p-3 text-sm ${message.ok ? "bg-primary/10 text-primary" : "bg-danger/10 text-danger"}`}>
                  {message.ok && <CheckCircle2 className="h-4 w-4" />} {message.text}
                </div>
              )}
            </form>
          </div>

          <div className="rounded-xl border border-border bg-surface p-6 shadow-2xl">
            <h2 className="mb-4 text-lg font-semibold text-white">Active Rules</h2>
            <table className="w-full text-left text-sm">
              <thead className="text-gray-500">
                <tr>
                  <th className="pb-2 font-medium">Route</th>
                  <th className="pb-2 font-medium">Limit</th>
                  <th className="pb-2 font-medium">Algorithm</th>
                  <th />
                </tr>
              </thead>
              <tbody className="font-mono text-gray-300">
                {rules.map((r) => (
                  <tr key={r.path} className="cursor-pointer border-t border-white/5 hover:bg-white/5" onClick={() => edit(r)}>
                    <td className="py-2">
                      {r.path}
                      {r.overridden && <span className="ml-2 rounded bg-warning/20 px-1 text-xs text-warning">live</span>}
                    </td>
                    <td className="py-2">
                      {r.limit} / {r.window}s
                    </td>
                    <td className="py-2 text-gray-400">{r.algorithm.replace("_", " ")}</td>
                    <td className="py-2 text-right">
                      {r.overridden && (
                        <button
                          title="Reset to configured default"
                          onClick={(e) => {
                            e.stopPropagation();
                            send("DELETE", undefined, r.path);
                          }}
                          className="text-gray-500 hover:text-white"
                        >
                          <RotateCcw className="h-4 w-4" />
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
            <p className="mt-4 text-xs text-gray-500">Click a rule to edit it. &quot;live&quot; rules were changed at runtime and are stored in Redis.</p>
          </div>
        </div>

        <div className="mt-8 rounded-lg border border-primary/20 bg-primary/5 p-4 text-sm text-primary/80">
          <strong>Tip:</strong> set /playground to 5 requests / 10s, then watch it take effect in the Playground. Try each algorithm and compare how they recover.
        </div>
      </div>
    </div>
  );
}

const inputClass = "w-full rounded-lg border border-border bg-black/50 px-4 py-3 text-white focus:border-primary focus:outline-none";

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <label className="mb-2 block text-sm font-medium text-gray-400">{label}</label>
      {children}
    </div>
  );
}
