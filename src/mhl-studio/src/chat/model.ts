// The conversation's data and the pure functions over it: what a session
// and a message are, how a coding CLI's live output (Claude Code's
// stream-json, Codex's --json, Antigravity's stream-json, Copilot's json,
// Devin's plain text) becomes the activity shown under a reply, and how
// sessions are kept between launches. No React, no Tauri.

import { isAgentId, type AgentId } from "./agents";

export type ActivityKind = "read" | "edit" | "run" | "search" | "other";

/** One thing the coding CLI did during a turn. */
export interface Activity {
  id: string;
  kind: ActivityKind;
  /** What it did: "Edit", "Run", … */
  verb: string;
  /** On what: a file name, a command. */
  target: string;
  /** The file it touched, as the CLI named it (absolute or relative to the folder). */
  path?: string;
  done: boolean;
}

export type MessageStatus = "running" | "done" | "failed" | "cancelled";

export interface Message {
  id: string;
  role: "user" | "assistant";
  text: string;
  status: MessageStatus;
  activities: Activity[];
  /** The step of chat.mh the turn is in: Write, Check or Repair. */
  phase?: string;
  error?: string;
  /** What `mhl lint` still reported when the turn ended. */
  problems?: string;
  /** The piece of the CLI's output `text` is being built from, while it streams in parts. */
  stream?: string;
}

export interface Session {
  id: string;
  title: string;
  /** The folder it works in. */
  root: string;
  /** The coding CLI that last worked in it. */
  agent: AgentId;
  /** The CLI session the conversation continues ("" before the first reply, or with a CLI that keeps none). */
  thread: string;
  messages: Message[];
  updated: number;
}

let seq = 0;
export function newId(prefix: string): string {
  seq += 1;
  return `${prefix}-${Date.now().toString(36)}-${seq.toString(36)}`;
}

/** A session's title: the first line of its first message, shortened. */
export function titleOf(message: string): string {
  const line = message.trim().split("\n")[0].trim();
  return line.length > 48 ? line.slice(0, 47).trimEnd() + "…" : line || "New session";
}

/** The last path segment. */
export function baseName(path: string): string {
  return path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? path;
}

function short(text: string, max = 96): string {
  const one = text.replace(/\s+/g, " ").trim();
  return one.length > max ? one.slice(0, max - 1) + "…" : one;
}

type Json = Record<string, unknown>;
const obj = (v: unknown): Json | null => (v && typeof v === "object" && !Array.isArray(v) ? (v as Json) : null);
const str = (v: unknown): string => (typeof v === "string" ? v : "");

const CLAUDE_TOOLS: Record<string, [ActivityKind, string]> = {
  Read: ["read", "Read"],
  Edit: ["edit", "Edit"],
  MultiEdit: ["edit", "Edit"],
  Write: ["edit", "Write"],
  NotebookEdit: ["edit", "Edit"],
  Bash: ["run", "Run"],
  Grep: ["search", "Search"],
  Glob: ["search", "Find"],
};

