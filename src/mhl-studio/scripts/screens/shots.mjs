// The site's screenshots of mhl studio, taken from the app itself (./host.mjs)
// on the demo project (./demo/support-desk). Run from src/mhl-studio:
//
//   npm run sidecar && npx vite build
//   PLAYWRIGHT=<node_modules/playwright> node scripts/screens/shots.mjs [name ...]
//
// With names, only those screens are written. See ./README.md.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { open, STUDIO } from "./host.mjs";

const DEMO = path.join(STUDIO, "scripts/screens/demo/support-desk");
const OUT = path.resolve(STUDIO, "../../docs/site/assets/studio");
const only = new Set(process.argv.slice(2));
const wanted = (name) => only.size === 0 || only.has(name);
const written = [];
const failed = [];

/** The demo, copied: a screen never edits the repository's own files. */
function project() {
  const dir = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "mhl-screens-")), "support-desk");
  fs.cpSync(DEMO, dir, { recursive: true });
  return dir;
}

/**
 * Writes the page as `<name>.webp` (and the PNG too when `png` names one).
 * `clip` keeps one part of the window: a rectangle in CSS pixels.
 */
async function shot(app, name, png, clip) {
  if (!wanted(name)) return;
  const tmp = path.join(os.tmpdir(), `mhl-screen-${name}.png`);
  await app.page.waitForTimeout(350);
  await app.shot(tmp, clip);
  fs.mkdirSync(OUT, { recursive: true });
  execFileSync("cwebp", ["-quiet", "-q", "88", tmp, "-o", path.join(OUT, `${name}.webp`)]);
  if (png) fs.copyFileSync(tmp, png);
  fs.rmSync(tmp);
  written.push(name);
}

/** One step of a scene: a failure is reported and the scene goes on. */
async function step(what, fn) {
  try {
    await fn();
  } catch (e) {
    failed.push(`${what}: ${String(e).split("\n")[0]}`);
  }
}

const SESSION = {
  id: "demo",
  title: "Triage support tickets and ask a human before urgent replies",
  agent: "claude",
  thread: "demo",
  messages: [
    {
      id: "m1",
      role: "user",
      status: "done",
      activities: [],
      text: "Triage support tickets: score the urgency, draft a reply with two agents in parallel, and ask a human before sending an urgent one.",
    },
    {
      id: "m2",
      role: "assistant",
      status: "done",
      text: [
        "Done. `SupportTriage` scores each ticket, answers a calm one at once and drafts an urgent one twice, in parallel. `Approve` pauses for a typed decision: approve, revise or reject.",
        "",
        "- `support_triage.mh` holds the workflow and its tests",
        "- `tools/tickets.mh` holds the scoring rules",
        "- `agents/assistants.mh` holds the two drafters",
        "- `types.mh` holds the shared types",
        "",
        "`mhl lint` reports no problems and the 9 assertions pass.",
      ].join("\n"),
      activities: [
        { id: "a1", kind: "read", verb: "Read", target: "mhl-guidelines/SKILL.md", done: true },
        { id: "a2", kind: "edit", verb: "Write", target: "types.mh", path: "types.mh", done: true },
        { id: "a3", kind: "edit", verb: "Write", target: "tools/tickets.mh", path: "tools/tickets.mh", done: true },
        { id: "a4", kind: "edit", verb: "Write", target: "agents/assistants.mh", path: "agents/assistants.mh", done: true },
        { id: "a5", kind: "edit", verb: "Write", target: "support_triage.mh", path: "support_triage.mh", done: true },
        { id: "a6", kind: "run", verb: "Run", target: "mhl lint . && mhl test .", done: true },
      ],
    },
    {
      id: "m3",
      role: "user",
      status: "done",
      activities: [],
      text: "Let the caller skip the human: an input that sends the reply without asking. And the decision should be able to hold the reply until a given time.",
    },
    {
      id: "m4",
      role: "assistant",
      status: "done",
      text: [
        "Both are in.",
        "",
        "- `auto_send: bool = false` is a new input. When it is `true`, `Approve` no longer pauses and the reply goes straight to `Send`.",
        "- `Review` has a new optional field, `send_at: datetime`. A form shows it with a calendar, and a value that is not a date and time is refused before the run resumes.",
        "",
        "I added a test for the `auto_send` path. `mhl lint` reports no problems and the 9 assertions pass.",
      ].join("\n"),
      activities: [
        { id: "b1", kind: "read", verb: "Read", target: "support_triage.mh", path: "support_triage.mh", done: true },
        { id: "b2", kind: "edit", verb: "Edit", target: "types.mh", path: "types.mh", done: true },
        { id: "b3", kind: "edit", verb: "Edit", target: "support_triage.mh", path: "support_triage.mh", done: true },
        { id: "b4", kind: "run", verb: "Run", target: "mhl lint . && mhl test .", done: true },
      ],
    },
  ],
};

