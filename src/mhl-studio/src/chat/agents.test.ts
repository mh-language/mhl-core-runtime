import { describe, expect, it } from "vitest";
import { agentChoices, effortApplies, effortFor, PICK_AGENT, type AgentOption } from "./agents";

const ALL: AgentOption[] = [
  { value: "codex", label: "Codex", command: "codex" },
  { value: "claude", label: "Claude", command: "claude" },
  { value: "copilot", label: "Copilot", command: "copilot" },
];
const values = (c: { options: AgentOption[] }) => c.options.map((o) => o.value);

describe("agentChoices", () => {
  it("offers only the installed agents, in the usual order", () => {
    const c = agentChoices(ALL, ["copilot", "codex"], "codex");
    expect(values(c)).toEqual(["codex", "copilot"]);
    expect(c.missing).toBe(false);
    expect(c.hint).toBe("");
  });

  it("offers them all when what is installed is unknown", () => {
    const c = agentChoices(ALL, null, "claude");
    expect(values(c)).toEqual(["codex", "claude", "copilot"]);
    expect(c.missing).toBe(false);
  });

  it("asks for another choice when the agent in use is not installed, without swapping", () => {
    const c = agentChoices(ALL, ["claude"], "codex");
    expect(values(c)).toEqual(["claude"]);
    expect(c.missing).toBe(true);
    expect(c.placeholder).toBe(PICK_AGENT);
    expect(c.hint).toBe("Codex was not found on this computer. Choose another agent.");
  });

  it("says what to install when no agent is", () => {
    const c = agentChoices(ALL, [], "codex");
    expect(values(c)).toEqual([]);
    expect(c.placeholder).toBe("No agent installed");
    expect(c.hint).toMatch(/Codex, Claude or Copilot\.$/);
  });
});

describe("effort", () => {
  it("has a scale for Claude, Codex and Copilot with a real model only", () => {
    expect(effortApplies("claude", "")).toBe(true);
    expect(effortApplies("codex", "")).toBe(true);
    expect(effortApplies("devin", "swe-2")).toBe(false);
    expect(effortApplies("antigravity", "gemini-flash-low")).toBe(false);
    expect(effortApplies("copilot", "")).toBe(false);
    expect(effortApplies("copilot", "auto")).toBe(false);
    expect(effortApplies("copilot", "gpt-x")).toBe(true);
  });

  it("sends only an effort the agent takes", () => {
    expect(effortFor("claude", "", "max")).toBe("max");
    expect(effortFor("codex", "", "max")).toBe("");
    expect(effortFor("copilot", "auto", "high")).toBe("");
    expect(effortFor("devin", "", "high")).toBe("");
  });
});
