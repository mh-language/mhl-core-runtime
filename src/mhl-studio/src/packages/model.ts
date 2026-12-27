// Packages of a project: what `mhl extension list --format json` reports
// (the installed ones with what they declare, and the runtime's official
// list), and how a filled-in form becomes an `extension` declaration. The
// studio reads no manifest and writes no value mhl would not: every field is
// one of the forms below, checked before it reaches the file.

/** One property of a declaration kind (extension.PropertySpec). */
export interface PropertySpec {
  name: string;
  type: string;
  required?: boolean;
  documentation?: string;
  /** The closed set of strings it accepts. */
  values?: string[];
  /** The whole value is a credential. */
  sensitive?: boolean;
  /** An object's entries that are credentials (`Authorization`, ...). */
  sensitive_keys?: string[];
}

export interface MethodSpec {
  name: string;
  signature?: string;
  documentation?: string;
}

/** One declaration kind a package serves (extension.DeclarationSpec). */
export interface DeclarationSpec {
  kind: string;
  documentation?: string;
  properties?: PropertySpec[];
  methods?: MethodSpec[];
}

export interface InstalledPackage {
  id: string;
  version: string;
  /** project (locked by this folder) | bundled (shipped with the runtime) */
  origin: string;
  ok: boolean;
  problem?: string;
  shadowed?: boolean;
  declarations: DeclarationSpec[];
}

export interface OfficialPackage {
  id: string;
  kinds: string[];
  summary: string;
  installed: boolean;
}

export interface Catalog {
  version: number;
  installed: InstalledPackage[];
  official: OfficialPackage[];
}

/** A package as the list shows it: installed, official, or both. */
export interface PackageRow {
  id: string;
  kinds: string[];
  summary: string;
  official: boolean;
  installed: InstalledPackage | null;
}

/** Kinds a file does not declare: the runtime is pointed at the package another way. */
export const UNDECLARED: Record<string, string> = {
  telemetry: "Not declared in a file: set MHL_TELEMETRY to the package id when running or serving, and its OTEL_* variables.",
};

/** The rows of the list: what the project has first, then the official packages it lacks, each by id. */
export function packageRows(c: Catalog): PackageRow[] {
  const rows = new Map<string, PackageRow>();
  for (const p of c.installed) {
    if (p.shadowed) continue;
    rows.set(p.id, { id: p.id, kinds: p.declarations.map((d) => d.kind), summary: firstSentence(p.declarations[0]?.documentation ?? ""), official: false, installed: p });
  }
  for (const o of c.official) {
    const have = rows.get(o.id);
    if (have) rows.set(o.id, { ...have, official: true, summary: o.summary || have.summary, kinds: have.kinds.length ? have.kinds : o.kinds });
    else rows.set(o.id, { id: o.id, kinds: o.kinds, summary: o.summary, official: true, installed: null });
  }
  return [...rows.values()].sort((a, b) => Number(!a.installed) - Number(!b.installed) || a.id.localeCompare(b.id));
}

export function firstSentence(text: string): string {
  const flat = text.replace(/\s+/g, " ").trim();
  const end = flat.search(/\.(\s|$)/);
  return end < 0 ? flat : flat.slice(0, end + 1);
}

/** How a field's text is read. */
export type FieldMode = "value" | "env" | "expr";

export interface FieldValue {
  mode: FieldMode;
  text: string;
}

/** What the form draws for a property. */
export type FieldKind = "choice" | "string" | "list" | "map" | "bool" | "number" | "duration" | "expr";

export function fieldKind(p: PropertySpec): FieldKind {
  if (p.values?.length) return "choice";
  switch (p.type) {
    case "string":
    case "path":
    case "url":
    case "datetime":
    case "date":
      return "string";
    case "string[]":
      return "list";
    case "object":
      return "map";
    case "bool":
      return "bool";
    case "number":
      return "number";
    case "duration":
      return "duration";
    default:
      return "expr";
  }
}

/** A field starts reading a credential from the environment, anything else as a value. */
export function initialField(p: PropertySpec): FieldValue {
  return { mode: p.sensitive && fieldKind(p) === "string" ? "env" : fieldKind(p) === "expr" ? "expr" : "value", text: "" };
}

const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/;
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

const str = (s: string) => JSON.stringify(s);

/** `Key = value` lines of a map field; a value written `env:NAME` is read from the environment. */
export function parseMap(text: string): { entries: [string, string][]; error?: string } {
  const entries: [string, string][] = [];
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const eq = line.indexOf("=");
    if (eq <= 0) return { entries, error: `"${line}": write one entry per line, as Key = value` };
    const key = line.slice(0, eq).trim();
    const value = line.slice(eq + 1).trim();
    const env = /^env:(.*)$/.exec(value);
    if (env && !ENV_NAME.test(env[1].trim())) return { entries, error: `"${value}": after env: comes a variable name` };
    entries.push([key, env ? `env(${str(env[1].trim())})` : str(value)]);
  }
  return { entries };
}

/**
 * The mhl expression a field stands for: null when it is blank (the property
 * is left out), or the reason it cannot be written.
 */
