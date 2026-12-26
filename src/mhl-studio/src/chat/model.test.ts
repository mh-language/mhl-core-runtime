import { describe, expect, it } from "vitest";
import { ago, applyAgentEvent, applyAgentText, historyJson, patchedFiles, tidyCommand, unwrapShell, editedPaths, groupByRoot, parseSessions, serializeSessions, titleOf, type Message, type Session } from "./model";

const reply = (): Message => ({ id: "m", role: "assistant", text: "", status: "running", activities: [] });

describe("applyAgentEvent", () => {
  it("follows Claude Code's tool calls and their results", () => {
    let m = applyAgentEvent(reply(), {
      type: "assistant",
      message: {
        content: [
          { type: "text", text: "I'll write the workflow." },
          { type: "tool_use", id: "t1", name: "Write", input: { file_path: "/work/flows/review.mh", content: "…" } },
        ],
      },
    });
    expect(m.text).toBe("I'll write the workflow.");
    expect(m.activities).toEqual([{ id: "t1", kind: "edit", verb: "Write", target: "review.mh", path: "/work/flows/review.mh", done: false }]);

    m = applyAgentEvent(m, { type: "assistant", message: { content: [{ type: "tool_use", id: "t2", name: "Bash", input: { command: "/app/mhl  lint ." } }] } });
    m = applyAgentEvent(m, { type: "user", message: { content: [{ type: "tool_result", tool_use_id: "t1" }] } });
    expect(m.activities.map((a) => [a.verb, a.target, a.done])).toEqual([
      ["Write", "review.mh", true],
      ["Run", "mhl lint .", false],
    ]);
  });

  it("follows Codex's items, started then completed", () => {
    let m = applyAgentEvent(reply(), { type: "item.started", item: { id: "i1", type: "command_execution", command: "ls" } });
    expect(m.activities[0]).toMatchObject({ verb: "Run", target: "ls", done: false });
    m = applyAgentEvent(m, { type: "item.completed", item: { id: "i1", type: "command_execution", command: "ls" } });
    m = applyAgentEvent(m, { type: "item.completed", item: { id: "i2", type: "file_change", changes: [{ path: "a.mh", kind: "add" }, { path: "lib/b.mh", kind: "update" }] } });
    m = applyAgentEvent(m, { type: "item.completed", item: { id: "i3", type: "agent_message", text: "Done." } });
    expect(m.activities.map((a) => [a.target, a.done])).toEqual([
      ["ls", true],
      ["a.mh, b.mh", true],
    ]);
    expect(m.text).toBe("Done.");
  });

  it("follows Antigravity's tool steps and adds up what it says", () => {
    const tool = (state: string) => ({ event: "step_update", step_update: { step_index: 2, state, step_type: "tool", tool_name: "run_command", tool_info: { parameters: { CommandLine: 'MHL=/opt/x/mhl-darwin && cd /work && "$MHL" lint .' } } } });
    let m = applyAgentEvent(reply(), tool("ACTIVE"), "/work");
    expect(m.activities).toEqual([{ id: "step-2", kind: "run", verb: "Run", target: "mhl lint .", path: undefined, done: false }]);
    m = applyAgentEvent(m, tool("DONE"), "/work");
    m = applyAgentEvent(m, { event: "step_update", step_update: { step_index: 3, state: "DONE", step_type: "tool", tool_name: "write_file", tool_info: { parameters: { Path: "/work/hello.mh" } } } }, "/work");
    expect(m.activities.map((a) => [a.verb, a.target, a.path, a.done])).toEqual([
      ["Run", "mhl lint .", undefined, true],
      ["Write", "hello.mh", "/work/hello.mh", true],
    ]);
    const say = (i: number, text: string) => ({ event: "step_update", step_update: { step_index: i, state: "ACTIVE", step_type: "agent_response", text_delta: text } });
    m = applyAgentEvent(applyAgentEvent(m, say(4, "Reading ")), say(4, "the skills."));
    expect(m.text).toBe("Reading the skills.");
    expect(applyAgentEvent(m, say(9, "Done.")).text).toBe("Done.");
  });

  it("follows Copilot's tool executions, a patch included", () => {
    let m = applyAgentEvent(reply(), { type: "tool.execution_start", data: { toolCallId: "c1", toolName: "view", toolTitle: "Viewing file", arguments: { path: "/skills/mhl-language/SKILL.md" } } });
    m = applyAgentEvent(m, { type: "tool.execution_start", data: { toolCallId: "c2", toolName: "apply_patch", arguments: "*** Begin Patch\n*** Add File: hello.mh\n+x\n*** Update File: lib/a.mh\n" } });
    m = applyAgentEvent(m, { type: "tool.execution_complete", data: { toolCallId: "c1", success: true } });
    m = applyAgentEvent(m, { type: "assistant.message", data: { content: "" } });
    m = applyAgentEvent(m, { type: "assistant.message", ephemeral: true, data: { content: "draft" } });
    m = applyAgentEvent(m, { type: "assistant.message", data: { content: "Done." } });
    expect(m.activities.map((a) => [a.verb, a.target, a.path, a.done])).toEqual([
      ["Read", "SKILL.md", undefined, true],
      ["Edit", "hello.mh, a.mh", "hello.mh", false],
    ]);
    expect(m.text).toBe("Done.");
    expect(patchedFiles("no patch here")).toEqual([]);
  });

  it("takes plain output as the answer, line by line", () => {
    let m = applyAgentText({ ...reply(), text: "earlier", stream: "step-1" }, "I will read the skills.");
    expect(m.text).toBe("I will read the skills.");
    m = applyAgentText(m, "Done.");
    expect(m.text).toBe("I will read the skills.\nDone.");
  });

  it("ignores anything else", () => {
    const m = reply();
    expect(applyAgentEvent(m, { type: "system", subtype: "init" })).toBe(m);
    expect(applyAgentEvent(m, "text")).toBe(m);
    expect(applyAgentEvent(m, { type: "item.completed", item: { type: "reasoning", text: "…" } })).toBe(m);
  });
});