/** Codex runs everything as `/bin/zsh -lc '<command>'`: the command itself. */
export function unwrapShell(command: string): string {
  const m = /^(?:\S*\/)?(?:ba|z|da)?sh\s+-l?c\s+(['"])([\s\S]*)\1\s*$/.exec(command);
  return m ? m[2] : command;
}

/**
 * A shell command as worth reading in one line: without the `cd` into the
 * folder, with the folder as `.` and the vendored runtime's long path —
 * given directly or through a variable set first — as `mhl`.
 */
export function tidyCommand(command: string, root = ""): string {
  let c = unwrapShell(command.trim());
  const MHL = String.raw`["']?(?:[^\s"';]*[\\/])mhl(?:-[\w.-]+)?(?:\.exe)?["']?(?![\w./-])`;
  const dir = root.replace(/[\\/]+$/, "");
  const cd = dir ? new RegExp(`^cd\\s+["']?(?:/private)?${escapeRe(dir)}/?["']?\\s*(?:&&|;)\\s*`) : null;
  // The cd and the variable come in either order.
  for (let pass = 0; pass < 2; pass++) {
    if (cd) c = c.replace(cd, "");
    const assigned = new RegExp(String.raw`^(\w+)=${MHL}\s*(?:;|&&)?\s*`).exec(c);
    if (assigned) c = c.slice(assigned[0].length).replace(new RegExp(String.raw`"?\$\{?${assigned[1]}\}?"?`, "g"), "mhl");
  }
  if (dir) c = c.split(dir + "/").join("").split(dir).join(".");
  return c.replace(new RegExp(MHL, "g"), "mhl").trim();
}

function escapeRe(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function claudeActivity(block: Json, root: string): Activity {
  const name = str(block.name);
  const input = obj(block.input) ?? {};
  const [kind, verb] = CLAUDE_TOOLS[name] ?? ["other", name || "Tool"];
  const path = str(input.file_path) || str(input.notebook_path) || undefined;
  // A command says what it is for (Bash's `description`) better than its own text does.
  const target = path ? baseName(path) : short(str(input.description) || tidyCommand(str(input.command), root) || str(input.pattern) || "");
  return { id: str(block.id) || newId("act"), kind, verb, target, path, done: false };
}

function codexActivity(item: Json, done: boolean, root: string): Activity | null {
  const id = str(item.id) || newId("act");
  switch (str(item.type)) {
    case "command_execution":
      return { id, kind: "run", verb: "Run", target: short(tidyCommand(str(item.command), root)), done };
    case "file_change": {
      const changes = Array.isArray(item.changes) ? item.changes.map(obj).filter((c): c is Json => !!c) : [];
      const paths = changes.map((c) => str(c.path)).filter(Boolean);
      return { id, kind: "edit", verb: "Edit", target: paths.map(baseName).join(", "), path: paths[0], done };
    }
    case "web_search":
      return { id, kind: "search", verb: "Search", target: short(str(item.query)), done };
    case "mcp_tool_call":
      return { id, kind: "other", verb: str(item.tool) || "Tool", target: "", done };
    default:
      return null;
  }
}

const AGY_TOOLS: Record<string, [ActivityKind, string]> = {
  read_file: ["read", "Read"],
  view_file: ["read", "Read"],
  write_file: ["edit", "Write"],
  edit_file: ["edit", "Edit"],
  replace_file_content: ["edit", "Edit"],
  run_command: ["run", "Run"],
  grep_search: ["search", "Search"],
  find_by_name: ["search", "Find"],
  list_dir: ["search", "List"],
};

/** Antigravity: a `tool` step, ACTIVE then DONE, with its parameters in PascalCase. */
function antigravityActivity(update: Json, root: string): Activity {
  const name = str(update.tool_name);
  const params = obj(obj(update.tool_info)?.parameters) ?? {};
  const [kind, verb] = AGY_TOOLS[name] ?? ["other", name || "Tool"];
  const path = str(params.Path) || str(params.TargetFile) || str(params.AbsolutePath) || undefined;
  const target = kind !== "run" && path ? baseName(path) : short(tidyCommand(str(params.CommandLine), root) || str(params.Query) || str(params.Pattern) || (path ? baseName(path) : ""));
  return { id: `step-${String(update.step_index)}`, kind, verb, target, path: kind === "edit" ? path : undefined, done: str(update.state) === "DONE" };
}

const COPILOT_TOOLS: Record<string, [ActivityKind, string]> = {
  view: ["read", "Read"],
  create: ["edit", "Write"],
  edit: ["edit", "Edit"],
  str_replace_editor: ["edit", "Edit"],
  apply_patch: ["edit", "Edit"],
  bash: ["run", "Run"],
  shell: ["run", "Run"],
  rg: ["search", "Search"],
  grep: ["search", "Search"],
  glob: ["search", "Find"],
};

/** The files an apply_patch text adds, updates or deletes. */
export function patchedFiles(patch: string): string[] {
  return [...patch.matchAll(/^\*\*\* (?:Add|Update|Delete) File: (.+)$/gm)].map((m) => m[1].trim());
}

/** Copilot: `tool.execution_start`, whose arguments are an object, or the patch text for apply_patch. */
function copilotActivity(data: Json, root: string): Activity {
  const name = str(data.toolName);
  const [kind, verb] = COPILOT_TOOLS[name] ?? ["other", str(data.toolTitle) || name || "Tool"];
  const args = obj(data.arguments) ?? {};
  const patched = typeof data.arguments === "string" ? patchedFiles(data.arguments) : [];
  const path = str(args.path) || patched[0] || undefined;
  const target = patched.length ? patched.map(baseName).join(", ") : path ? baseName(path) : short(str(args.description) || tidyCommand(str(args.command), root) || str(args.pattern) || "");
  return { id: str(data.toolCallId) || newId("act"), kind, verb, target, path: kind === "edit" ? path : undefined, done: false };
}

function upsert(list: Activity[], a: Activity): Activity[] {
  const i = list.findIndex((x) => x.id === a.id);
  if (i < 0) return [...list, a];
  const next = list.slice();
  next[i] = { ...list[i], ...a, target: a.target || list[i].target };
  return next;
}

/**
 * `msg` after one live event of the coding CLI. Text the CLI says along the
 * way replaces the reply's text until the turn's result arrives; a tool call
 * is added to the activity and marked done when its result comes back.
 * Events of neither CLI's shape leave the message as it is. `root` is the
 * folder the turn works in, which commands are shown relative to.
 */
export function applyAgentEvent(msg: Message, event: unknown, root = ""): Message {
  const ev = obj(event);
  if (!ev) return msg;
  const type = str(ev.type);

  // Claude Code: stream-json.
  if (type === "assistant" || type === "user") {
    const content = obj(ev.message)?.content;
    if (!Array.isArray(content)) return msg;
    let next = msg;
    for (const raw of content) {
      const block = obj(raw);
      if (!block) continue;
      const kind = str(block.type);
      if (type === "assistant" && kind === "text" && str(block.text).trim()) {
        next = { ...next, text: str(block.text) };
      } else if (type === "assistant" && kind === "tool_use") {
        next = { ...next, activities: upsert(next.activities, claudeActivity(block, root)) };
      } else if (type === "user" && kind === "tool_result") {
        const id = str(block.tool_use_id);
        next = { ...next, activities: next.activities.map((a) => (a.id === id ? { ...a, done: true } : a)) };
      }
    }
    return next;
  }

  // Codex: exec --json.
  if (type === "item.started" || type === "item.updated" || type === "item.completed") {
    const item = obj(ev.item);
    if (!item) return msg;
    if (str(item.type) === "agent_message") {
      return type === "item.completed" && str(item.text).trim() ? { ...msg, text: str(item.text) } : msg;
    }
    const a = codexActivity(item, type === "item.completed", root);
    return a ? { ...msg, activities: upsert(msg.activities, a) } : msg;
  }

  // Copilot: --output-format json.
  const data = obj(ev.data);
  if (type === "tool.execution_start" && data) return { ...msg, activities: upsert(msg.activities, copilotActivity(data, root)) };
  if (type === "tool.execution_complete" && data) {
    const id = str(data.toolCallId);
    return { ...msg, activities: msg.activities.map((a) => (a.id === id ? { ...a, done: true } : a)) };
  }
  if (type === "assistant.message" && data && ev.ephemeral !== true) {
    return str(data.content).trim() ? { ...msg, text: str(data.content), stream: undefined } : msg;
  }

  // Antigravity: --output-format stream-json.
  const update = str(ev.event) === "step_update" ? obj(ev.step_update) : null;
  if (update) {
    const step = `step-${String(update.step_index)}`;
    if (str(update.step_type) === "tool") return { ...msg, activities: upsert(msg.activities, antigravityActivity(update, root)) };
    // What it says arrives in parts: the parts of one step add up, a new step starts over.
    if (str(update.step_type) === "agent_response" && str(update.text_delta)) {
      return { ...msg, text: (msg.stream === step ? msg.text : "") + str(update.text_delta), stream: step };
    }
  }
  return msg;
}

/**
 * `msg` after one line of output that is not an event: a CLI that prints
 * plain text (Devin) is saying its answer, line by line.
 */
export function applyAgentText(msg: Message, line: string): Message {
  return { ...msg, text: msg.stream === "text" ? `${msg.text}\n${line}` : line, stream: "text" };
}

/** The files a turn changed, newest last, each once. */
export function editedPaths(msg: Message): string[] {
  const out: string[] = [];
  for (const a of msg.activities) {
    if (a.kind !== "edit" || !a.path) continue;
    const i = out.indexOf(a.path);
    if (i >= 0) out.splice(i, 1);
    out.push(a.path);
  }
  return out;
}

/** What a step of chat.mh is doing, in the user's terms. */
export function phaseLabel(phase: string | undefined): string {
  switch (phase) {
    case "Check":
      return "Checking with mhl lint";
    case "Repair":
      return "Fixing what lint reported";
    default:
      return "Working";
  }
}

// ------------------------------------------------------------ persistence

const KEY = "mhl-studio.sessions";
const MAX_SESSIONS = 60;

/** Sessions as saved: a turn that was running when the app closed reads as cancelled. */
export function parseSessions(raw: string | null): Session[] {
  if (!raw) return [];
  try {
    const list = JSON.parse(raw) as unknown;
    if (!Array.isArray(list)) return [];
    return list
      .map(obj)
      .filter((s): s is Json => !!s && typeof s.id === "string" && Array.isArray(s.messages))
      .map((s) => {
        const session = s as unknown as Session;
        return {
          ...session,
          agent: savedAgent(s),
          thread: str(session.thread),
          messages: session.messages.map((m) =>
            m.status === "running" ? { ...m, status: "cancelled" as const, activities: m.activities.map((a) => ({ ...a, done: true })) } : m,
          ),
        };
      });
  } catch {
    return [];
  }
}

/** A saved session's agent; one saved before the picker had five named its `engine`, capitalized. */
function savedAgent(s: Json): AgentId {
  const id = (str(s.agent) || str(s.engine)).toLowerCase();
  return isAgentId(id) ? id : "codex";
}

/** The earlier messages a CLI that keeps no session is told, as chat.mh's History reads them. */
export function historyJson(messages: Message[], limit = 20): string {
  const past = messages.filter((m) => m.text.trim() && m.status !== "running").slice(-limit);
  return past.length ? JSON.stringify(past.map((m) => ({ role: m.role, text: m.text }))) : "";
}

/** The newest sessions, as stored: empty ones are not worth keeping. */
export function serializeSessions(sessions: Session[]): string {
  const keep = sessions
    .filter((s) => s.messages.length > 0)
    .sort((a, b) => b.updated - a.updated)
    .slice(0, MAX_SESSIONS);
  return JSON.stringify(keep);
}

export function loadSessions(): Session[] {
  try {
    return parseSessions(localStorage.getItem(KEY));
  } catch {
    return [];
  }
}

export function saveSessions(sessions: Session[]) {
  try {
    localStorage.setItem(KEY, serializeSessions(sessions));
  } catch {
    /* storage unavailable or full: the conversation stays in memory */
  }
}

/** Sessions grouped by folder, the folder of the newest session first. */
export function groupByRoot(sessions: Session[]): { root: string; sessions: Session[] }[] {
  const groups = new Map<string, Session[]>();
  for (const s of [...sessions].sort((a, b) => b.updated - a.updated)) {
    const g = groups.get(s.root);
    if (g) g.push(s);
    else groups.set(s.root, [s]);
  }
  return [...groups].map(([root, list]) => ({ root, sessions: list }));
}

/** "now", "5 min ago", "3 h ago", "2 d ago", "4 wk ago". */
export function ago(then: number, now = Date.now()): string {
  const min = Math.floor((now - then) / 60000);
  if (min < 1) return "now";
  if (min < 60) return `${min} min ago`;
  const h = Math.floor(min / 60);
  if (h < 24) return `${h} h ago`;
  const d = Math.floor(h / 24);
  if (d < 14) return `${d} d ago`;
  return `${Math.floor(d / 7)} wk ago`;
}