export function fieldExpr(p: PropertySpec, v: FieldValue): { expr: string | null; error?: string } {
  const text = v.text.trim();
  if (!text) return { expr: null, error: p.required ? "required" : undefined };
  if (v.mode === "expr") return { expr: text };
  if (v.mode === "env") {
    if (!ENV_NAME.test(text)) return { expr: null, error: "an environment variable name, such as API_TOKEN" };
    // In an extension property env() fails closed and is masked; a value that is not a credential stays readable.
    return { expr: p.sensitive ? `env(${str(text)})` : `env(${str(text)}, sensitive: false)` };
  }
  switch (fieldKind(p)) {
    case "choice":
      return p.values!.includes(text) ? { expr: str(text) } : { expr: null, error: `one of ${p.values!.join(", ")}` };
    case "string":
      return { expr: str(v.text) };
    case "list":
      return {
        expr: `[${v.text
          .split("\n")
          .map((l) => l.trim())
          .filter(Boolean)
          .map(str)
          .join(", ")}]`,
      };
    case "map": {
      const m = parseMap(v.text);
      if (m.error) return { expr: null, error: m.error };
      return { expr: `{ ${m.entries.map(([k, e]) => `${IDENT.test(k) ? k : str(k)}: ${e}`).join(", ")} }` };
    }
    case "bool":
      return text === "true" || text === "false" ? { expr: text } : { expr: null, error: "true or false" };
    case "number":
      return /^-?\d+(\.\d+)?$/.test(text) ? { expr: text } : { expr: null, error: "a number" };
    case "duration":
      return /^\d+(ms|s|m|h|d)$/.test(text) ? { expr: text } : { expr: null, error: "a duration such as 30s, 2m or 1h" };
    default:
      return { expr: text };
  }
}

/** A declaration name: PascalCase, as the style guide asks. */
export function nameProblem(name: string, taken: string[]): string | null {
  if (!name) return "give it a name";
  if (!/^[A-Z][A-Za-z0-9]*$/.test(name)) return "PascalCase: a capital letter, then letters and digits";
  if (taken.includes(name)) return `${name} is already declared in that file`;
  return null;
}

/** A starting name for a declaration of `kind` that `taken` does not have. */
export function suggestName(kind: string, taken: string[]): string {
  const base = kind.replace(/(^|[^A-Za-z0-9]+)([A-Za-z0-9])/g, (_, __, c: string) => c.toUpperCase()) || "Extension";
  if (!taken.includes(base)) return base;
  for (let i = 2; ; i++) if (!taken.includes(`${base}${i}`)) return `${base}${i}`;
}

export interface DeclarationForm {
  id: string;
  kind: string;
  name: string;
  /** Whether to write the declaration so another file can import it. */
  exported: boolean;
  values: Record<string, FieldValue>;
}

/**
 * The `extension` declaration the form describes, or each field's problem.
 * `from "<id>"` is always written: the declaration then means this package
 * whatever else the project installs later.
 */
export function renderDeclaration(spec: DeclarationSpec, form: DeclarationForm): { text: string; errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const lines: string[] = [];
  for (const p of spec.properties ?? []) {
    const r = fieldExpr(p, form.values[p.name] ?? initialField(p));
    if (r.error) errors[p.name] = r.error;
    else if (r.expr !== null) lines.push(`    ${p.name}: ${r.expr}`);
  }
  const head = `${form.exported ? "export " : ""}extension ${form.kind} ${form.name} from ${str(form.id)}`;
  return { text: lines.length ? `${head} {\n${lines.join("\n")}\n}` : `${head} {\n}`, errors };
}

/** The label a property's description starts with ("stdio: the server…" → "stdio"), if any. */
export function groupOf(p: PropertySpec): string | null {
  return /^([a-z][a-z0-9-]{1,15}):\s/.exec(p.documentation ?? "")?.[1] ?? null;
}

/**
 * The settings a package's properties fall into, when its descriptions say
 * so. Null unless at least two labels exist: then the form shows one setting
 * at a time. A property with no label belongs to all of them.
 */
export function propertyGroups(props: PropertySpec[]): string[] | null {
  const groups: string[] = [];
  for (const p of props) {
    const g = groupOf(p);
    if (g && !groups.includes(g)) groups.push(g);
  }
  return groups.length >= 2 ? groups : null;
}

/** A property's description without its group label. */
export function docOf(p: PropertySpec): string {
  const doc = p.documentation ?? "";
  const g = groupOf(p);
  const rest = g ? doc.slice(g.length + 1).trim() : doc;
  return rest ? rest[0].toUpperCase() + rest.slice(1) : rest;
}

/** What a filled-in field shows when its card is closed. */
export function valueSummary(p: PropertySpec, v: FieldValue): string {
  const text = v.text.trim();
  if (!text) return "";
  if (v.mode === "env") return "$" + text;
  if (v.mode === "expr") return text;
  const kind = fieldKind(p);
  if (kind !== "list" && kind !== "map") return text;
  const lines = text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);
  return kind === "list" ? lines.join(" ") : `${lines.length} ${lines.length === 1 ? "entry" : "entries"}`;
}

/** Whether a row matches what was typed in the list's search box: every word, in its id, kinds or summary. */
export function matchesQuery(row: Pick<PackageRow, "id" | "kinds" | "summary">, query: string): boolean {
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean);
  const hay = `${row.id} ${row.kinds.join(" ")} ${row.summary}`.toLowerCase();
  return terms.every((t) => hay.includes(t));
}

/** A name for a kind, for people: what the list groups packages under. */
export const KIND_LABEL: Record<string, string> = {
  mcp: "MCP servers",
  a2a: "Remote agents",
  model: "Models",
  data: "Data",
  rag: "Retrieval",
  state: "Server state",
  telemetry: "Tracing",
};
