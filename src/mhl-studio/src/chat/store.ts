// The conversation's state and its one action that matters: `send`, which
// runs a turn of the chat agent (agent/chat.mh on the vendored runtime, via
// src-tauri/src/chat.rs) and folds its events into the reply being written.
import { create } from "zustand";
import { api, errorText, joinPath, type ChatEvent } from "../lib/api";
import { loadFolder, openFolder, syncFromDisk, toast } from "../app/controller";
import { get as app } from "../app/store";
import { AGENTS, effortFor, isAgentId, type AgentId, type CliModel } from "./agents";
import { applyAgentEvent, applyAgentText, editedPaths, historyJson, loadSessions, newId, saveSessions, titleOf, type Message, type Session } from "./model";

const SETTINGS = "mhl-studio.chat";

/** What the composer remembers between launches. */
interface Settings {
  /** The coding CLI that writes the code. */
  agent: AgentId;
  /** The model chosen for each agent; "" is the CLI's default. */
  model: Record<AgentId, string>;
  /** The effort chosen for each agent; "" is the CLI's default. */
  effort: Record<AgentId, string>;
  previewOpen: boolean;
}

export type PreviewView = "design" | "code";

export interface ChatState extends Settings {
  sessions: Session[];
  activeId: string | null;
  /** The run id of the turn in flight. */
  runId: number | null;
  /** The session that turn belongs to. */
  runSession: string | null;
  cancelling: boolean;
  previewView: PreviewView;
  /** The agents whose CLI is installed; null until known, or when it cannot be found out. */
  installed: string[] | null;
  /** Each agent's models, as its CLI lists them: loading, the list, or why it did not come. */
  models: Partial<Record<AgentId, CliModel[] | "loading" | { error: string }>>;
}

function loadSettings(): Settings {
  const empty = () => Object.fromEntries(AGENTS.map((a) => [a.value, ""])) as Record<AgentId, string>;
  const base: Settings = { agent: "codex", model: empty(), effort: empty(), previewOpen: true };
  const strings = (v: unknown) => Object.fromEntries(Object.entries((v ?? {}) as Record<string, unknown>).filter(([k, x]) => isAgentId(k) && typeof x === "string"));
  try {
    const saved = JSON.parse(localStorage.getItem(SETTINGS) ?? "{}") as Partial<Settings>;
    return {
      agent: isAgentId(saved.agent) ? saved.agent : base.agent,
      model: { ...base.model, ...strings(saved.model) },
      effort: { ...base.effort, ...strings(saved.effort) },
      previewOpen: saved.previewOpen ?? true,
    };
  } catch {
    return base;
  }
}

export const useChat = create<ChatState>(() => ({
  ...loadSettings(),
  sessions: loadSessions(),
  activeId: null,
  runId: null,
  runSession: null,
  cancelling: false,
  previewView: "design",
  installed: null,
  models: {},
}));

const set = useChat.setState;
const get = useChat.getState;

useChat.subscribe((s, prev) => {
  if (s.sessions !== prev.sessions) saveSessions(s.sessions);
  if (s.agent !== prev.agent || s.model !== prev.model || s.effort !== prev.effort || s.previewOpen !== prev.previewOpen) {
    try {
      localStorage.setItem(SETTINGS, JSON.stringify({ agent: s.agent, model: s.model, effort: s.effort, previewOpen: s.previewOpen }));
    } catch {
      /* storage unavailable */
    }
  }
});

export function activeSession(s: ChatState = get()): Session | null {
  return s.sessions.find((x) => x.id === s.activeId) ?? null;
}

export function setPreview(patch: Partial<Pick<ChatState, "previewOpen" | "previewView">>) {
  set(patch);
}

export function setModel(model: string) {
  set((s) => ({ model: { ...s.model, [s.agent]: model.trim() } }));
}

export function setEffort(effort: string) {
  set((s) => ({ effort: { ...s.effort, [s.agent]: effort } }));
}

