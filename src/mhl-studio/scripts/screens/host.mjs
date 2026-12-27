// The studio's front end in a headless browser, for screenshots: the built
// app (dist/) is served as it is, and the Tauri backend it calls is stood in
// for here, command by command, with the real file system and the real `mhl`
// (the sidecar `npm run sidecar` builds). So a screen shows what the app
// shows, and can be taken again after any change. See ./README.md.
//
// Only what the screens need is implemented: a command that is not answers
// with an error naming it.
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
export const STUDIO = path.resolve(HERE, "../..");
const DIST = path.join(STUDIO, "dist");

/** The `mhl` the screens run: the sidecar the app would (src-tauri/binaries/mhl-<triple>). */
export function sidecar() {
  // MHL_SCREENS_MHL: another build, e.g. one that reports a release's version.
  if (process.env.MHL_SCREENS_MHL) return process.env.MHL_SCREENS_MHL;
  const dir = path.join(STUDIO, "src-tauri/binaries");
  const bin = fs.existsSync(dir) ? fs.readdirSync(dir).find((f) => f.startsWith("mhl-")) : null;
  if (!bin) throw new Error("no sidecar: run `npm run sidecar` first");
  return path.join(dir, bin);
}

/** Playwright, from PLAYWRIGHT (a node_modules/playwright folder) or the project's own. */
function playwright() {
  const require = createRequire(import.meta.url);
  const from = process.env.PLAYWRIGHT;
  try {
    return require(from || "playwright");
  } catch {
    throw new Error("playwright not found: set PLAYWRIGHT to a node_modules/playwright folder (see README.md)");
  }
}

const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png", ".woff2": "font/woff2", ".ttf": "font/ttf", ".json": "application/json", ".wasm": "application/wasm" };

function serveDist() {
  if (!fs.existsSync(path.join(DIST, "index.html"))) throw new Error("no dist/: run `npx vite build` first");
  const server = createServer((req, res) => {
    const rel = decodeURIComponent(new URL(req.url, "http://x").pathname);
    let file = path.join(DIST, rel);
    if (!file.startsWith(DIST) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(DIST, "index.html");
    res.writeHead(200, { "content-type": TYPES[path.extname(file)] ?? "application/octet-stream" });
    fs.createReadStream(file).pipe(res);
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(server)));
}

const SKIP = new Set([".git", ".hg", ".svn", ".DS_Store", "Thumbs.db"]);
const HEAVY = new Set(["node_modules", "target", "dist", "vendor", ".venv", "venv"]);

/** workspace.rs `list_files`. */
function listFiles(root) {
  const out = { files: [], dirs: [], unlisted: [], truncated: false };
  const walk = (dir) => {
    for (const name of fs.readdirSync(dir).sort()) {
      if (SKIP.has(name)) continue;
      const full = path.join(dir, name);
      const rel = path.relative(root, full).split(path.sep).join("/");
      if (fs.statSync(full).isDirectory()) {
        out.dirs.push(rel);
        if (HEAVY.has(name)) out.unlisted.push(rel);
        else walk(full);
      } else out.files.push(rel);
    }
  };
  walk(root);
  out.files.sort();
  out.dirs.sort();
  return out;
}

function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.once("error", reject);
    s.listen(0, "127.0.0.1", () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });
}

/**
 * The page-side half: `window.__TAURI_INTERNALS__` as @tauri-apps/api 2.x
 * uses it. Every `invoke` goes to the host (`__host`); the host calls a
 * callback (a Channel's, an event listener's) with `__call`.
 */
function pageSide() {
  const callbacks = new Map();
  let next = 1;
  window.__call = (id, payload) => callbacks.get(id)?.(payload);
  window.__TAURI_INTERNALS__ = {
    metadata: { currentWindow: { label: "main" }, currentWebview: { label: "main", windowLabel: "main" } },
    transformCallback(cb, once) {
      const id = next++;
      callbacks.set(id, (p) => {
        if (once) callbacks.delete(id);
        cb?.(p);
      });
      return id;
    },
    unregisterCallback: (id) => callbacks.delete(id),
    convertFileSrc: (p) => p,
    // A Channel serializes itself to "__CHANNEL__:<id>" (its toJSON).
    invoke: async (cmd, args) => {
      const r = await window.__host(cmd, JSON.stringify(args ?? {}));
      if (r.error !== undefined) throw r.error;
      return r.value;
    },
  };
  window.__TAURI_EVENT_PLUGIN_INTERNALS__ = { unregisterListener() {} };
}

/**
 * Opens the app on `folder`. Options: `width`/`height` (CSS pixels, drawn at
 * 2x), `theme` ("dark" | "light"), `storage` (localStorage entries set before
 * the app starts), `dialog` (what the system's open dialog answers),
 * `agents`/`models`/`limits` (what the chat's picker finds), `clis` (the
 * commands found on the PATH, for the agent templates), `chat` (an async
 * `(request, send)` that plays a turn), `env` (for the mhl processes).
 */