const AGENTS = {
  agents: ["claude", "codex"],
  models: { claude: [{ id: "claude-fable-5-2", label: "Fable 5.2" }] },
};

/** A row of the MCP form, by its key. */
const row = (p, key) => p.locator(".mcp-kv > tbody > tr").filter({ has: p.locator("td:first-child", { hasText: new RegExp(`^${key}`) }) });
const node = (p, name) => p.locator(".react-flow__node").filter({ has: p.locator(".node-name", { hasText: new RegExp(`^${name}$`) }) }).first();

async function fillForm(p, app, { autoSend }) {
  await step("ticket", () => row(p, "ticket").locator("input").fill("URGENT: I was charged twice for order 1042"));
  await step("channel", () => row(p, "channel").locator("select").selectOption("Chat"));
  const customer = row(p, "customer").locator(".mcp-object-row");
  await step("customer.name", () => customer.nth(0).locator("input").fill("Ada Lovelace"));
  await step("customer.plan", () => customer.nth(1).locator("select").selectOption("Team"));
  await step("customer.since", () => customer.nth(2).locator("input").first().fill("2024-03-18"));
  app.answerDialog(["/Users/ada/Downloads/invoice-1042.pdf", "/Users/ada/Downloads/bank-statement.png"]);
  await step("attachments", () => row(p, "attachments").getByText("Choose files").click());
  await step("order", () => row(p, "order").locator("input").fill("https://shop.example.com/orders/1042"));
  await step("boost", () => row(p, "boost").locator("input").fill("1"));
  await step("due", () => row(p, "due").locator("input").first().fill("2026-01-31T18:00:00Z"));
  if (autoSend) await step("auto_send", () => row(p, "auto_send").getByText("true", { exact: true }).click());
}

/** Chat, the Designer and the Packages dialog. */
async function design() {
  const dir = project();
  const app = await open(dir, {
    ...AGENTS,
    storage: {
      "mhl-studio.sessions": JSON.stringify([{ ...SESSION, root: dir, updated: Date.now() }]),
      // The conversation alone: the preview beside it is closed.
      "mhl-studio.chat": JSON.stringify({ agent: "claude", model: {}, effort: {}, previewOpen: false }),
    },
  });
  const p = app.page;
  await p.waitForTimeout(1500);
  await step("open the session", () => p.getByText(SESSION.title.slice(0, 24)).first().click());
  await p.waitForTimeout(2500);
  await step("show what the first turn did", () => p.getByText(/^6 steps/).click());
  await shot(app, "chat");

  await p.getByText("Designer", { exact: true }).click();
  await p.waitForTimeout(600);
  await p.getByText("support_triage.mh").first().click();
  await p.waitForTimeout(3000);
  await step("fold the imports", () => p.getByRole("button", { name: /^Imports/ }).click());
  await step("fit", () => p.locator('button[title^="Fit the whole diagram"]').click());
  await p.waitForTimeout(900);
  await shot(app, "designer", path.resolve(OUT, "../mhl-studio.png"));

  await step("select Classify", () => node(p, "Classify").locator(".node-name").click());
  await shot(app, "choice");
  await step("select Draft", () => p.locator(".react-flow__node").filter({ hasText: "Parallel" }).first().click({ position: { x: 40, y: 14 } }));
  await shot(app, "parallel");

  await step("open Packages", () => p.locator('button[title^="Packages"]').click());
  await p.waitForTimeout(2500);
  await shot(app, "packages");
  await app.close();
}