describe("unwrapShell", () => {
  it("shows the command Codex ran, not the shell around it", () => {
    expect(unwrapShell("/bin/zsh -lc 'cat a.mh'")).toBe("cat a.mh");
    expect(unwrapShell('bash -c "ls -la"')).toBe("ls -la");
    expect(unwrapShell("mhl lint .")).toBe("mhl lint .");
  });
});

describe("tidyCommand", () => {
  const mhl = "/Applications/mhl studio.app/Contents/MacOS/mhl";
  it("drops the cd into the folder and names the runtime mhl", () => {
    expect(tidyCommand("cd /work/demo && M=/opt/x/binaries/mhl-aarch64-apple-darwin; $M lint . && $M test .", "/work/demo")).toBe("mhl lint . && mhl test .");
    expect(tidyCommand(`"${mhl.replace(/ /g, "-")}" new list`, "/work/demo")).toBe("mhl new list");
    expect(tidyCommand("/bin/zsh -lc 'cat /work/demo/flows/a.mh'", "/work/demo")).toBe("cat flows/a.mh");
  });
  it("leaves other commands alone", () => {
    expect(tidyCommand("ls -la", "/work/demo")).toBe("ls -la");
    expect(tidyCommand("cat /cache/skills/mhl-language/SKILL.md")).toBe("cat /cache/skills/mhl-language/SKILL.md");
    expect(tidyCommand("git status")).toBe("git status");
  });
});

describe("editedPaths", () => {
  it("lists each changed file once, the latest last", () => {
    const m = { ...reply(), activities: ["a.mh", "b.mh", "a.mh"].map((path, i) => ({ id: `${i}`, kind: "edit" as const, verb: "Edit", target: path, path, done: true })) };
    expect(editedPaths(m)).toEqual(["b.mh", "a.mh"]);
  });
});

describe("sessions", () => {
  const session = (id: string, root: string, updated: number, messages: Message[] = [{ ...reply(), role: "user", status: "done", text: "hi" }]): Session => ({
    id,
    title: id,
    root,
    agent: "claude",
    thread: "",
    messages,
    updated,
  });

  it("titles a session after its first line", () => {
    expect(titleOf("  Build a triage flow\nwith two agents")).toBe("Build a triage flow");
    expect(titleOf("x".repeat(80))).toHaveLength(48);
    expect(titleOf("  ")).toBe("New session");
  });

  it("drops empty sessions and reads a running turn back as cancelled", () => {
    const running = { ...reply(), activities: [{ id: "t", kind: "run" as const, verb: "Run", target: "ls", done: false }] };
    const raw = serializeSessions([session("a", "/w", 1, [running]), session("empty", "/w", 2, [])]);
    const back = parseSessions(raw);
    expect(back.map((s) => s.id)).toEqual(["a"]);
    expect(back[0].messages[0]).toMatchObject({ status: "cancelled", activities: [{ done: true }] });
  });

  it("reads a session saved under the old engine name", () => {
    const raw = JSON.stringify([{ id: "a", title: "t", root: "/w", engine: "Claude", thread: "x", messages: [], updated: 1 }, { id: "b", root: "/w", agent: "devin", messages: [], updated: 1 }, { id: "c", root: "/w", agent: "gpt", messages: [], updated: 1 }]);
    expect(parseSessions(raw).map((s) => s.agent)).toEqual(["claude", "devin", "codex"]);
  });

  it("tells a CLI without a session the last finished messages", () => {
    const m = (role: "user" | "assistant", text: string, status: Message["status"] = "done"): Message => ({ ...reply(), role, text, status });
    expect(historyJson([])).toBe("");
    expect(JSON.parse(historyJson([m("user", "a"), m("assistant", "b"), m("assistant", "", "failed"), m("user", "c")], 2))).toEqual([
      { role: "assistant", text: "b" },
      { role: "user", text: "c" },
    ]);
  });

  it("survives a corrupt store", () => {
    expect(parseSessions("{")).toEqual([]);
    expect(parseSessions('{"a":1}')).toEqual([]);
    expect(parseSessions(null)).toEqual([]);
  });

  it("groups by folder, newest first", () => {
    const groups = groupByRoot([session("old", "/a", 1), session("new", "/b", 3), session("mid", "/a", 2)]);
    expect(groups.map((g) => [g.root, g.sessions.map((s) => s.id)])).toEqual([
      ["/b", ["new"]],
      ["/a", ["mid", "old"]],
    ]);
  });

  it("says how long ago", () => {
    const now = 100 * 24 * 3600 * 1000;
    expect(ago(now - 20_000, now)).toBe("now");
    expect(ago(now - 5 * 60_000, now)).toBe("5 min ago");
    expect(ago(now - 3 * 3600_000, now)).toBe("3 h ago");
    expect(ago(now - 15 * 24 * 3600_000, now)).toBe("2 wk ago");
  });
});
