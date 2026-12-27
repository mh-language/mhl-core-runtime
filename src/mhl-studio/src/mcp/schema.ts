// A tool's `inputSchema` (JSON Schema, as `mhl serve mcp` derives it from a
// workflow's inputs — runtime.Pipeline.InputSchema) turned into form fields,
// and the typed-in strings turned back into `arguments`. A blank field is
// left out, so the server applies the input's default.

export type StringFormat = "path" | "url" | "datetime" | "date";

/**
 * What a field is, and so which control draws it: a scalar, a `list` (an
 * array whose items the schema describes), an `object` (one with declared
 * properties), or `json` for anything else, typed as JSON.
 */
export type FieldKind = "string" | "number" | "integer" | "boolean" | "enum" | "list" | "object" | "json";

export interface SchemaField {
  name: string;
  kind: FieldKind;
  required: boolean;
  /** The schema's type, for display (`string`, `object`, `string[]`, …). */
  type: string;
  /**
   * What a string holds, from the schema's `format` (mhl's refined strings):
   * a `path` gets a file picker, a `datetime` (`"date-time"`) and a `date` a
   * calendar, and all but a `path` are checked.
   */
  format?: StringFormat;
  def?: unknown;
  description?: string;
  variants?: string[];
  /** A `list`'s item: a field with no name. */
  item?: SchemaField;
  /** An `object`'s properties, in the schema's order. */
  fields?: SchemaField[];
  /**
   * A stage input (`"x-mhl-stage"`): never required by the call — the run asks
   * for it on entering this stage — but it may be given up front.
   */
  stage?: string;
}

type Schema = {
  type?: string | string[];
  format?: string;
  enum?: unknown[];
  items?: Schema;
  default?: unknown;
  description?: string;
  properties?: Record<string, Schema>;
  required?: string[];
  "x-mhl-stage"?: string;
  "x-mhl-order"?: string[];
  "x-mhl-stages"?: { name: string; inputs: string[] }[];
};

function baseType(s: Schema): string | undefined {
  const t = Array.isArray(s.type) ? s.type.find((x) => x !== "null") : s.type;
  return t;
}

function displayType(s: Schema): string {
  const t = baseType(s);
  if (t === "array") return `${s.items ? displayType(s.items) : "any"}[]`;
  if (s.enum) return "enum";
  return stringFormat(s) ?? t ?? "any";
}

/** mhl's refined strings, as `Type.JSONSchema` writes them. */
function stringFormat(s: Schema): StringFormat | undefined {
  if (baseType(s) !== "string") return undefined;
  if (s.format === "path") return "path";
  if (s.format === "uri") return "url";
  if (s.format === "date-time") return "datetime";
  if (s.format === "date") return "date";
  return undefined;
}