/**
 * Picks the coding CLI. The open session moves to it too: a CLI session
 * belongs to the CLI that made it, so the next message starts over there,
 * told the conversation so far (the files are still in the folder).
 */
export function setAgent(agent: AgentId) {
  set((s) => ({
    agent,
    sessions: s.sessions.map((x) => (x.id === s.activeId && x.agent !== agent ? { ...x, agent, thread: "" } : x)),
  }));
  void loadModels(agent);
}

/** Finds out which agents are installed; unknown (null) when that fails, and then all are offered. */
export async function loadInstalled() {
  try {
    set({ installed: await api.installedAgents() });
  } catch {
    set({ installed: null });
  }
}

/** Asks `agent`'s CLI for its models, once (`force` asks again). */
export async function loadModels(agent: AgentId, force = false) {
  const known = get().models[agent];
  if (known === "loading" || (known && !force && Array.isArray(known))) return;
  set((s) => ({ models: { ...s.models, [agent]: "loading" } }));
  try {
    const list = await api.agentModels(agent);
    set((s) => ({ models: { ...s.models, [agent]: list } }));
  } catch (e) {
    set((s) => ({ models: { ...s.models, [agent]: { error: errorText(e) } } }));
  }
}

/** The agent in use can run here: installed, or what is installed is unknown. */
export function agentAvailable(s: ChatState = get()): boolean {
  return s.installed === null || s.installed.includes(s.agent);
}

/** An empty conversation; it becomes a session with its first message. */
export function newSession() {
  set({ activeId: null });
}

/** Opens a session, and its folder when another one is open. */
export async function openSession(id: string) {
  const s = get().sessions.find((x) => x.id === id);
  if (!s) return;
  if (s.root !== app().root) {
    try {
      await loadFolder(s.root);
    } catch (e) {
      toast("error", `Could not open ${s.root}: ${errorText(e)}`);
      return;
    }
  }
  set({ activeId: id, agent: s.agent });
}

export function deleteSession(id: string) {
  if (get().runSession === id) return;
  set((s) => ({ sessions: s.sessions.filter((x) => x.id !== id), activeId: s.activeId === id ? null : s.activeId }));
}

function patchSession(id: string, f: (s: Session) => Session) {
  set((s) => ({ sessions: s.sessions.map((x) => (x.id === id ? f(x) : x)) }));
}

/** Changes the reply being written (the session's last message). */
function patchReply(id: string, f: (m: Message) => Message) {
  patchSession(id, (s) => {
    const last = s.messages[s.messages.length - 1];
    if (!last || last.role !== "assistant") return s;
    return { ...s, messages: [...s.messages.slice(0, -1), f(last)], updated: Date.now() };
  });
}

/** A path the CLI named, absolute: Codex names files relative to the folder. */
function absolute(root: string, path: string): string {
  return /^([/\\]|[A-Za-z]:[/\\])/.test(path) ? path : joinPath(root, path);
}

let syncTimer: ReturnType<typeof setTimeout> | undefined;

/** Redraws the preview from disk shortly after the agent changed something. */
function scheduleSync(root: string, reply: Message | undefined) {
  clearTimeout(syncTimer);
  syncTimer = setTimeout(() => {
    if (app().root !== root) return;
    const mh = reply ? editedPaths(reply).filter((p) => /\.mhl?$/i.test(p)) : [];
    const last = mh[mh.length - 1];
    void syncFromDisk(last ? absolute(root, last) : null);
  }, 350);
}

function replyOf(id: string): Message | undefined {
  const s = get().sessions.find((x) => x.id === id);
  return s?.messages[s.messages.length - 1];
}

/**
 * Sends `text` as the next message of the open session (a new one when none
 * is open, or the open one belongs to another folder) and runs the turn.
 * Asks for a folder first when none is open. Returns false when nothing was
 * sent.
 */
