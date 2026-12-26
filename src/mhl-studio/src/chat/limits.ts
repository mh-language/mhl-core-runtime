// The usage limits of an agent's account (src-tauri/src/limits.rs): one bar
// per window (5 hours, weekly) in the agent panel, and the words beside it.

/** One window of the quota. */
export interface LimitWindow {
  name: string;
  /** 0–100; null when the CLI only gives the state. */
  used_pct: number | null;
  /** Seconds since the epoch; 0 = unknown. */
  resets_at: number;
}

export interface AgentLimits {
  agent: string;
  /** query (read now) | last_call (the most recent seen) | none */
  source: "query" | "last_call" | "none";
  seen_ms: number;
  windows: LimitWindow[];
  plan: string;
  /** The window that is blocking calls; "" if none. */
  blocked: string;
  error: string;
}

/** From this share of a window on, its bar warns. */
export const WARN_PCT = 80;

/** "at 14:30" the same day; "tomorrow 09:00"; "Thu 14:30" within a week; "on 11/12" later. */
export function resetLabel(epochSeconds: number, now = Date.now()): string {
  if (!epochSeconds) return "";
  const at = new Date(epochSeconds * 1000);
  if (at.getTime() <= now) return "already reset";
  const time = at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  const day = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((day(at) - day(new Date(now))) / 86400000);
  if (days === 0) return `at ${time}`;
  if (days === 1) return `tomorrow ${time}`;
  if (days < 7) return `${at.toLocaleDateString(undefined, { weekday: "short" })} ${time}`;
  return `on ${at.toLocaleDateString(undefined, { day: "2-digit", month: "2-digit" })}`;
}

/** "now", "12 min ago", "3 h ago", "2 days ago". */
export function agoLabel(ms: number, now = Date.now()): string {
  const min = Math.max(0, Math.round((now - ms) / 60000));
  if (min < 1) return "now";
  if (min < 60) return `${min} min ago`;
  const h = Math.round(min / 60);
  if (h < 48) return `${h} h ago`;
  return `${Math.round(h / 24)} days ago`;
}

export interface LimitRow {
  name: string;
  /** Width of the bar, 0–100. */
  width: number;
  /** "37%", "reached", "reset", "—". */
  value: string;
  /** "resets at 14:30", or "". */
  reset: string;
  level: "" | "warn" | "blocked";
}

/** What the panel shows for `limits`: a note alone, or the rows and a note. */
export function limitsView(limits: AgentLimits | null, agentLabel: string, now = Date.now()): { rows: LimitRow[]; note: string; error: boolean } {
  if (!limits) return { rows: [], note: "Asking…", error: false };
  if (limits.source === "none") {
    const note = limits.agent === "claude" ? "Claude's limits show here after its first turn." : `${agentLabel} does not report its usage limits outside its own site.`;
    return { rows: [], note, error: false };
  }
  if (limits.error && !limits.windows.length) return { rows: [], note: limits.error, error: true };
  const rows = limits.windows.map((w): LimitRow => {
    const blocked = !!limits.blocked && limits.blocked === w.name;
    // A window that has reset since the reading says nothing about the usage any more.
    const stale = !!w.resets_at && w.resets_at * 1000 <= now;
    const pct = w.used_pct == null || stale ? null : Math.min(100, Math.max(0, w.used_pct));
    const value = stale ? "reset" : blocked ? "reached" : pct == null ? "—" : `${Math.round(pct)}%`;
    const reset = stale ? "" : resetLabel(w.resets_at, now);
    const level = pct == null ? (blocked ? "blocked" : "") : blocked || pct >= 100 ? "blocked" : pct >= WARN_PCT ? "warn" : "";
    return { name: w.name, width: pct ?? (blocked ? 100 : 0), value, reset: reset && reset !== "already reset" ? `resets ${reset}` : "", level };
  });
  const seen = limits.source === "query" ? `asked ${agoLabel(limits.seen_ms, now)}` : `seen ${agoLabel(limits.seen_ms, now)}, in the last call`;
  return { rows, note: `${limits.plan ? `${limits.plan} plan · ` : ""}${seen}`, error: false };
}