const DATE = /^(\d{4})-(\d{2})-(\d{2})$/;
const DATETIME = /^(\d{4}-\d{2}-\d{2})T([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$/;

/** What the runtime accepts as a `date`: a real calendar day, YYYY-MM-DD. */
export function isDate(text: string): boolean {
  const m = DATE.exec(text);
  if (!m) return false;
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
  return d.getUTCFullYear() === +m[1] && d.getUTCMonth() === +m[2] - 1 && d.getUTCDate() === +m[3];
}

/** What the runtime accepts as a `datetime`: RFC 3339, offset included. */
export function isDatetime(text: string): boolean {
  const m = DATETIME.exec(text);
  return !!m && isDate(m[1]);
}

/** A `datetime` as a `<input type="datetime-local">` shows it: this machine's wall clock. "" when it is not one. */
export function toLocalInput(datetime: string): string {
  if (!isDatetime(datetime)) return "";
  const d = new Date(datetime);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

/** What a `<input type="datetime-local">` holds, as a `datetime` in UTC. "" when the control is empty. */
export function fromLocalInput(local: string): string {
  const t = local ? new Date(local).getTime() : NaN;
  return Number.isNaN(t) ? "" : new Date(t).toISOString().replace(/\.\d+Z$/, "Z");
}

/** A refined string's problem, or undefined. A `path` is any text. */
function formatProblem(format: StringFormat | undefined, text: string): string | undefined {
  if (format === "url" && !isUrl(text)) return "not a url (https://host/…)";
  if (format === "datetime" && !isDatetime(text)) return "not a datetime (2026-01-31T09:30:00Z)";
  if (format === "date" && !isDate(text)) return "not a date (2026-01-31)";
  return undefined;
}

/** What the runtime accepts as a `url`: absolute, with a scheme and a host. */
export function isUrl(text: string): boolean {
  try {
    const u = new URL(text);
    return u.host !== "";
  } catch {
    return false;
  }
}

/** The properties of an object schema, in declaration order when it says it ("x-mhl-order"): a JSON object's keys carry none. */
function propertiesOf(s: Schema): SchemaField[] {
  const required = new Set(s.required ?? []);
  const order = s["x-mhl-order"] ?? [];
  const rank = (n: string) => (order.includes(n) ? order.indexOf(n) : order.length);
  return Object.entries(s.properties ?? {})
    .sort(([a], [b]) => rank(a) - rank(b))
    .map(([name, p]) => fieldOf(name, p, required.has(name)));
}

/**
 * The field a schema describes, whatever it is: a property of an object, or
 * a value on its own (name "": a list's item, a gate's scalar decision).
 */
export function fieldOf(name: string, schema: unknown, required: boolean): SchemaField {
  const p = (schema ?? {}) as Schema;
  const t = baseType(p);
  let kind: FieldKind = "json";
  if (p.enum && p.enum.every((v) => typeof v === "string")) kind = "enum";
  else if (t === "string" || t === "number" || t === "integer" || t === "boolean") kind = t;
  else if (t === "array" && p.items) kind = "list";
  else if (t === "object" && Object.keys(p.properties ?? {}).length > 0) kind = "object";
  return {
    name,
    kind,
    required,
    type: displayType(p),
    format: kind === "string" ? stringFormat(p) : undefined,
    def: p.default,
    description: p.description,
    variants: kind === "enum" ? (p.enum as string[]) : undefined,
    item: kind === "list" ? fieldOf("", p.items as Schema, true) : undefined,
    fields: kind === "object" ? propertiesOf(p) : undefined,
    stage: typeof p["x-mhl-stage"] === "string" ? p["x-mhl-stage"] : undefined,
  };
}

export function schemaFields(schema: unknown): SchemaField[] {
  return propertiesOf((schema ?? {}) as Schema);
}

/** A stage input with no default: a run that reaches its stage without it stops there to ask for it. */
export function pausesFor(f: SchemaField): boolean {
  return !!f.stage && f.def === undefined;
}

/** One step of a workflow's journey: the inputs it asks for — at the start, or on entering a stage. */
export interface JourneyStep {
  /** The stage; undefined for the start of the run. */
  stage?: string;
  fields: SchemaField[];
}

/**
 * The order a run asks for its inputs ("x-mhl-stages"): what it needs to
 * start, then each stage in run order with its own ([] for a stage that asks
 * for nothing). null for a workflow without stages — its form is flat.
 */
export function journeyOf(schema: unknown, fields: SchemaField[] = schemaFields(schema)): JourneyStep[] | null {
  const stages = ((schema ?? {}) as Schema)["x-mhl-stages"];
  if (!Array.isArray(stages) || stages.length === 0) return null;
  return [
    { fields: fields.filter((f) => !f.stage) },
    ...stages.map((st) => ({ stage: st.name, fields: fields.filter((f) => f.stage === st.name) })),
  ];
}

/**
 * The fields a request needs, by method. A tools/call can't resume a pause,
 * so a stage input the run would stop for is required up front; run/start
 * leaves it to the stage, which asks for it when the run gets there.
 */
export function fieldsFor(fields: SchemaField[], method: "tools/call" | "run/start"): SchemaField[] {
  if (method === "run/start") return fields;
  return fields.map((f) => (pausesFor(f) ? { ...f, required: true } : f));
}

/** What a blank field means, as its placeholder. */
export function placeholder(f: SchemaField): string {
  if (f.def !== undefined) return `default: ${JSON.stringify(f.def)}`;
  if (f.required) return "required";
  if (f.stage) return `or leave it to ${f.stage}`;
  return f.kind === "json" ? "JSON" : "";
}

export interface Built {
  args: Record<string, unknown>;
  /** A field's problem, by field name. */
  errors: Record<string, string>;
}

/**
 * A value as the form holds it while it is edited: a scalar is the text
 * typed (a number or a boolean too), a list an array of drafts, an object a
 * record of them. Nothing is refused here, so a half-typed value is kept;
 * `coerce` turns a draft into the value sent, or says what is wrong with it.
 */
export type Draft = string | Draft[] | { [key: string]: Draft };

/** A draft with nothing in it: left out of the arguments. */
export function isBlank(d: unknown): boolean {
  if (d === undefined || d === null) return true;
  if (typeof d === "string") return d.trim() === "";
  if (Array.isArray(d)) return d.every(isBlank);
  if (typeof d === "object") return Object.values(d as object).every(isBlank);
  return false;
}

/** The draft that edits `value` as a field of this kind (a previous call's argument, a default). */
export function draftOf(f: SchemaField, value: unknown): Draft {
  if (value === undefined || value === null) return "";
  if (f.kind === "list" && Array.isArray(value)) return value.map((v) => draftOf(f.item as SchemaField, v));
  if (f.kind === "object" && typeof value === "object" && !Array.isArray(value)) {
    const out: { [key: string]: Draft } = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      const sub = f.fields?.find((x) => x.name === k);
      out[k] = sub ? draftOf(sub, v) : JSON.stringify(v);
    }
    return out;
  }
  if (f.kind === "json" || f.kind === "list" || f.kind === "object") return JSON.stringify(value);
  return String(value);
}

export type Coerced = { ok: true; value: unknown } | { ok: false; error: string };

const bad = (error: string): Coerced => ({ ok: false, error });

/** A draft's text, when it is one: a list or object draft has none. */
function textOf(d: unknown): string | undefined {
  if (typeof d === "string") return d;
  if (typeof d === "number" || typeof d === "boolean") return String(d);
  return undefined;
}

/**
 * The value a draft of this field stands for, or its problem, located inside
 * a list or an object (`[1]: not a url`, `repo: required`). The draft is not
 * blank: the caller leaves a blank one out.
 */
export function coerce(f: SchemaField, draft: unknown): Coerced {
  const text = textOf(draft);
  switch (f.kind) {
    case "string": {
      if (text === undefined) return bad("not a text");
      const problem = formatProblem(f.format, text.trim());
      if (problem) return bad(problem);
      return { ok: true, value: f.format && f.format !== "path" ? text.trim() : text };
    }
    case "enum":
      if (text === undefined || (f.variants && !f.variants.includes(text))) return bad(`not one of ${(f.variants ?? []).join(", ")}`);
      return { ok: true, value: text };
    case "number":
    case "integer": {
      const n = text === undefined ? NaN : Number(text.trim());
      if (!Number.isFinite(n)) return bad("not a number");
      if (f.kind === "integer" && !Number.isInteger(n)) return bad("not an integer");
      return { ok: true, value: n };
    }
    case "boolean":
      if (text === "true" || text === "false") return { ok: true, value: text === "true" };
      return bad("true or false");
    case "list": {
      let items = draft;
      if (typeof items === "string") {
        try {
          items = JSON.parse(items);
        } catch {
          return bad("not valid JSON");
        }
      }
      if (!Array.isArray(items)) return bad("not a list");
      const out: unknown[] = [];
      for (const [i, d] of items.entries()) {
        if (isBlank(d)) continue; // an empty row is not an item
        const c = coerce(f.item as SchemaField, d);
        if (!c.ok) return bad(`[${i + 1}]: ${c.error}`);
        out.push(c.value);
      }
      return { ok: true, value: out };
    }
    case "object": {
      let obj = draft;
      if (typeof obj === "string") {
        try {
          obj = JSON.parse(obj);
        } catch {
          return bad("not valid JSON");
        }
      }
      if (typeof obj !== "object" || obj === null || Array.isArray(obj)) return bad("not an object");
      const src = obj as Record<string, unknown>;
      const out: Record<string, unknown> = {};
      const known = new Set((f.fields ?? []).map((x) => x.name));
      for (const sub of f.fields ?? []) {
        const d = src[sub.name];
        if (isBlank(d)) {
          if (sub.required && sub.def === undefined) return bad(`${sub.name}: required`);
          continue;
        }
        const c = coerce(sub, d);
        if (!c.ok) return bad(`${sub.name}: ${c.error}`);
        out[sub.name] = c.value;
      }
      // A key the schema does not declare (an object accepts more) is kept as it came.
      for (const [k, v] of Object.entries(src)) if (!known.has(k)) out[k] = v;
      return { ok: true, value: out };
    }
    case "json":
      if (typeof draft !== "string") return { ok: true, value: draft };
      try {
        return { ok: true, value: JSON.parse(draft) };
      } catch {
        return bad("not valid JSON");
      }
  }
}

/**
 * A top-level field's form value as a draft: the text itself for a scalar,
 * the JSON of its draft for a list or an object. null when a list's or an
 * object's text is not the JSON of one (typed by hand in an older form).
 */
export function parseDraft(f: SchemaField, raw: string): Draft | null {
  if (f.kind !== "list" && f.kind !== "object") return raw;
  if (raw.trim() === "") return f.kind === "list" ? [] : {};
  try {
    const v = JSON.parse(raw);
    if (f.kind === "list" ? Array.isArray(v) : typeof v === "object" && v !== null && !Array.isArray(v)) return v as Draft;
  } catch {
    // falls through
  }
  return null;
}

/**
 * The form value of a top-level field's draft. A list or an object with
 * nothing in it is blank, so the server's default applies, unless the field
 * is required: then it is sent empty.
 */
export function formatDraft(f: SchemaField, draft: Draft): string {
  if (typeof draft === "string") return draft;
  if (isBlank(draft) && !(f.required && f.def === undefined)) return "";
  return JSON.stringify(draft);
}

/** The `arguments` object for the form's values. */
export function buildArguments(fields: SchemaField[], values: Record<string, string>): Built {
  const args: Record<string, unknown> = {};
  const errors: Record<string, string> = {};
  for (const f of fields) {
    const raw = values[f.name] ?? "";
    if (raw.trim() === "") {
      if (f.required && f.def === undefined) errors[f.name] = "required";
      continue;
    }
    const c = coerce(f, raw);
    if (c.ok) args[f.name] = c.value;
    else errors[f.name] = c.error;
  }
  return { args, errors };
}

/** The form values that reproduce `args` (to edit a previous call's arguments again). */
export function valuesFor(fields: SchemaField[], args: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) {
    const v = args[f.name];
    if (v === undefined) continue;
    const d = draftOf(f, v);
    out[f.name] = typeof d === "string" ? d : JSON.stringify(d);
  }
  return out;
}
