import { useMemo, useState } from "react";
import type { Awaiting } from "../lib/types";
import { FieldInput } from "../mcp/FieldInput";
import { buildDecision, decisionFields, initialValue } from "./decision";

/**
 * The form a run paused at a gate (`pause(..., decision: T)`) is resumed from: one field per part of T,
 * each drawn by the MCP form's controls (mcp/FieldInput.tsx).
 * `submitLabel` names the button (the MCP bench's run/resume).
 */
export function DecisionForm({
  awaiting,
  reason,
  onSubmit,
  submitLabel = "Resume with decision",
}: {
  awaiting: Pick<Awaiting, "step" | "type" | "schema" | "name" | "description">;
  reason: string;
  onSubmit: (decision: unknown) => void;
  submitLabel?: string;
}) {
  const fields = useMemo(() => decisionFields(awaiting.schema), [awaiting.schema]);
  // T is one value (bool, string, an enum, …), not an object of fields.
  const scalar = fields.length === 1 && !fields[0].name;
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(fields.map((f) => [f.name, initialValue(f)])));
  const [error, setError] = useState<string | null>(null);
  const setField = (name: string, v: string) => setValues((s) => ({ ...s, [name]: v }));
  const submit = () => {
    try {
      onSubmit(buildDecision(fields, values));
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  };
  return (
    <div className="approval decision-form">
      <h4>
        Waiting for a decision <span className="mono muted">· {awaiting.type}</span>
      </h4>
      <p>{reason || `The run paused at ${awaiting.step}.`}</p>
      {/* A decision of an object type: its doc says what the whole of it means. */}
      {awaiting.description && !scalar && <p className="decision-doc muted small">{awaiting.description}</p>}
      {fields.map((f) => {
        // A scalar decision is labelled by the name the program binds it to (`var approved = pause(...)`).
        const label = f.name || awaiting.name || awaiting.type;
        const doc = scalar ? awaiting.description : f.description;
        return (
          <div key={f.name || "value"} className="decision-field">
            <span className="mono" title={f.type}>
              {label}
              {f.required ? "" : "?"}
            </span>
            {/* Enter sends the form from a one-line control, not from a JSON box, where it is a new line. */}
            <div className="decision-control" onKeyDown={(e) => e.key === "Enter" && !(e.target instanceof HTMLTextAreaElement) && !(e.target instanceof HTMLButtonElement) && submit()}>
              <FieldInput field={f} value={values[f.name] ?? ""} onChange={(v) => setField(f.name, v)} />
            </div>
            {doc && <span />}
            {doc && <span className="decision-doc muted small">{doc}</span>}
          </div>
        );
      })}
      {error && <p className="problem small">{error}</p>}
      <p className="muted small">The step resumes with this decision — it answers this gate only; the next gate the run reaches asks again.</p>
      <button className="btn small primary" onClick={submit}>
        {submitLabel}
      </button>
    </div>
  );
}
