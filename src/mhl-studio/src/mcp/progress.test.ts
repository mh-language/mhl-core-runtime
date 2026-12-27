import { describe, expect, it } from "vitest";
import { applyStepEvent, currentStep, emptyProgress, finishProgress, progressOfRun, stepEventOf, type StepEvent } from "./progress";
import { RpcCore, withProgressToken } from "./rpc";

const note = (event: unknown) => ({ progressToken: "progress-1", progress: 1, message: "x", _meta: { "mhl.run": event } });

describe("stepEventOf", () => {
  it("reads the step events mhl serve mcp sends", () => {
    expect(stepEventOf(note({ type: "step_start", step: "A", index: 1, total: 3 }))).toEqual({ type: "step_start", step: "A" });
    expect(stepEventOf(note({ type: "step_end", step: "A", status: "goto", target: "C", ms: 4 }))).toEqual({ type: "step_end", step: "A", status: "goto", target: "C" });
  });
  it("ignores another server's progress", () => {
    expect(stepEventOf({ progressToken: "t", progress: 3, total: 10 })).toBeNull();
    expect(stepEventOf(note({ type: "other", step: "A" }))).toBeNull();
    expect(stepEventOf(null)).toBeNull();
  });
});

describe("flow progress", () => {
  const run = (events: StepEvent[]) => events.reduce(applyStepEvent, emptyProgress());

  it("follows the steps as they start and end", () => {
    const p = run([
      { type: "step_start", step: "A" },
      { type: "step_end", step: "A", status: "goto", target: "C" },
      { type: "step_start", step: "C" },
    ]);
    expect(p.statuses).toEqual({ A: "succeeded", C: "running" });
    expect(p.visits).toEqual(["A", "C"]);
    expect(currentStep(p)).toBe("C");
    expect(p.ended).toBeNull();
  });

  it("closes a step left running by how the call ended", () => {
    const p = run([{ type: "step_start", step: "A" }]);
    expect(finishProgress(p, "failed")).toMatchObject({ statuses: { A: "failed" }, ended: "fail" });
    expect(finishProgress(p, "paused")).toMatchObject({ statuses: { A: "paused" }, ended: null });
    const done = run([{ type: "step_start", step: "A" }, { type: "step_end", step: "A", status: "complete" }]);
    expect(finishProgress(done, "ok")).toMatchObject({ statuses: { A: "succeeded" }, ended: "end" });
    const failed = run([{ type: "step_start", step: "A" }, { type: "step_end", step: "A", status: "failed" }]);
    expect(finishProgress(failed, "failed").statuses).toEqual({ A: "failed" });
  });

  it("is rebuilt from an async run's status", () => {
    expect(progressOfRun({ state: "working", reached: ["A", "B"], step: "B" })).toEqual({ statuses: { A: "succeeded", B: "running" }, visits: ["A", "B"], ended: null });
    expect(progressOfRun({ state: "completed", reached: ["A", "B"] })).toMatchObject({ statuses: { A: "succeeded", B: "succeeded" }, ended: "end" });
    expect(progressOfRun({ state: "failed", reached: ["A", "B"] })).toMatchObject({ statuses: { A: "succeeded", B: "failed" }, ended: "fail" });
    expect(progressOfRun({ state: "paused", reached: ["A", "Gate"] }).statuses).toEqual({ A: "succeeded", Gate: "paused" });
    expect(progressOfRun({ state: "paused", reached: ["A"], awaiting_inputs: { stage: "Billing", step: "Charge", inputs: ["card"] } }).statuses).toEqual({ A: "succeeded", Charge: "paused" });
    expect(progressOfRun({ state: "queued" })).toEqual({ statuses: {}, visits: [], ended: null });
  });
});

describe("progress over the stream transport", () => {
  it("asks with a token and hands each notification to the request that asked", async () => {
    const sent: string[] = [];
    const core = new RpcCore(async (t) => void sent.push(t), () => undefined);
    const seen: unknown[] = [];
    const reply = core.request("tools/call", { name: "T", arguments: {} }, { onProgress: (p) => seen.push(p) });
    const out = JSON.parse(sent[0]);
    expect(out.params).toEqual({ name: "T", arguments: {}, _meta: { progressToken: "progress-1" } });
    core.receive(JSON.stringify({ jsonrpc: "2.0", method: "notifications/progress", params: note({ type: "step_start", step: "A" }) }));
    core.receive(JSON.stringify({ jsonrpc: "2.0", method: "notifications/progress", params: { progressToken: "someone-else", progress: 1 } }));
    core.receive(JSON.stringify({ jsonrpc: "2.0", id: 1, result: { ok: 1 } }));
    expect((await reply).ok).toBe(true);
    expect(seen).toHaveLength(1);
    // After the reply the token is forgotten.
    core.receive(JSON.stringify({ jsonrpc: "2.0", method: "notifications/progress", params: note({ type: "step_start", step: "B" }) }));
    expect(seen).toHaveLength(1);
  });

  it("keeps the _meta a request already has", () => {
    expect(withProgressToken({ a: 1, _meta: { x: 2 } }, "t")).toEqual({ a: 1, _meta: { x: 2, progressToken: "t" } });
    expect(withProgressToken(undefined, "t")).toEqual({ _meta: { progressToken: "t" } });
  });
});