/** The smallest rectangle that holds every element given, with a margin, inside the window. */
async function around(p, locators, { pad = 0, maxHeight } = {}) {
  const boxes = (await Promise.all(locators.map((l) => l.first().boundingBox()))).filter(Boolean);
  if (!boxes.length) throw new Error("around: nothing to clip to");
  const view = p.viewportSize();
  const x = Math.max(0, Math.min(...boxes.map((b) => b.x)) - pad);
  const y = Math.max(0, Math.min(...boxes.map((b) => b.y)) - pad);
  const right = Math.min(view.width, Math.max(...boxes.map((b) => b.x + b.width)) + pad);
  const bottom = Math.min(view.height, Math.max(...boxes.map((b) => b.y + b.height)) + pad);
  const height = Math.min(bottom - y, maxHeight ?? Infinity);
  return { x: Math.round(x), y: Math.round(y), width: Math.round(right - x), height: Math.round(height) };
}

/** The middle of `word` where the editor shows it, on the first visible line that contains `onLine`. */
function wordAt(p, word, onLine) {
  return p.evaluate(
    ([w, on]) => {
      for (const line of document.querySelectorAll(".monaco-editor .view-line")) {
        if (!line.textContent.includes(on)) continue;
        const walker = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
        for (let n = walker.nextNode(); n; n = walker.nextNode()) {
          const at = n.textContent.indexOf(w);
          if (at < 0) continue;
          const range = document.createRange();
          range.setStart(n, at);
          range.setEnd(n, at + w.length);
          const r = range.getBoundingClientRect();
          return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
        }
      }
      return null;
    },
    [word, onLine],
  );
}

/** The Designer's menus, drags, hovers and the tool builder: parts of the window, not the whole of it. */
async function details() {
  const dir = project();
  fs.mkdirSync(path.join(dir, "prompts"));
  fs.writeFileSync(path.join(dir, "prompts/reply.prompt.md"), "Write a short, kind reply to this support ticket:\n\n${ticket}\n");
  const app = await open(dir, { ...AGENTS, clis: ["claude", "codex", "copilot", "agy", "devin", "curl", "jq"] });
  const p = app.page;
  const canvas = p.locator(".react-flow");
  const editor = p.locator(".monaco-editor");
  const tree = p.getByText("support_triage.mh").first();
  const plus = p.locator("button").filter({ hasText: /^\+$/ }).first();
  await p.waitForTimeout(1200);
  await p.getByText("Designer", { exact: true }).click();
  await p.waitForTimeout(600);
  await tree.click();
  await p.waitForTimeout(2500);
  await step("fold the imports", () => p.getByRole("button", { name: /^Imports/ }).click());
  await step("fit", () => p.locator('button[title^="Fit the whole diagram"]').click());
  await p.waitForTimeout(800);

  // + in the explorer: the templates
  await step("open +", () => plus.click());
  await p.waitForTimeout(400);
  await step("new-file", async () => {
    const menu = await around(p, [p.locator('[role="menu"], .menu').filter({ hasText: "Empty file" })], { pad: 12 });
    await shot(app, "new-file", null, { x: 0, y: 0, width: menu.x + menu.width, height: menu.y + menu.height });
  });
  await step("Agent…", () => p.getByText("Agent…").first().click());
  await p.waitForTimeout(1000);
  await step("agent-picker", async () => shot(app, "agent-picker", null, await around(p, [p.locator('[role="dialog"].agent-picker')], { pad: 4 })));
  await p.keyboard.press("Escape");
  await p.waitForTimeout(300);

  // a call box finds its call in the code
  await step("click the call", () => node(p, "Classify").getByText("Tickets.priority").click());
  await p.waitForTimeout(500);
  await step("call-site", async () => shot(app, "call-site", null, await around(p, [canvas, editor], { maxHeight: 520 })));

  // a state dropped on a step, then a prompt file dropped on an agent step
  const fit = p.locator('button[title^="Fit the whole diagram"]');
  await step("drop a Pass", () => p.getByText("Pass", { exact: true }).dragTo(node(p, "Normalize")));
  await p.waitForTimeout(1500);
  await step("fit after the drop", () => fit.click());
  await p.waitForTimeout(700);
  await step("drop-state", async () => shot(app, "drop-state", null, await around(p, [canvas, editor], { maxHeight: 744 })));
  await step("drop a prompt", () => p.getByText("reply.prompt.md").first().dragTo(node(p, "DraftEmpathetic")));
  await p.waitForTimeout(500);
  // At once: the note that says what was declared goes away by itself. Selecting the step shows its call in the code.
  await step("select the step", () => node(p, "DraftEmpathetic").locator(".node-name").click());
  await step("drop-prompt", async () => shot(app, "drop-prompt", null, await around(p, [canvas, editor], { maxHeight: 860 })));

  // + → Tool opens the tool builder; a method is run from the inspector
  await step("open + again", () => plus.click());
  await step("Tool", () => p.getByText("Tool", { exact: true }).first().click());
  await p.waitForTimeout(600);
  await p.keyboard.type("reply_format");
  await p.keyboard.press("Enter");
  await p.waitForTimeout(3000);
  const inspector = p.locator(".inspector");
  await step("the method", () => inspector.locator("button.link-row", { hasText: "greet" }).click());
  await p.waitForTimeout(500);
  await step("its argument", () => inspector.locator("section", { hasText: "Test" }).locator("label.field.inline input").first().fill('"support team"'));
  await step("Run method", () => inspector.getByText("Run method").click());
  await p.waitForTimeout(3500);
  await step("tool-method", async () => shot(app, "tool-method", null, await around(p, [editor, inspector], { maxHeight: 760 })));

  // the editor's hover, in the Code view
  await tree.click();
  await p.waitForTimeout(2000);
  await step("Code view", () => p.locator('button[title^="Code"], button[aria-label="Code"]').first().click());
  await p.waitForTimeout(900);
  await step("hover", async () => {
    const at = await wordAt(p, "Tickets", "tools/tickets.mh");
    if (!at) throw new Error("no Tickets token to hover");
    await p.mouse.move(at.x - 3, at.y);
    await p.mouse.move(at.x, at.y);
  });
  await p.waitForTimeout(1800);
  await step("code-hover", async () => shot(app, "code-hover", null, { ...(await around(p, [editor])), width: 1040, height: 656 }));
  await app.close();
}

