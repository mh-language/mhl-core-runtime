// Typed wrappers over the Tauri commands in src-tauri/src.
import { Channel, invoke } from "@tauri-apps/api/core";
import type { Graph, Inspection, RunEvent, RunResult } from "./types";
import type { CliModel } from "../chat/agents";
import type { AgentLimits } from "../chat/limits";

export const api = {
  /** The workspace's `.mh`/`.md` files and its folders (src-tauri/src/workspace.rs). */
  listFiles: (root: string) => invoke<{ files: string[]; dirs: string[]; unlisted: string[]; truncated: boolean }>("list_files", { root }),
  createDir: (path: string) => invoke<void>("create_dir", { path }),
  /** Moves/renames a file or folder; never overwrites (workspace.rs `rename_path`). */
  renamePath: (from: string, to: string) => invoke<void>("rename_path", { from, to }),
  /** Moves a file or folder to the system Trash. */
  deletePath: (path: string) => invoke<void>("delete_path", { path }),
  readFile: (path: string) => invoke<string>("read_file", { path }),
  writeFile: (path: string, contents: string) => invoke<void>("write_file", { path, contents }),
  createFile: (path: string, contents: string) => invoke<void>("create_file", { path, contents }),
  mhlVersion: () => invoke<string>("mhl_version"),
  /** `merged` shows each partial workflow whole (`mhl graph --merged`), from `root`'s fragments when given. */
  graph: (path: string, source: string, opts?: { merged?: boolean; root?: string | null }) =>
    invoke<Graph>("graph", { path, source, merged: opts?.merged ?? false, root: opts?.root ?? null }),
  inspect: (cwd: string, path: string, workflow: string | null, inputs: [string, string][]) =>
    invoke<Inspection>("inspect", { cwd, path, workflow, inputs }),
  /** Evaluates an expression against a saved file's declarations (src-tauri/src/mhl.rs `evaluate`). */
  evaluate: (cwd: string, path: string, expr: string) => invoke<RunResult>("evaluate", { cwd, path, expr }),
  runStart: (
    request: {
      cwd: string;
      path: string;
      workflow: string | null;
      inputs: [string, string][];
      resume: boolean;
      force: boolean;
      session?: string;
      /** With resume: the JSON answer to the gate the run paused at. */
      decision?: string;
      /** With resume: a stage of the stopped run to redo, from its first step. */
      from?: string;
      /** Call every agent again instead of reusing a cached reply (`--no-cache`). */
      noCache?: boolean;
    },
    onEvent: (ev: RunEvent) => void,
  ) => {
    const channel = new Channel<RunEvent>();
    channel.onmessage = onEvent;
    return invoke<number>("run_start", { request, onEvent: channel });
  },
  /**
   * One turn of the conversation: runs the studio's chat agent (agent/chat.mh)
   * on the vendored runtime, in `cwd` (src-tauri/src/chat.rs). Cancel it with
   * `runCancel`.
   */
  chatStart: (request: { cwd: string; message: string; agent: string; thread: string; model: string; effort: string; history: string }, onEvent: (ev: ChatEvent) => void) => {
    const channel = new Channel<ChatEvent>();
    channel.onmessage = onEvent;
    return invoke<number>("chat_start", { request, onEvent: channel });
  },
  /** The agents whose CLI is on the PATH the runtime inherits (src-tauri/src/agents.rs). */
  installedAgents: () => invoke<string[]>("installed_agents"),
  /** The models an agent's CLI offers, asked of the CLI itself. */
  agentModels: (agent: string) => invoke<CliModel[]>("agent_models", { agent }),
  /** How much of the account's quota an agent has used (src-tauri/src/limits.rs); never fails. */
  agentLimits: (agent: string) => invoke<AgentLimits>("agent_limits", { agent }),
  runCancel: (id: number, force: boolean) => invoke<void>("run_cancel", { id, force }),
  /** Where each named CLI is on the (login-shell) PATH; absent ones are left out (shellenv.rs). */
  findClis: (names: string[]) => invoke<Record<string, string>>("find_clis", { names }),
  lspStart: (cwd: string) => invoke<void>("lsp_start", { cwd }),
  lspSend: (message: string) => invoke<void>("lsp_send", { message }),
  lspStop: () => invoke<void>("lsp_stop"),
  /**
   * Serves the workspace with `mhl serve mcp` (src-tauri/src/mcp.rs), over
   * stdio or HTTP; the server's messages and log arrive on `onEvent`.
   */
  mcpStart: (request: { cwd: string; transport: "stdio" | "http"; token?: string }, onEvent: (ev: McpEvent) => void) => {
    const channel = new Channel<McpEvent>();
    channel.onmessage = onEvent;
    return invoke<{ url: string | null }>("mcp_start", { request, onEvent: channel });
  },
  /** One JSON-RPC line to a stdio server. */
  mcpSend: (message: string) => invoke<void>("mcp_send", { message }),
  /** One request to the HTTP server; the bearer token is added by the backend. */
  mcpHttp: (method: "GET" | "POST" | "DELETE", path: string, headers: [string, string][], body: string) =>
    invoke<{ status: number; headers: [string, string][]; body: string }>("mcp_http", { method, path, headers, body }),
  mcpStop: () => invoke<void>("mcp_stop"),
};

/** A turn's events: the run's own, plus each line the coding CLI streams (`agent`). */
export type ChatEvent = RunEvent | { type: "agent"; event?: unknown; text?: string };

/** What `mhl serve mcp` sends the studio: a stdio protocol message, a log line, or its exit (always last). */
export type McpEvent = { type: "message"; text: string } | { type: "log"; text: string } | { type: "exit" };

export function joinPath(root: string, rel: string): string {
  const sep = root.includes("\\") && !root.includes("/") ? "\\" : "/";
  return root.replace(/[\\/]+$/, "") + sep + rel.split("/").join(sep);
}

export function fileUri(path: string): string {
  const p = path.replace(/\\/g, "/");
  return "file://" + (p.startsWith("/") ? "" : "/") + p.split("/").map(encodeURIComponent).join("/");
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
