// The decision form a paused run's gate asks for — `pause(..., decision: T)`
// reports `awaiting.schema`, T as JSON Schema (execsvc.Awaiting). These turn
// that schema into form fields and the filled-in fields back into the
// decision value `mhl run --resume --decision` takes.
//
// The fields are the MCP form's (mcp/schema.ts), so a decision is drawn and
// checked like a tool's arguments: a `path` has its pickers, a `date` its
// calendar, a list its rows, an object its own fields.
import { coerce, fieldOf, isBlank, parseDraft, schemaFields, type SchemaField } from "../mcp/schema";

export type DecisionField = SchemaField;

/** The fields of a decision of type `schema`: one per property of an object, else one, unnamed, for the value itself. */
export function decisionFields(schema: unknown): DecisionField[] {
  const s = (schema ?? {}) as { type?: string; properties?: Record<string, unknown> };
  if (s.type === "object" && s.properties) return schemaFields(schema);
  return [fieldOf("", schema, true)];
}

/**
 * A field's starting value: the first variant of an enum and false for a
 * bool, so a decision made of those can be sent as it opens; else empty.
 */
export function initialValue(f: DecisionField): string {
  if (f.kind === "enum") return f.variants?.[0] ?? "";
  if (f.kind === "boolean") return "false";
  return "";
}

/** A field's value, or an error naming the field (a scalar decision is "the decision"). */
function parse(f: DecisionField, raw: string): unknown {
  const c = coerce(f, raw);
  if (!c.ok) throw new Error(`${f.name || "the decision"}: ${c.error}`);
  return c.value;
}

/** Whether a field's form value has nothing in it: no text, or a list or an object with nothing filled in. */
function blank(f: DecisionField, raw: string): boolean {
  if (raw.trim() === "") return true;
  const d = parseDraft(f, raw);
  return d !== null && typeof d !== "string" && isBlank(d);
}

/**
 * The decision the filled-in `values` (by field name) make. An optional
 * field left empty is omitted; a required one is an error. A scalar decision
 * is taken as typed: an empty text is a decision too.
 */
export function buildDecision(fields: DecisionField[], values: Record<string, string>): unknown {
  if (fields.length === 1 && fields[0].name === "") {
    const f = fields[0];
    const raw = values[""] ?? "";
    if (raw === "" && f.kind === "string" && !f.format) return "";
    if (blank(f, raw) && f.kind !== "list" && f.kind !== "object") throw new Error("the decision is required");
    return parse(f, raw === "" ? (f.kind === "list" ? "[]" : "{}") : raw);
  }
  const out: Record<string, unknown> = {};
  for (const f of fields) {
    const raw = values[f.name] ?? "";
    if (blank(f, raw)) {
      if (f.required) throw new Error(`${f.name} is required`);
      continue;
    }
    out[f.name] = parse(f, raw);
  }
  return out;
}
