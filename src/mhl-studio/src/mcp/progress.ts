// How far a workflow has got, as the diagram draws it: each step's state,
// the order steps started in (the path taken) and how the run ended. Fed by
// a tools/call's progress notifications (stdio: `mhl serve mcp` reports each
// step under `_meta["mhl.run"]`, internal/mcpserver/progress.go) or rebuilt
// from an async run's `run/status` (HTTP).
import type { NodeRunStatus } from "../app/store";
import type { RunStatus } from "./model";

export interface FlowProgress {
  statuses: Record<string, NodeRunStatus>;
  /** Steps in the order they started. */
  visits: string[];
  /** How it ended, once it has: through End, or by failing. Null while it runs or waits. */
  ended: "end" | "fail" | null;
}

export const emptyProgress = (): FlowProgress => ({ statuses: {}, visits: [], ended: null });

/** A step starting or ending, as the server reports it. */
export type StepEvent = { type: "step_start"; step: string } | { type: "step_end"; step: string; status: string; target?: string };

const END_STATUS: Record<string, NodeRunStatus> = { ok: "succeeded", goto: "succeeded", break: "succeeded", complete: "succeeded", pause: "paused", failed: "failed" };

/** The step event a `notifications/progress` carries, if it is one of ours. */
export function stepEventOf(params: unknown): StepEvent | null {
  const ev = (params as { _meta?: Record<string, unknown> } | null)?._meta?.["mhl.run"] as { type?: unknown; step?: unknown; status?: unknown; target?: unknown } | undefined;
  if (!ev || typeof ev.step !== "string") return null;
  if (ev.type === "step_start") return { type: "step_start", step: ev.step };
  if (ev.type === "step_end" && typeof ev.status === "string") return { type: "step_end", step: ev.step, status: ev.status, ...(typeof ev.target === "string" ? { target: ev.target } : {}) };
  return null;
}

export function applyStepEvent(p: FlowProgress, ev: StepEvent): FlowProgress {
  if (ev.type === "step_start") return { ...p, statuses: { ...p.statuses, [ev.step]: "running" }, visits: [...p.visits, ev.step] };
  return { ...p, statuses: { ...p.statuses, [ev.step]: END_STATUS[ev.status] ?? "succeeded" } };
}

/** The step the run is in or stopped at: the last one started. */
export function currentStep(p: FlowProgress): string | null {
  return p.visits[p.visits.length - 1] ?? null;
}

/**
 * The call is over: nothing is running any more. A step still marked
 * running when a failure came back (a timeout, a cancel) is where it failed.
 */
export function finishProgress(p: FlowProgress, outcome: "ok" | "failed" | "paused"): FlowProgress {
  const statuses = { ...p.statuses };
  for (const [step, s] of Object.entries(statuses)) {
    if (s === "running") statuses[step] = outcome === "failed" ? "failed" : outcome === "paused" ? "paused" : "succeeded";
  }
  return { ...p, statuses, ended: outcome === "ok" ? "end" : outcome === "failed" ? "fail" : null };
}

/**
 * The same picture from an async run's status: `reached` is the path, every
 * step before the last one is done, and the last one is where the run is
 * (working), waits (paused) or stopped.
 */
export function progressOfRun(st: Pick<RunStatus, "state" | "reached" | "step" | "awaiting_inputs">): FlowProgress {
  const visits = st.reached ?? [];
  const statuses: Record<string, NodeRunStatus> = {};
  for (const step of visits) statuses[step] = "succeeded";
  const last = visits[visits.length - 1];
  const done = st.state === "completed";
  const failed = st.state === "failed" || st.state === "canceled";
  if (last && !done) statuses[last] = failed ? "failed" : st.state === "paused" ? "paused" : "running";
  // Paused on entering a stage: its first step waits, and never started.
  if (st.state === "paused" && st.awaiting_inputs) {
    if (last) statuses[last] = "succeeded";
    statuses[st.awaiting_inputs.step] = "paused";
  }
  return { statuses, visits, ended: done ? "end" : failed ? "fail" : null };
}
