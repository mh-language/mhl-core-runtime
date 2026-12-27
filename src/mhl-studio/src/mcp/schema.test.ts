import { describe, expect, it } from "vitest";
import { buildArguments, coerce, draftOf, formatDraft, isBlank, parseDraft, fromLocalInput, isDate, isDatetime, toLocalInput, fieldsFor, journeyOf, pausesFor, placeholder, schemaFields, valuesFor } from "./schema";
import { hasRunMethods, isActive, isControlTool, pausedCall, resumeFields, runProgress, supportsAsync } from "./model";

// The shape `mhl serve mcp` derives from a workflow's inputs.
const schema = {
  type: "object",
  additionalProperties: false,
  required: ["repo"],
  properties: {
    repo: { type: "string" },
    name: { type: "string", default: "world" },
    times: { type: "number", default: 1 },
    count: { type: "integer" },
    approved: { type: "boolean", default: false },
    level: { type: "string", enum: ["Low", "High"] },
    tags: { type: "array", items: { type: "string" } },
    req: { type: "object", properties: {} },
    note: { type: ["string", "null"] },
  },
};

describe("schemaFields", () => {
  it("maps each property to a field kind", () => {
    const f = schemaFields(schema);
    expect(f.map((x) => [x.name, x.kind, x.type, x.required])).toEqual([
      ["repo", "string", "string", true],
      ["name", "string", "string", false],
      ["times", "number", "number", false],
      ["count", "integer", "integer", false],
      ["approved", "boolean", "boolean", false],
      ["level", "enum", "enum", false],
      ["tags", "list", "string[]", false],
      ["req", "json", "object", false],
      ["note", "string", "string", false],
    ]);
    expect(f.find((x) => x.name === "level")?.variants).toEqual(["Low", "High"]);
  });

  it("tolerates a missing or empty schema", () => {
    expect(schemaFields(undefined)).toEqual([]);
    expect(schemaFields({ type: "object" })).toEqual([]);
  });

  it("says what a blank field means", () => {
    const [repo, name, , count, , , , req] = schemaFields(schema);
    expect(placeholder(repo)).toBe("required");
    expect(placeholder(name)).toBe('default: "world"');
    expect(placeholder(count)).toBe("");
    expect(placeholder(req)).toBe("JSON");
  });
});

describe("buildArguments", () => {
  const fields = schemaFields(schema);

  it("leaves blank fields out, so the server applies the defaults", () => {
    expect(buildArguments(fields, { repo: "mhl", name: "" })).toEqual({ args: { repo: "mhl" }, errors: {} });
  });

  it("types each value", () => {
    const { args, errors } = buildArguments(fields, {
      repo: "mhl",
      times: " 2.5 ",
      count: "3",
      approved: "true",
      level: "High",
      tags: '["a","b"]',
      req: '{"x":1}',
    });
    expect(errors).toEqual({});
    expect(args).toEqual({ repo: "mhl", times: 2.5, count: 3, approved: true, level: "High", tags: ["a", "b"], req: { x: 1 } });
  });

  it("reports what can't be sent", () => {
    const { errors } = buildArguments(fields, { times: "x", count: "1.5", approved: "yes", tags: "[" });
    expect(errors).toEqual({ repo: "required", times: "not a number", count: "not an integer", approved: "true or false", tags: "not valid JSON" });
  });

  it("round-trips through valuesFor", () => {
    const args = { repo: "mhl", times: 2, approved: false, tags: ["a"] };
    expect(buildArguments(fields, valuesFor(fields, args)).args).toEqual(args);
  });
});