export async function open(folder, opts = {}) {
  const mhl = sidecar();
  const env = { ...process.env, MHL_PARSE_CACHE: "off", ...(opts.env ?? {}) };
  const { chromium } = playwright();
  const server = await serveDist();
  const browser = await chromium.launch();
  const context = await browser.newContext({
    viewport: { width: opts.width ?? 1600, height: opts.height ?? 1000 },
    deviceScaleFactor: 2,
    colorScheme: opts.theme === "light" ? "light" : "dark",
  });
  const page = await context.newPage();
  page.setDefaultTimeout(opts.timeout ?? 8000);
  const procs = new Set();
  const listeners = new Map(); // event → callback ids
  let lsp = null;
  let mcp = null;
  const state = { dialog: opts.dialog ?? null };

  const call = (id, payload) => page.evaluate(([i, p]) => window.__call(i, p), [id, payload]).catch(() => {});
  const emit = (event, payload) => {
    for (const id of listeners.get(event) ?? []) void call(id, { event, id, payload });
  };
  /** A Channel to the page: messages are numbered, as Tauri's are. */
  const channel = (ref) => {
    const id = Number(String(ref).replace("__CHANNEL__:", ""));
    let index = 0;
    return (message) => call(id, { index: index++, message });
  };
  const run = (args, cwd, input) => spawnSync(mhl, args, { cwd, env, input, encoding: "utf8", maxBuffer: 64 << 20 });
  const start = (args, cwd, extra = {}) => {
    const child = spawn(mhl, args, { cwd, env: { ...env, ...extra } });
    procs.add(child);
    child.on("exit", () => procs.delete(child));
    return child;
  };
  const lines = (stream, each) => {
    let buf = "";
    stream.on("data", (d) => {
      buf += d;
      let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        each(buf.slice(0, i).replace(/\r$/, ""));
        buf = buf.slice(i + 1);
      }
    });
  };

  const commands = {
    list_files: ({ root }) => listFiles(root),
    read_file: ({ path: p }) => fs.readFileSync(p, "utf8"),
    write_file: ({ path: p, contents }) => fs.writeFileSync(p, contents),
    create_file: ({ path: p, contents }) => {
      fs.mkdirSync(path.dirname(p), { recursive: true });
      fs.writeFileSync(p, contents, { flag: "wx" });
    },
    create_dir: ({ path: p }) => fs.mkdirSync(p, { recursive: true }),
    mhl_version: () => opts.version ?? run(["version"]).stdout.trim(),
    graph: ({ path: p, source, merged, root }) => {
      const args = ["graph", p, "--stdin", ...(merged ? ["--merged", ...(root ? ["--root", root] : [])] : [])];
      const dir = path.dirname(p);
      const r = run(args, fs.existsSync(dir) ? dir : undefined, source);
      if (r.status !== 0) throw `mhl graph failed: ${r.stderr.trim()}`;
      return JSON.parse(r.stdout);
    },
    extension_catalog: ({ cwd }) => {
      const r = run(["extension", "list", "--format", "json"], cwd);
      if (r.status !== 0) throw `mhl extension list failed: ${r.stderr.trim()}`;
      return JSON.parse(r.stdout);
    },
    installed_agents: () => opts.agents ?? [],
    agent_models: ({ agent }) => opts.models?.[agent] ?? [],
    agent_limits: ({ agent }) => opts.limits?.[agent] ?? { agent, source: "none", seen_ms: 0, windows: [], plan: "", blocked: "", error: "" },
    find_clis: ({ names }) => Object.fromEntries(names.filter((n) => (opts.clis ?? opts.agents ?? []).includes(n)).map((n) => [n, `/usr/local/bin/${n}`])),
    // mhl.rs `evaluate`: the expression as the one step of a throwaway workflow that imports the file.
    evaluate: ({ cwd, path: file, expr }) => {
      const dir = fs.mkdtempSync(path.join(os.tmpdir(), "mhl-studio-eval-"));
      try {
        const rel = path.relative(fs.realpathSync(dir), fs.realpathSync(file)).split(path.sep).join("/");
        const program = path.join(dir, "eval.mh");
        fs.writeFileSync(program, `import ${JSON.stringify(rel)}\n\nworkflow __mhl_studio_eval {\n    var result = null\n    step call {\n        self.result = ${expr}\n    }\n}\n`);
        const r = run(["run", program, "--workflow", "__mhl_studio_eval", "--format", "json", "--state-dir", dir], cwd);
        try {
          return JSON.parse(r.stdout);
        } catch {
          throw `mhl: ${r.stderr.trim().replace(/^mhl: /, "")}`;
        }
      } finally {
        fs.rmSync(dir, { recursive: true, force: true });
      }
    },
    chat_start: ({ request, onEvent }) => {
      if (!opts.chat) throw "no chat in this screen";
      const send = channel(onEvent);
      void opts.chat(request, send).then(() => send({ type: "exit", code: 0 }));
      return 1;
    },
    run_cancel: () => null,

    lsp_start: ({ cwd }) => {
      lsp?.kill();
      lsp = start(["lsp"], cwd);
      let buf = Buffer.alloc(0);
      lsp.stdout.on("data", (d) => {
        buf = Buffer.concat([buf, d]);
        for (;;) {
          const head = buf.indexOf("\r\n\r\n");
          if (head < 0) return;
          const len = Number(/content-length:\s*(\d+)/i.exec(buf.subarray(0, head).toString())?.[1] ?? 0);
          if (buf.length < head + 4 + len) return;
          emit("lsp://message", buf.subarray(head + 4, head + 4 + len).toString());
          buf = buf.subarray(head + 4 + len);
        }
      });
      return null;
    },
    lsp_send: ({ message }) => {
      lsp?.stdin.write(`Content-Length: ${Buffer.byteLength(message)}\r\n\r\n${message}`);
      return null;
    },
    lsp_stop: () => {
      lsp?.kill();
      lsp = null;
      return null;
    },

    // mcp.rs: stdio speaks on stdout; HTTP logs there and answers on its port.
    mcp_start: async ({ request, onEvent }) => {
      mcp?.child.kill();
      const send = channel(onEvent);
      const http = request.transport === "http";
      const port = http ? await freePort() : 0;
      const child = start(["serve", "mcp", ...(http ? ["--http", "--addr", `127.0.0.1:${port}`] : []), "."], request.cwd, request.token ? { MHL_SERVE_TOKEN: request.token } : {});
      lines(child.stdout, (text) => send({ type: http ? "log" : "message", text }));
      lines(child.stderr, (text) => send({ type: "log", text }));
      child.on("exit", () => send({ type: "exit" }));
      mcp = { child, port, token: request.token ?? "" };
      if (http) {
        for (let i = 0; i < 100; i++) {
          const ok = await fetch(`http://127.0.0.1:${port}/readyz`).then((r) => r.ok, () => false);
          if (ok) break;
          await new Promise((r) => setTimeout(r, 100));
        }
      }
      return { url: http ? `http://127.0.0.1:${port}/mcp` : null };
    },
    mcp_send: ({ message }) => {
      mcp?.child.stdin.write(message + "\n");
      return null;
    },
    mcp_http: async ({ method, path: p, headers, body }) => {
      const r = await fetch(`http://127.0.0.1:${mcp.port}${p}`, { method, headers: [...headers, ["Authorization", `Bearer ${mcp.token}`]], body: method === "GET" ? undefined : body });
      return { status: r.status, headers: [...r.headers.entries()], body: await r.text() };
    },
    mcp_stop: () => {
      mcp?.child.kill();
      mcp = null;
      return null;
    },

    "plugin:event|listen": ({ event, handler }) => {
      listeners.set(event, [...(listeners.get(event) ?? []), handler]);
      return handler;
    },
    "plugin:event|unlisten": () => null,
    "plugin:dialog|open": () => state.dialog,
    "plugin:dialog|ask": () => true,
    "plugin:dialog|message": () => null,
  };

  await page.exposeFunction("__host", async (cmd, json) => {
    try {
      const fn = commands[cmd];
      // The window and webview plugins (theme, zoom, title bar): nothing to do here.
      if (!fn) return cmd.startsWith("plugin:") ? { value: null } : { error: `screens/host.mjs has no command ${cmd}` };
      return { value: (await fn(JSON.parse(json))) ?? null };
    } catch (e) {
      return { error: typeof e === "string" ? e : String(e?.message ?? e) };
    }
  });
  await page.addInitScript(pageSide);
  await page.addInitScript(
    ([entries]) => {
      for (const [k, v] of entries) localStorage.setItem(k, v);
    },
    [Object.entries({ "mhl-studio.lastFolder": folder, "mhl-studio.theme": opts.theme ?? "dark", ...(opts.storage ?? {}) })],
  );
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  await page.goto(`http://127.0.0.1:${server.address().port}/`);

  return {
    page,
    errors,
    /** What the next system dialog answers (a path, a list of paths, or null for Cancel). */
    answerDialog: (v) => (state.dialog = v),
    /** Writes the page as it is to `file` (.png). */
    shot: async (file, clip) => {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      await page.screenshot({ path: file, ...(clip ? { clip } : {}) });
      return file;
    },
    close: async () => {
      for (const p of procs) p.kill();
      await browser.close();
      server.closeAllConnections();
      server.close();
    },
  };
}

export const tmp = (name) => fs.mkdtempSync(path.join(os.tmpdir(), `mhl-screens-${name}-`));
