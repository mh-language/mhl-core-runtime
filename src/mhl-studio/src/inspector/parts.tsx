// The pieces the workflow and step inspectors are built from: text that edits
// in place, collapsible sections, the input form, the problems bar.
import { useEffect, useRef, useState } from "react";
import { ChevronDown, ChevronRight, ChevronUp, CircleAlert, CircleCheck, Split, Trash2 } from "lucide-react";
import { revealPosition } from "../app/controller";
import { useStore } from "../app/store";
import type { Diagnostic, GraphNode, WfInput } from "../lib/types";

export const INPUT_TYPES = ["string", "number", "bool", "object", "string[]", "number[]"];

/**
 * Text that reads as text and edits where it is: blur or Enter commits
 * (⌘/Ctrl+Enter when `multiline`, where Enter is a new line), Esc reverts.
 */
export function Inline(props: { value: string; label: string; placeholder?: string; className?: string; multiline?: boolean; onCommit: (v: string) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  // Not a form control, so the inspector's disabled fieldset does not reach it.
  const stale = useStore((s) => s.stale);
  useEffect(() => {
    if (ref.current && ref.current.textContent !== props.value) ref.current.textContent = props.value;
  }, [props.value]);
  return (
    <div
      ref={ref}
      className={`insp-inline ${props.className ?? ""}`}
      contentEditable={stale ? false : "plaintext-only"}
      suppressContentEditableWarning
      role="textbox"
      aria-label={props.label}
      aria-multiline={!!props.multiline}
      data-placeholder={props.placeholder}
      spellCheck={false}
      onBlur={(e) => {
        const v = (e.currentTarget.textContent ?? "").trim();
        if (v !== props.value) props.onCommit(v);
        // A refused edit leaves the value as it was: show it again.
        else e.currentTarget.textContent = props.value;
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter" && (!props.multiline || e.metaKey || e.ctrlKey)) {
          e.preventDefault();
          e.currentTarget.blur();
        }
        if (e.key === "Escape") {
          e.currentTarget.textContent = props.value;
          e.currentTarget.blur();
        }
      }}
    />
  );
}

/** Which sections the user folded, by id: kept while the app runs, across selections. */
const folded = new Set<string>();

export function Section(props: { id: string; title: string; count?: number; action?: React.ReactNode; children: React.ReactNode }) {
  const [open, setOpen] = useState(!folded.has(props.id));
  const toggle = () => {
    if (open) folded.add(props.id);
    else folded.delete(props.id);
    setOpen(!open);
  };
  return (
    <section className="insp-section">
      <div className="insp-section-head">
        <button className="insp-section-toggle" aria-expanded={open} onClick={toggle}>
          {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          {props.title}
          {props.count !== undefined && <span className="insp-count">{props.count}</span>}
        </button>
        {open && props.action}
      </div>
      {open && <div className="insp-section-body">{props.children}</div>}
    </section>
  );
}

export function TypeSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  // A type the list does not offer (a declared shape, an enum) stays selectable.
  const all = INPUT_TYPES.includes(value) ? INPUT_TYPES : [value, ...INPUT_TYPES];
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)} className="mono">
      {all.map((t) => (
        <option key={t}>{t}</option>
      ))}
    </select>
  );
}

/** One input's form: adds when there is no `input`, else edits it. `onSave` resolves false when the edit was refused. */
export function InputForm(props: {
  input?: WfInput;
  onSave: (name: string, type: string, def: string) => Promise<boolean>;
  onRemove?: () => void;
  onDone: () => void;
}) {
  const { input, onDone } = props;
  const [name, setName] = useState(input?.name ?? "");
  const [type, setType] = useState(input?.type ?? "string");
  const [def, setDef] = useState(input?.default ?? "");
  const save = () => {
    if (!name.trim()) return;
    void props.onSave(name.trim(), type, def).then((ok) => ok && onDone());
  };
  const keys = (e: React.KeyboardEvent) => {
    if (e.key === "Enter") save();
    if (e.key === "Escape") onDone();
  };
  return (
    <div className="insp-form">
      <label>
        <span>Name</span>
        <input autoFocus className="mono" value={name} placeholder="e.g. repo" spellCheck={false} onChange={(e) => setName(e.target.value)} onKeyDown={keys} />
      </label>
      <div className="insp-form-2">
        <label>
          <span>Type</span>
          <TypeSelect value={type} onChange={setType} />
        </label>
        <label>
          <span>Default</span>
          <input className="mono" value={def} placeholder="none — required" spellCheck={false} onChange={(e) => setDef(e.target.value)} onKeyDown={keys} />
        </label>
      </div>
      <div className="insp-form-actions">
        {props.onRemove && (
          <button className="insp-btn danger" onClick={props.onRemove}>
            <Trash2 size={13} /> Remove
          </button>
        )}
        <span className="spacer" />
        <button className="insp-btn" onClick={onDone}>
          Cancel
        </button>
        <button className="insp-btn primary" disabled={!name.trim()} onClick={save}>
          {input ? "Save" : "Add input"}
        </button>
      </div>
    </div>
  );
}