describe("model", () => {
  it("knows which run states still change on their own", () => {
    expect(["pending", "claimed", "queued", "working"].every((s) => isActive(s as never))).toBe(true);
    expect(["paused", "completed", "failed", "canceled", undefined].some((s) => isActive(s as never))).toBe(false);
  });

  it("reads the HTTP transport's run/* advertisement", () => {
    expect(hasRunMethods({ capabilities: { experimental: { "mhl.run": { version: "1" } } } })).toBe(true);
    expect(hasRunMethods({ capabilities: {} })).toBe(false);
    expect(hasRunMethods(null)).toBe(false);
    expect(supportsAsync({ name: "Greet", _meta: { "mhl.run": { async: true } } })).toBe(true);
    expect(supportsAsync({ name: "Greet" })).toBe(false);
    expect(isControlTool("mhl_run_start")).toBe(true);
    expect(isControlTool("Greet")).toBe(false);
  });

  it("reads a paused tools/call reply's _meta", () => {
    const paused = { isError: false, structuredContent: { ok: false }, _meta: { "mhl.run": { state: "paused", reason: "awaiting approval", step: "Ask", resumable: false, hint: "use run/start" } } };
    expect(pausedCall(paused)).toEqual({ reason: "awaiting approval", step: "Ask", hint: "use run/start" });
    expect(pausedCall({ _meta: { "mhl.run": { state: "paused", reason: { gate: 1 } } } })?.reason).toBe('{"gate":1}');
    expect(pausedCall({ isError: false, structuredContent: {} })).toBeNull();
    expect(pausedCall(null)).toBeNull();
  });
});

describe("runProgress", () => {
  it("fills the bar once the run has stopped, whatever step it ended on", () => {
    expect(runProgress({ state: "completed", reached: ["Choose", "Done"], stepTotal: 9 })).toBe(100);
    expect(runProgress({ state: "failed", reached: ["A"], stepTotal: 9 })).toBe(100);
    expect(runProgress({ state: "canceled", stepTotal: 9 })).toBe(100);
  });

  it("counts distinct steps reached while running, never a full bar", () => {
    expect(runProgress({ state: "working", reached: ["A", "B", "A"], stepTotal: 4 })).toBe(50);
    expect(runProgress({ state: "working", reached: ["A", "B", "C", "D"], stepTotal: 4 })).toBe(95);
    expect(runProgress({ state: "working", stepTotal: 4 })).toBe(5);
    expect(runProgress({ state: "paused", reached: ["A"], stepTotal: 2 })).toBe(50);
  });
});

// A workflow whose stages ask for their own inputs (runtime.Pipeline.InputSchema).
describe("stage inputs", () => {
  const staged = {
    type: "object",
    required: ["who"],
    properties: {
      who: { type: "string" },
      plan: { type: "string", "x-mhl-stage": "Plan" },
      card: { type: "string", "x-mhl-stage": "Billing" },
    },
  };

  it("carry their stage and are optional at the start", () => {
    const fields = schemaFields(staged);
    const plan = fields.find((f) => f.name === "plan")!;
    expect(plan.stage).toBe("Plan");
    expect(plan.required).toBe(false);
    expect(placeholder(plan)).toBe("or leave it to Plan");
    expect(buildArguments(fields, { who: "ana" }).errors).toEqual({});
  });

  it("a run paused for a stage's inputs resumes with only those, each required", () => {
    const fields = schemaFields(staged);
    const status = { state: "paused" as const, awaiting_inputs: { stage: "Plan", step: "Choose", inputs: ["plan"] } };
    const resume = resumeFields(fields, status);
    expect(resume.map((f) => [f.name, f.required])).toEqual([["plan", true]]);
    expect(buildArguments(resume, {}).errors).toEqual({ plan: "required" });
    expect(buildArguments(resume, { plan: "pro", who: "x" }).args).toEqual({ plan: "pro" });
    // Any other stopped run: every input, all optional.
    expect(resumeFields(fields, { state: "failed" }).every((f) => !f.required)).toBe(true);
    expect(resumeFields(fields, { state: "failed" })).toHaveLength(3);
  });

  it("a paused tools/call reports the stage inputs it stopped for", () => {
    const result = {
      content: [],
      _meta: { "mhl.run": { state: "paused", reason: "awaiting inputs", awaiting_inputs: { stage: "Plan", step: "Choose", inputs: ["plan"] } } },
    };
    expect(pausedCall(result)?.awaitingInputs).toEqual({ stage: "Plan", step: "Choose", inputs: ["plan"], schema: undefined });
    expect(pausedCall({ _meta: { "mhl.run": { state: "paused", reason: "x" } } })?.awaitingInputs).toBeUndefined();
  });
});

