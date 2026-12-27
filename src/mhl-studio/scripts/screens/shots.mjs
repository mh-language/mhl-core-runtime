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

/** Writes the page as `<name>.webp` (and the PNG too when `png` names one). */
async function shot(app, name, png) {
  if (!wanted(name)) return;
  const tmp = path.join(os.tmpdir(), `mhl-screen-${name}.png`);
  await app.page.waitForTimeout(350);
  await app.shot(tmp);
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
      "mhl-studio.chat": JSON.stringify({ agent: "claude", model: {}, effort: {}, previewOpen: true }),
    },
  });
  const p = app.page;
  await p.waitForTimeout(1500);
  await step("open the session", () => p.getByText(SESSION.title.slice(0, 24)).first().click());
  await p.waitForTimeout(3500);
  await step("fold the preview's imports", () => p.getByRole("button", { name: /^Imports/ }).click());
  await step("fit the preview", () => p.locator('button[title^="Fit the whole diagram"]').click());
  await p.waitForTimeout(900);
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

const scenes = { design, stdio, http };
const pick = process.env.SCENES ? process.env.SCENES.split(",") : Object.keys(scenes);
for (const s of pick) await scenes[s]();
console.log(`written to ${OUT}: ${written.join(", ") || "nothing"}`);
if (failed.length) console.log(`steps that failed:\n  ${failed.join("\n  ")}`);
process.exit(failed.length ? 1 : 0);
