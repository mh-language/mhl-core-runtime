// Which coding CLI writes the code: the catalogue, what the picker offers on
// this machine, and which efforts each CLI takes. The ids are the ones
// agent/chat.mh's CoderSelector and src-tauri/src/agents.rs know.

export type AgentId = "codex" | "claude" | "devin" | "antigravity" | "copilot";

export interface AgentOption {
  value: AgentId;
  label: string;
  /** The executable that must be on PATH. */
  command: string;
}

/** The agents, in the picker's order. */
export const AGENTS: AgentOption[] = [
  { value: "codex", label: "Codex", command: "codex" },
  { value: "claude", label: "Claude", command: "claude" },
  { value: "devin", label: "Devin", command: "devin" },
  { value: "antigravity", label: "Antigravity", command: "agy" },
  { value: "copilot", label: "Copilot", command: "copilot" },
];

export function isAgentId(v: unknown): v is AgentId {
  return AGENTS.some((a) => a.value === v);
}

export function agentLabel(id: string): string {
  return AGENTS.find((a) => a.value === id)?.label ?? id;
}

/** A model a CLI offers (src-tauri/src/agents.rs `CliModel`). */
export interface CliModel {
  id: string;
  label: string;
  description?: string;
  /** The family Devin lists it under. */
  group?: string;
  /** The effort it runs with when none is asked for, when the CLI says so (Codex). */
  default_effort?: string;
}

export const PICK_AGENT = "Choose an agent";

export interface AgentChoices {
  options: AgentOption[];
  /** The agent in use is not among the options. */
  missing: boolean;
  placeholder: string;
  hint: string;
}

/**
 * What the picker shows. `installed` is the backend's list, or null when it
 * could not be found out (then every agent is offered); `saved` is the agent
 * in use. An agent in use that is not installed is never swapped for
 * another in silence — another CLI is another account and another cost: the
 * picker asks for a choice, and `hint` says why.
 */
export function agentChoices(all: AgentOption[], installed: string[] | null, saved: string): AgentChoices {
  const options = installed ? all.filter((o) => installed.includes(o.value)) : all;
  const missing = !options.some((o) => o.value === saved);
  if (!missing) return { options, missing, placeholder: "", hint: "" };
  if (!options.length) {
    const names = all.map((o) => o.label);
    return {
      options,
      missing,
      placeholder: "No agent installed",
      hint: `Install the CLI of one of these agents and open mhl studio again: ${names.slice(0, -1).join(", ")} or ${names.at(-1)}.`,
    };
  }
  return { options, missing, placeholder: PICK_AGENT, hint: `${agentLabel(saved)} was not found on this computer. Choose another agent.` };
}

/**
 * The efforts each CLI takes. Antigravity carries the effort in the model's
 * id (…-low | -medium | -high) and Devin has no such option: no scale for them.
 */
export const EFFORT_LEVELS: Partial<Record<AgentId, string[]>> = {
  claude: ["low", "medium", "high", "xhigh", "max"],
  codex: ["low", "medium", "high", "xhigh"],
  copilot: ["low", "medium", "high", "xhigh", "max"],
};

export const EFFORT_LABEL: Record<string, string> = { low: "low", medium: "medium", high: "high", xhigh: "very high", max: "maximum", ultra: "ultra" };

/**
 * The scale applies to this agent with this model. Copilot refuses an effort
 * with the model `auto`, which is also its default (empty), and chat.mh
 * drops the flag (CliArgs.copilot_effort): the scale goes away there.
 */
export function effortApplies(agent: AgentId, model: string): boolean {
  if (!EFFORT_LEVELS[agent]) return false;
  return agent !== "copilot" || (!!model && model !== "auto");
}

/** The effort a turn is sent with: the saved one, when it still applies. */
export function effortFor(agent: AgentId, model: string, saved: string): string {
  return effortApplies(agent, model) && EFFORT_LEVELS[agent]!.includes(saved) ? saved : "";
}