describe("typed gates", () => {
  it("a paused tools/call reports the decision type its gate waits for", () => {
    const schema = { type: "object", properties: { action: { type: "string", enum: ["Approve", "Reject"] } } };
    const result = { _meta: { "mhl.run": { state: "paused", reason: "review", step: "Gate", awaiting: { step: "Gate", index: 1, type: "Review", schema } } } };
    expect(pausedCall(result)?.awaiting).toEqual({ step: "Gate", index: 1, type: "Review", schema });
    expect(pausedCall({ _meta: { "mhl.run": { state: "paused", reason: "x", awaiting: { step: "G" } } } })?.awaiting).toBeUndefined();
  });
});

// The AgileSpec story as `mhl serve mcp` lists it: the run's journey in "x-mhl-stages".
describe("journey", () => {
  const story = {
    type: "object",
    required: ["project_dir", "story_id"],
    "x-mhl-order": ["project_dir", "story_id", "max_attempts", "specification_mode", "verify_command"],
    "x-mhl-stages": [
      { name: "Specification", inputs: ["specification_mode"] },
      { name: "Implementation", inputs: ["verify_command"] },
      { name: "Consolidation", inputs: [] },
    ],
    properties: {
      verify_command: { type: "array", items: { type: "string" }, "x-mhl-stage": "Implementation" },
      max_attempts: { type: "number", default: 3 },
      specification_mode: { type: "string", enum: ["Existing", "Draft"], default: "Existing", "x-mhl-stage": "Specification" },
      story_id: { type: "string" },
      project_dir: { type: "string" },
    },
  };

  it("orders the fields as declared, not alphabetically", () => {
    expect(schemaFields(story).map((f) => f.name)).toEqual(["project_dir", "story_id", "max_attempts", "specification_mode", "verify_command"]);
  });

  it("is Start, then each stage in run order — one asking for nothing included", () => {
    const steps = journeyOf(story)!;
    expect(steps.map((s) => [s.stage, s.fields.map((f) => f.name)])).toEqual([
      [undefined, ["project_dir", "story_id", "max_attempts"]],
      ["Specification", ["specification_mode"]],
      ["Implementation", ["verify_command"]],
      ["Consolidation", []],
    ]);
    expect(journeyOf({ type: "object", properties: { a: { type: "string" } } })).toBeNull();
  });

  it("only a stage input without a default makes the run stop", () => {
    const f = schemaFields(story);
    expect(f.filter(pausesFor).map((x) => x.name)).toEqual(["verify_command"]);
  });

  it("tools/call needs every input a stage would stop for; run/start leaves it to the stage", () => {
    const f = schemaFields(story);
    expect(Object.keys(buildArguments(fieldsFor(f, "tools/call"), { project_dir: "/p", story_id: "1" }).errors)).toEqual(["verify_command"]);
    expect(buildArguments(fieldsFor(f, "run/start"), { project_dir: "/p", story_id: "1" }).errors).toEqual({});
  });
});

describe("refined strings", () => {
  const refined = {
    type: "object",
    properties: {
      dir: { type: "string", format: "path" },
      site: { type: "string", format: "uri" },
      outs: { type: "array", items: { type: "string", format: "path" } },
      when: { type: "string", format: "email" },
    },
    required: ["dir"],
  };
  const fields = schemaFields(refined);
  const by = (n: string) => fields.find((f) => f.name === n)!;

  it("reads mhl's path and url off the schema's format", () => {
    expect(by("dir")).toMatchObject({ kind: "string", format: "path", type: "path" });
    expect(by("site")).toMatchObject({ kind: "string", format: "url", type: "url" });
    expect(by("outs")).toMatchObject({ kind: "list", type: "path[]" });
    expect(by("outs").format).toBeUndefined();
    expect(by("outs").item).toMatchObject({ kind: "string", format: "path", type: "path" });
    expect(by("when")).toMatchObject({ kind: "string", type: "string" });
    expect(by("when").format).toBeUndefined();
  });

  it("takes any text as a path and only an absolute url as a url", () => {
    expect(buildArguments(fields, { dir: "./does/not/exist", site: "https://example.com/x" })).toEqual({
      args: { dir: "./does/not/exist", site: "https://example.com/x" },
      errors: {},
    });
    const bad = buildArguments(fields, { dir: "x", site: "example.com" });
    expect(bad.errors.site).toMatch(/not a url/);
    expect(bad.args.site).toBeUndefined();
  });
});

