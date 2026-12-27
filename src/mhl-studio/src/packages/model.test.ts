import { execFileSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { docOf, groupOf, matchesQuery, propertyGroups, valueSummary, fieldExpr, fieldKind, firstSentence, initialField, nameProblem, packageRows, parseMap, renderDeclaration, suggestName, type Catalog, type DeclarationSpec, type PropertySpec } from "./model";

const prop = (p: Partial<PropertySpec> & { name: string; type: string }): PropertySpec => p;
const MCP: DeclarationSpec = {
  kind: "mcp",
  properties: [
    prop({ name: "transport", type: "string" }),
    prop({ name: "command", type: "string" }),
    prop({ name: "args", type: "string[]" }),
    prop({ name: "env", type: "object", sensitive: true }),
    prop({ name: "url", type: "string" }),
    prop({ name: "headers", type: "object", sensitive_keys: ["Authorization"] }),
    prop({ name: "protocol", type: "string", values: ["auto", "2025-11-25"] }),
    prop({ name: "timeout", type: "duration" }),
  ],
};

describe("packageRows", () => {
  it("lists what the project has first, then the official packages it lacks", () => {
    const c: Catalog = {
      version: 1,
      installed: [
        { id: "mhl.mcp", version: "1.1.1", origin: "project", ok: true, declarations: [{ kind: "mcp", documentation: "A Model Context\nProtocol server: x. More." }] },
        { id: "acme.queue", version: "0.1.0", origin: "project", ok: true, declarations: [{ kind: "queue", documentation: "A queue. Second." }] },
        { id: "mhl.a2a", version: "1", origin: "bundled", ok: true, shadowed: true, declarations: [] },
      ],
      official: [
        { id: "mhl.a2a", kinds: ["a2a"], summary: "Call a remote agent.", installed: false },
        { id: "mhl.mcp", kinds: ["mcp"], summary: "Call MCP tools.", installed: true },
      ],
    };
    expect(packageRows(c).map((r) => [r.id, !!r.installed, r.official, r.summary])).toEqual([
      ["acme.queue", true, false, "A queue."],
      ["mhl.mcp", true, true, "Call MCP tools."],
      ["mhl.a2a", false, true, "Call a remote agent."],
    ]);
  });
  it("cuts a description at its first sentence", () => {
    expect(firstSentence("One line\nstill. Two.")).toBe("One line still.");
    expect(firstSentence("no stop")).toBe("no stop");
  });
});

describe("fields", () => {
  it("picks a control from the property", () => {
    expect(MCP.properties!.map(fieldKind)).toEqual(["string", "string", "list", "map", "string", "map", "choice", "duration"]);
    expect(fieldKind(prop({ name: "x", type: "any" }))).toBe("expr");
    expect(initialField(prop({ name: "key", type: "string", sensitive: true })).mode).toBe("env");
    expect(initialField(prop({ name: "url", type: "string" })).mode).toBe("value");
  });

  it("writes each kind of value as mhl", () => {
    const of = (p: PropertySpec, text: string, mode: "value" | "env" | "expr" = "value") => fieldExpr(p, { mode, text });
    expect(of(prop({ name: "a", type: "string" }), 'say "hi"').expr).toBe('"say \\"hi\\""');
    expect(of(prop({ name: "a", type: "string[]" }), "-y\n\n  pkg ").expr).toBe('["-y", "pkg"]');
    expect(of(prop({ name: "a", type: "object" }), "Authorization = env:TOKEN\nContent-Type = application/json").expr).toBe('{ Authorization: env("TOKEN"), "Content-Type": "application/json" }');
    expect(of(prop({ name: "a", type: "duration" }), "2m").expr).toBe("2m");
    expect(of(prop({ name: "a", type: "bool" }), "true").expr).toBe("true");
    expect(of(prop({ name: "a", type: "number" }), "0.5").expr).toBe("0.5");
    expect(of(prop({ name: "a", type: "string", values: ["x", "y"] }), "y").expr).toBe('"y"');
    expect(of(prop({ name: "a", type: "string" }), "API_URL", "env").expr).toBe('env("API_URL", sensitive: false)');
    expect(of(prop({ name: "a", type: "string", sensitive: true }), "API_KEY", "env").expr).toBe('env("API_KEY")');
    expect(of(prop({ name: "a", type: "any" }), "Config.value()", "expr").expr).toBe("Config.value()");
  });

  it("leaves a blank field out and says what is wrong with a bad one", () => {
    const of = (p: PropertySpec, text: string, mode: "value" | "env" | "expr" = "value") => fieldExpr(p, { mode, text });
    expect(of(prop({ name: "a", type: "string" }), "  ")).toEqual({ expr: null, error: undefined });
    expect(of(prop({ name: "a", type: "string", required: true }), "").error).toBe("required");
    expect(of(prop({ name: "a", type: "duration" }), "soon").error).toContain("duration");
    expect(of(prop({ name: "a", type: "number" }), "x").error).toBe("a number");
    expect(of(prop({ name: "a", type: "string" }), "not a name", "env").error).toContain("environment variable");
    expect(of(prop({ name: "a", type: "string", values: ["x"] }), "z").error).toBe("one of x");
    expect(parseMap("no equals").error).toContain("Key = value");
    expect(parseMap("K = env:bad name").error).toContain("variable name");
  });
});

describe("what the form shows", () => {
  const stdio = prop({ name: "command", type: "string", documentation: "stdio: the server executable." });
  const http = prop({ name: "url", type: "string", documentation: "http: the server endpoint." });
  const both = prop({ name: "timeout", type: "duration", documentation: "Limit of one call." });

  it("groups properties by the label their descriptions start with", () => {
    expect(propertyGroups([stdio, http, both])).toEqual(["stdio", "http"]);
    expect(propertyGroups([stdio, both])).toBeNull();
    expect(groupOf(both)).toBeNull();
    expect(docOf(stdio)).toBe("The server executable.");
    expect(docOf(both)).toBe("Limit of one call.");
  });

  it("sums a field up for its closed card", () => {
    expect(valueSummary(stdio, { mode: "value", text: " npx " })).toBe("npx");
    expect(valueSummary(stdio, { mode: "env", text: "CMD" })).toBe("$CMD");
    expect(valueSummary(prop({ name: "args", type: "string[]" }), { mode: "value", text: "-y\npkg" })).toBe("-y pkg");
    expect(valueSummary(prop({ name: "headers", type: "object" }), { mode: "value", text: "A = 1\nB = 2" })).toBe("2 entries");
    expect(valueSummary(stdio, { mode: "value", text: "" })).toBe("");
  });

  it("searches id, kind and summary", () => {
    const row = { id: "mhl.data.postgres", kinds: ["data"], summary: "Query a PostgreSQL database." };
    expect(matchesQuery(row, "postgres query")).toBe(true);
    expect(matchesQuery(row, "data")).toBe(true);
    expect(matchesQuery(row, "redis")).toBe(false);
    expect(matchesQuery(row, "  ")).toBe(true);
  });
});

describe("names", () => {
  it("asks for PascalCase and a free name", () => {
    expect(nameProblem("Files", [])).toBeNull();
    expect(nameProblem("files", [])).toContain("PascalCase");
    expect(nameProblem("", [])).toBe("give it a name");
    expect(nameProblem("Files", ["Files"])).toContain("already declared");
    expect(suggestName("mcp", [])).toBe("Mcp");
    expect(suggestName("sqlite-vec", ["SqliteVec"])).toBe("SqliteVec2");
  });
});

describe("renderDeclaration", () => {
  const form = {
    id: "mhl.mcp",
    kind: "mcp",
    name: "Files",
    exported: true,
    values: {
      transport: { mode: "value" as const, text: "http" },
      url: { mode: "env" as const, text: "MCP_URL" },
      headers: { mode: "value" as const, text: "Authorization = env:MCP_TOKEN\nX-Team = ops" },
      args: { mode: "value" as const, text: "-y\nserver" },
      protocol: { mode: "value" as const, text: "auto" },
      timeout: { mode: "value" as const, text: "2m" },
    },
  };
  const want = `export extension mcp Files from "mhl.mcp" {
    transport: "http"
    args: ["-y", "server"]
    url: env("MCP_URL", sensitive: false)
    headers: { Authorization: env("MCP_TOKEN"), "X-Team": "ops" }
    protocol: "auto"
    timeout: 2m
}`;

  it("writes the properties that are filled in, in the package's order", () => {
    expect(renderDeclaration(MCP, form)).toEqual({ text: want, errors: {} });
    expect(renderDeclaration(MCP, { ...form, exported: false, values: {} }).text).toBe('extension mcp Files from "mhl.mcp" {\n}');
    expect(renderDeclaration(MCP, { ...form, values: { timeout: { mode: "value", text: "later" } } }).errors).toHaveProperty("timeout");
  });

  // What the form writes is mhl the bundled runtime parses.
  const dir = join(__dirname, "../../src-tauri/binaries");
  const bin = (() => {
    try {
      const f = readdirSync(dir).find((n) => n.startsWith("mhl-"));
      return f ? join(dir, f) : null;
    } catch {
      return null;
    }
  })();
  it.skipIf(!bin)("is accepted by the vendored mhl", () => {
    const tmp = mkdtempSync(join(tmpdir(), "mhl-studio-pkg-"));
    try {
      writeFileSync(join(tmp, "main.mh"), `${want}\n\npipeline Main {\n    var out = ""\n    step One {\n        out = "x"\n    }\n}\n`);
      const g = JSON.parse(execFileSync(bin!, ["graph", "main.mh"], { cwd: tmp, encoding: "utf8" }));
      expect(g.ok).toBe(true);
      expect(g.diagnostics.filter((d: { severity?: string }) => d.severity !== "warning")).toEqual([]);
      expect(g.declarations.find((d: { name: string }) => d.name === "Files")).toMatchObject({ kind: "extension", detail: "mcp", exported: true });
    } finally {
      rmSync(tmp, { recursive: true, force: true });
    }
  });
});