/** The MCP mode over stdio: the typed form, a call and its flow. */
async function stdio() {
  const app = await open(project(), AGENTS);
  const p = app.page;
  await p.waitForTimeout(1200);
  await p.getByText("MCP", { exact: true }).click();
  await p.getByText("Start over stdio").click();
  await p.waitForTimeout(2200);
  await p.getByText("SupportTriage").first().click();
  await p.waitForTimeout(600);
  await fillForm(p, app, { autoSend: true });
  await step("open the calendar", () => row(p, "due").locator("button").click());
  await shot(app, "mcp-form");
  await p.keyboard.press("Escape");
  await step("send", () => p.getByRole("button", { name: "Send", exact: true }).click());
  await p.waitForTimeout(3500);
  await shot(app, "mcp-call");
  await step("the Flow tab", () => p.locator("button, [role=tab]").filter({ hasText: /^Flow$/ }).locator("visible=true").first().click());
  await p.waitForTimeout(1500);
  await shot(app, "mcp-flow");
  await app.close();
}

/** The MCP mode over HTTP: a run that pauses at the gate, and a resource. */
async function http() {
  const app = await open(project(), AGENTS);
  const p = app.page;
  await p.waitForTimeout(1200);
  await p.getByText("MCP", { exact: true }).click();
  await step("HTTP", () => p.getByText("HTTP", { exact: true }).click());
  await step("start", () => p.getByText("Start over HTTP").click());
  await p.waitForTimeout(3500);
  await step("the tool", () => p.locator(".mcp-nav-item, li, button, a").filter({ hasText: /^CALL\s*SupportTriage$/ }).first().click());
  await p.waitForTimeout(600);
  await fillForm(p, app, { autoSend: false });
  await step("send", () => p.getByRole("button", { name: "Send", exact: true }).click());
  await p.waitForTimeout(5000);
  const decision = p.locator(".decision-form .decision-field");
  await step("decision.action", () => decision.nth(0).locator("select").selectOption("Revise"));
  await step("decision.note", () => decision.nth(1).locator("input").fill("Refund issued today. Sorry for the trouble, Ada."));
  await step("decision.send_at", () => decision.nth(2).locator("input").first().fill("2026-01-31T12:30:00Z"));
  await shot(app, "mcp-run");
  await step("the resource", () => p.getByText(/^READ/).first().click());
  await p.waitForTimeout(1500);
  await shot(app, "mcp-resource");
  await app.close();
}

const scenes = { design, details, stdio, http };
const pick = process.env.SCENES ? process.env.SCENES.split(",") : Object.keys(scenes);
for (const s of pick) await scenes[s]();
console.log(`written to ${OUT}: ${written.join(", ") || "nothing"}`);
if (failed.length) console.log(`steps that failed:\n  ${failed.join("\n  ")}`);
process.exit(failed.length ? 1 : 0);