export async function send(text: string): Promise<boolean> {
  const message = text.trim();
  if (!message || get().runSession !== null) return false;
  if (!app().root) await openFolder();
  const root = app().root;
  if (!root) return false;

  if (!agentAvailable()) {
    toast("error", "Choose an agent that is installed on this computer first.");
    return false;
  }
  const { agent, model, effort } = get();
  let session = activeSession();
  if (!session || session.root !== root) {
    session = { id: newId("s"), title: titleOf(message), root, agent, thread: "", messages: [], updated: Date.now() };
    set((s) => ({ sessions: [session!, ...s.sessions], activeId: session!.id }));
  }
  const id = session.id;
  // What a CLI that keeps no session is told of the conversation; one that does ignores it.
  const history = historyJson(session.messages);
  const user: Message = { id: newId("m"), role: "user", text: message, status: "done", activities: [] };
  const reply: Message = { id: newId("m"), role: "assistant", text: "", status: "running", activities: [], phase: "Write" };
  patchSession(id, (s) => ({ ...s, agent, messages: [...s.messages, user, reply], updated: Date.now() }));

  const stderr: string[] = [];
  const onEvent = (ev: ChatEvent) => {
    switch (ev.type) {
      case "step_start":
        patchReply(id, (m) => ({ ...m, phase: ev.step }));
        if (ev.step === "Check") scheduleSync(root, replyOf(id));
        break;
      case "agent": {
        if (ev.event === undefined) {
          if (typeof ev.text === "string") patchReply(id, (m) => applyAgentText(m, ev.text!));
          break;
        }
        const before = replyOf(id);
        patchReply(id, (m) => applyAgentEvent(m, ev.event, root));
        const after = replyOf(id);
        const finished = (m?: Message) => m?.activities.filter((a) => a.done && (a.kind === "edit" || a.kind === "run")).length ?? 0;
        if (finished(after) > finished(before)) scheduleSync(root, after);
        break;
      }
      case "stderr":
        stderr.push(ev.text);
        if (stderr.length > 30) stderr.shift();
        break;
      case "result": {
        const out = ev.vars ?? {};
        if (ev.ok) {
          const thread = typeof out.thread === "string" ? out.thread : "";
          patchSession(id, (s) => ({ ...s, thread: thread || s.thread }));
          patchReply(id, (m) => ({
            ...m,
            status: "done",
            text: typeof out.reply === "string" && out.reply.trim() ? out.reply : m.text,
            stream: undefined,
            problems: typeof out.problems === "string" && out.problems ? out.problems : undefined,
          }));
        } else {
          const cancelled = get().cancelling || ev.kind === "cancelled";
          patchReply(id, (m) => ({ ...m, status: cancelled ? "cancelled" : "failed", error: cancelled ? undefined : (ev.error ?? "The turn failed.") }));
        }
        break;
      }
      case "exit": {
        const cancelled = get().cancelling;
        patchReply(id, (m) => {
          const done = { ...m, phase: undefined, activities: m.activities.map((a) => ({ ...a, done: true })) };
          if (m.status !== "running") return done;
          return cancelled ? { ...done, status: "cancelled" } : { ...done, status: "failed", error: stderr.join("\n").trim() || `The chat agent stopped (exit code ${ev.code}).` };
        });
        set({ runId: null, runSession: null, cancelling: false });
        scheduleSync(root, replyOf(id));
        break;
      }
    }
  };

  try {
    set({ runSession: id, cancelling: false });
    const chosen = model[agent].trim();
    const request = { cwd: root, message, agent, thread: session.agent === agent ? session.thread : "", model: chosen, effort: effortFor(agent, chosen, effort[agent]), history };
    const runId = await api.chatStart(request, onEvent);
    // A turn that already ended (exit seen) must not be marked running again.
    if (get().runSession === id) set({ runId });
  } catch (e) {
    patchReply(id, (m) => ({ ...m, status: "failed", phase: undefined, error: errorText(e) }));
    set({ runId: null, runSession: null });
  }
  return true;
}

/** Stops the turn in flight; a second call kills it. */
export async function cancel() {
  const { runId, cancelling } = get();
  if (runId === null) return;
  set({ cancelling: true });
  try {
    await api.runCancel(runId, cancelling);
  } catch {
    /* it ended on its own */
  }
}