/** What the caller owes an input: nothing (its default), or a value — at the start, or on entering its stage. */
export function Requirement({ input }: { input: WfInput }) {
  if (input.default !== undefined) {
    return (
      <span className="insp-default mono" title={`default: ${input.default}`}>
        = {input.default}
      </span>
    );
  }
  return (
    <span className="insp-required" title={input.stage ? `no default: the run pauses on entering ${input.stage} until it is given` : "no default: the run needs a value to start"}>
      {input.stage ? "on entry" : "required"}
    </span>
  );
}

export function Switch({ on, onChange, label }: { on: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <button role="switch" aria-checked={on} aria-label={label} className={`insp-switch ${on ? "on" : ""}`} onClick={() => onChange(!on)}>
      <i />
    </button>
  );
}

/** A property's value as written, without its `name:` and the indent its lines share. */
export function propValue(text: string, name: string): string {
  const [first, ...rest] = text.replace(new RegExp(`^${name}\\s*:\\s*`), "").split("\n");
  const indents = rest.filter((l) => l.trim()).map((l) => l.length - l.trimStart().length);
  const indent = indents.length ? Math.min(...indents) : 0;
  return [first, ...rest.map((l) => l.slice(indent))].join("\n");
}

/** The glyph of a step in a list: a parallel group, a choice, or a plain step. */
export function StepGlyph({ node }: { node: GraphNode }) {
  if (node.kind === "parallel") return <Split size={13} className="insp-glyph" />;
  if (node.choice) return <Split size={13} className="insp-glyph insp-rot" />;
  return <span className="insp-dot" />;
}

/**
 * The open file's problems, docked under the inspector whatever is selected:
 * one line when there are none, a count that opens the list otherwise. A
 * problem of this file puts the cursor on it.
 */
export function ProblemsBar() {
  const diagnostics = useStore((s) => s.diagnostics);
  const [open, setOpen] = useState(false);
  const errors = diagnostics.filter((d) => d.severity !== "warning").length;
  const warnings = diagnostics.length - errors;
  if (diagnostics.length === 0) {
    return (
      <footer className="insp-problems ok">
        <div className="insp-problems-bar">
          <CircleCheck size={14} /> No problems
        </div>
      </footer>
    );
  }
  const count = (n: number, word: string) => (n ? `${n} ${word}${n === 1 ? "" : "s"}` : "");
  return (
    <footer className={`insp-problems ${errors ? "bad" : "warn"}`}>
      {open && (
        <ul>
          {diagnostics.map((d, i) => (
            <ProblemRow key={i} d={d} />
          ))}
        </ul>
      )}
      <button className="insp-problems-bar" aria-expanded={open} onClick={() => setOpen(!open)}>
        <CircleAlert size={14} />
        {[count(errors, "error"), count(warnings, "warning")].filter(Boolean).join(", ")}
        {open ? <ChevronDown size={14} /> : <ChevronUp size={14} />}
      </button>
    </footer>
  );
}

function ProblemRow({ d }: { d: Diagnostic }) {
  const where = `${d.file ? `${d.file}:` : ""}${d.line}:${d.column}`;
  const body = (
    <>
      <CircleAlert size={13} />
      <span>
        {d.message}
        <em className="mono">{where}</em>
      </span>
    </>
  );
  // Another file's problem is named, not opened: its path is as lint printed it.
  if (d.file) return <li className={d.severity === "warning" ? "warning" : ""}>{body}</li>;
  return (
    <li className={d.severity === "warning" ? "warning" : ""}>
      <button title="Show in code" onClick={() => void revealPosition(d.line, d.column)}>
        {body}
      </button>
    </li>
  );
}