describe("datetime and date", () => {
  const fields = schemaFields({
    type: "object",
    properties: {
      starts_at: { type: "string", format: "date-time" },
      day: { type: "string", format: "date" },
    },
  });

  it("reads them off the schema's format", () => {
    expect(fields.find((f) => f.name === "starts_at")).toMatchObject({ kind: "string", format: "datetime", type: "datetime" });
    expect(fields.find((f) => f.name === "day")).toMatchObject({ kind: "string", format: "date", type: "date" });
  });

  it("accepts what the runtime accepts", () => {
    for (const ok of ["2026-01-31T09:30:00Z", "2026-01-31T09:30:00.123Z", "2026-01-31T09:30:00-03:00"]) expect(isDatetime(ok)).toBe(true);
    for (const bad of ["2026-01-31T09:30:00", "2026-01-31 09:30:00Z", "2026-01-31", "2026-02-30T00:00:00Z", "2026-01-31T24:00:00Z", ""]) expect(isDatetime(bad)).toBe(false);
    for (const ok of ["2026-01-31", "2024-02-29"]) expect(isDate(ok)).toBe(true);
    for (const bad of ["2026-02-29", "2026-1-31", "31/01/2026", "2026-01-31T09:30:00Z", ""]) expect(isDate(bad)).toBe(false);
  });

  it("refuses a wrong value before the request", () => {
    expect(buildArguments(fields, { starts_at: " 2026-01-31T09:30:00Z ", day: "2026-01-31" })).toEqual({
      args: { starts_at: "2026-01-31T09:30:00Z", day: "2026-01-31" },
      errors: {},
    });
    const bad = buildArguments(fields, { starts_at: "tomorrow", day: "31/01/2026" });
    expect(bad.errors.starts_at).toMatch(/not a datetime/);
    expect(bad.errors.day).toMatch(/not a date/);
    expect(bad.args).toEqual({});
  });

  it("moves a datetime to the picker's wall clock and back", () => {
    const local = toLocalInput("2026-01-31T09:30:15Z");
    expect(local).toMatch(/^2026-01-3[01]T\d{2}:\d{2}:15$/);
    expect(fromLocalInput(local)).toBe("2026-01-31T09:30:15Z");
    expect(toLocalInput("tomorrow")).toBe("");
    expect(fromLocalInput("")).toBe("");
  });
});

describe("lists and objects", () => {
  const nested = {
    type: "object",
    properties: {
      files: { type: "array", items: { type: "string", format: "path" } },
      sizes: { type: "array", items: { type: "integer" } },
      source: {
        type: "object",
        properties: {
          repo: { type: "string", format: "path" },
          docs: { type: "string", format: "uri" },
          depth: { type: "number", default: 1 },
          tags: { type: "array", items: { type: "string", enum: ["a", "b"] } },
        },
        required: ["repo"],
      },
      bookings: { type: "array", items: { type: "object", properties: { day: { type: "string", format: "date" } }, required: ["day"] } },
      free: { type: "object", additionalProperties: true },
      loose: { type: "array" },
    },
    required: ["source"],
  };
  const fields = schemaFields(nested);
  const by = (n: string) => fields.find((f) => f.name === n)!;

  it("describes a list by its item and an object by its properties", () => {
    expect(by("files")).toMatchObject({ kind: "list", type: "path[]" });
    expect(by("sizes").item).toMatchObject({ kind: "integer" });
    expect(by("source").kind).toBe("object");
    expect(by("source").fields?.map((f) => [f.name, f.kind, f.required])).toEqual([
      ["repo", "string", true],
      ["docs", "string", false],
      ["depth", "number", false],
      ["tags", "list", false],
    ]);
    expect(by("bookings").item).toMatchObject({ kind: "object" });
    // Nothing to draw a control from: typed as JSON.
    expect(by("free").kind).toBe("json");
    expect(by("loose").kind).toBe("json");
  });

  it("turns the drafts into typed values, leaving blank ones out", () => {
    const values = {
      files: JSON.stringify(["./a", "", "./b"]),
      sizes: JSON.stringify(["1", " 20 "]),
      source: JSON.stringify({ repo: "./app", docs: "", depth: "2", tags: ["a", ""] }),
      bookings: JSON.stringify([{ day: "2026-01-31" }, { day: "" }]),
      free: '{"x": 1}',
    };
    expect(buildArguments(fields, values)).toEqual({
      args: {
        files: ["./a", "./b"],
        sizes: [1, 20],
        source: { repo: "./app", depth: 2, tags: ["a"] },
        bookings: [{ day: "2026-01-31" }],
        free: { x: 1 },
      },
      errors: {},
    });
  });

  it("says where a nested value is wrong", () => {
    const errs = (values: Record<string, string>) => buildArguments(fields, { source: '{"repo":"x"}', ...values }).errors;
    expect(errs({ sizes: '["1","x"]' })).toEqual({ sizes: "[2]: not a number" });
    expect(errs({ sizes: '["1.5"]' })).toEqual({ sizes: "[1]: not an integer" });
    expect(errs({ source: '{"docs":"https://x.dev"}' })).toEqual({ source: "repo: required" });
    expect(errs({ source: '{"repo":"x","docs":"x.dev"}' }).source).toMatch(/^docs: not a url/);
    expect(errs({ source: '{"repo":"x","tags":["c"]}' }).source).toMatch(/^tags: \[1\]: not one of a, b/);
    expect(errs({ bookings: '[{"day":"31/01/2026"}]' }).bookings).toMatch(/^\[1\]: day: not a date/);
    expect(errs({ files: "nope" })).toEqual({ files: "not valid JSON" });
    expect(buildArguments(fields, {}).errors).toEqual({ source: "required" });
  });

  it("keeps a key the schema does not declare", () => {
    expect(coerce(by("source"), { repo: "x", extra: 3 })).toEqual({ ok: true, value: { repo: "x", extra: 3 } });
  });

  it("edits a previous call's arguments again", () => {
    const args = { files: ["./a"], sizes: [1, 2], source: { repo: "./app", depth: 2, tags: ["a"] }, free: { x: 1 } };
    const values = valuesFor(fields, args);
    expect(JSON.parse(values.sizes)).toEqual(["1", "2"]);
    expect(JSON.parse(values.source)).toEqual({ repo: "./app", depth: "2", tags: ["a"] });
    expect(values.free).toBe('{"x":1}');
    expect(buildArguments(fields, values)).toEqual({ args, errors: {} });
  });

  it("moves a field's form value to a draft and back", () => {
    expect(parseDraft(by("files"), "")).toEqual([]);
    expect(parseDraft(by("source"), "")).toEqual({});
    expect(parseDraft(by("files"), '["a"]')).toEqual(["a"]);
    expect(parseDraft(by("files"), "{}")).toBeNull();
    expect(parseDraft(by("source"), "not json")).toBeNull();
    // Nothing in it: blank, so the default applies; a required one is sent empty.
    expect(formatDraft(by("files"), ["", ""])).toBe("");
    expect(formatDraft(by("source"), { repo: "" })).toBe('{"repo":""}');
    expect(formatDraft(by("files"), ["a"])).toBe('["a"]');
    expect(isBlank({ a: ["", { b: " " }] })).toBe(true);
    expect(isBlank({ a: ["x"] })).toBe(false);
    expect(draftOf(by("sizes"), [3])).toEqual(["3"]);
  });
});
