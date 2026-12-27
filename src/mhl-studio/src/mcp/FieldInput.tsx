// One control per kind of input, so a field looks like what it holds: a
// number steps, a boolean is a pair of buttons, an enum a menu, a `path` has
// file and folder pickers, a `date`/`datetime` a calendar, a list is rows of
// its item's control and an object its properties, each with their own. Only
// a value the schema says nothing about is typed as JSON.
//
// The form keeps one string per field (./schema.ts): the text of a scalar,
// the JSON of a list's or an object's draft. Nothing is refused while it is
// typed; `buildArguments` says what is wrong.
import { useEffect, useRef, useState } from "react";
import { Calendar, ChevronLeft, ChevronRight, File, Files, Folder, Plus, X } from "lucide-react";
import { open as openDialog } from "@tauri-apps/plugin-dialog";
import { ICON } from "../lib/icons";
import { useStore as useApp } from "../app/store";
import { isoDay, localNow, monthGrid, MONTHS, shiftMonth, splitLocal, WEEKDAYS } from "./calendar";
import { formatDraft, fromLocalInput, isDate, parseDraft, placeholder, toLocalInput, type Draft, type SchemaField } from "./schema";

const SMALL = { ...ICON, size: 14 };

/** A top-level field of the form: its string value, drawn by kind. */
export function FieldInput({ field, value, onChange, disabled }: { field: SchemaField; value: string; onChange: (value: string) => void; disabled?: boolean }) {
  const draft = parseDraft(field, value);
  // A list or an object whose text is not one (typed by hand in an older form): shown as it is, to be fixed.
  if (draft === null) return <JsonInput value={value} onChange={onChange} disabled={disabled} hint={placeholder(field)} />;
  return <DraftInput field={field} draft={draft} onChange={(d) => onChange(formatDraft(field, d))} disabled={disabled} hint={placeholder(field)} />;
}

interface DraftProps {
  field: SchemaField;
  draft: Draft;
  onChange: (draft: Draft) => void;
  disabled?: boolean;
  /** What a blank value means, shown in its place. */
  hint?: string;
}

function DraftInput({ field, draft, onChange, disabled, hint = "" }: DraftProps) {
  const text = typeof draft === "string" ? draft : "";
  switch (field.kind) {
    case "enum":
      return (
        <select className="mono" disabled={disabled} value={text} onChange={(e) => onChange(e.target.value)}>
          <option value="">{hint || "—"}</option>
          {(field.variants ?? []).map((x) => (
            <option key={x} value={x}>
              {x}
            </option>
          ))}
        </select>
      );
    case "boolean":
      return <BoolInput value={text} onChange={onChange} disabled={disabled} hint={hint} />;
    case "number":
    case "integer":
      return (
        <input
          className="mono mcp-num"
          type="number"
          inputMode={field.kind === "integer" ? "numeric" : "decimal"}
          step={field.kind === "integer" ? 1 : "any"}
          disabled={disabled}
          placeholder={hint}
          value={text}
          onChange={(e) => onChange(e.target.value)}
        />
      );
    case "list":
      return <ListInput field={field} draft={Array.isArray(draft) ? draft : []} onChange={onChange} disabled={disabled} hint={hint} />;
    case "object":
      return <ObjectInput field={field} draft={typeof draft === "object" && !Array.isArray(draft) ? draft : {}} onChange={onChange} disabled={disabled} />;
    case "json":
      return <JsonInput value={text} onChange={onChange} disabled={disabled} hint={hint} />;
    case "string":
      return <TextInput field={field} value={text} onChange={onChange} disabled={disabled} hint={hint} />;
  }
}

/** A string, by what it holds: a path with its pickers, a date with its calendar, a url, or plain text. */
function TextInput({ field, value, onChange, disabled, hint }: { field: SchemaField; value: string; onChange: (v: string) => void; disabled?: boolean; hint: string }) {
  if (field.format === "path") {
    return (
      <div className="mcp-path-field">
        <input className="mono" disabled={disabled} placeholder={hint} value={value} onChange={(e) => onChange(e.target.value)} />
        <PathPick directory={false} disabled={disabled} from={value} onPick={onChange} />
        <PathPick directory disabled={disabled} from={value} onPick={onChange} />
      </div>
    );
  }
  if (field.format === "datetime" || field.format === "date") {
    return (
      <div className="mcp-path-field">
        <input className="mono" disabled={disabled} placeholder={hint || (field.format === "date" ? "2026-01-31" : "2026-01-31T09:30:00Z")} value={value} onChange={(e) => onChange(e.target.value)} />
        <DatePick time={field.format === "datetime"} disabled={disabled} value={value} onPick={onChange} />
      </div>
    );
  }
  if (field.format === "url") {
    return <input className="mono" type="url" inputMode="url" spellCheck={false} autoCapitalize="off" disabled={disabled} placeholder={hint || "https://"} value={value} onChange={(e) => onChange(e.target.value)} />;
  }
  return <input className="mono" disabled={disabled} placeholder={hint} value={value} onChange={(e) => onChange(e.target.value)} />;
}

/** true, false, or neither: pressing the chosen one again leaves the field blank, so the default applies. */
function BoolInput({ value, onChange, disabled, hint }: { value: string; onChange: (v: string) => void; disabled?: boolean; hint: string }) {
  return (
    <div className="mcp-bool" role="group">
      {["true", "false"].map((x) => (
        <button key={x} type="button" className={`mono ${value === x ? "on" : ""}`} aria-pressed={value === x} disabled={disabled} onClick={() => onChange(value === x ? "" : x)}>
          {x}
        </button>
      ))}
      {value === "" && hint && <span className="muted small">{hint}</span>}
    </div>
  );
}

/** A value the schema does not describe, as JSON. */
function JsonInput({ value, onChange, disabled, hint }: { value: string; onChange: (v: string) => void; disabled?: boolean; hint: string }) {
  return (
    <textarea
      className="mono mcp-json-field"
      rows={Math.min(8, Math.max(1, value.split("\n").length))}
      spellCheck={false}
      disabled={disabled}
      placeholder={hint || "JSON"}
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  );
}

/** A list: one row per item, each drawn as the item's kind, and a button to add one. */
function ListInput({ field, draft, onChange, disabled, hint }: { field: SchemaField; draft: Draft[]; onChange: (d: Draft) => void; disabled?: boolean; hint: string }) {
  const item = field.item as SchemaField;
  const root = useApp((s) => s.root);
  const blank: Draft = item.kind === "list" ? [] : item.kind === "object" ? {} : "";
  const set = (i: number, d: Draft) => onChange(draft.map((x, j) => (j === i ? d : x)));
  const paths = item.kind === "string" && item.format === "path";
  const addFiles = async () => {
    const picked = await openDialog({ directory: false, multiple: true, title: "Choose files", defaultPath: root || undefined });
    const list = Array.isArray(picked) ? picked : typeof picked === "string" ? [picked] : [];
    if (list.length) onChange([...draft.filter((d) => d !== ""), ...list]);
  };
  return (
    <div className="mcp-list">
      {draft.map((d, i) => (
        <div key={i} className="mcp-list-row">
          <span className="mcp-list-index muted mono">{i + 1}</span>
          <div className="mcp-list-item">
            <DraftInput field={item} draft={d} onChange={(x) => set(i, x)} disabled={disabled} />
          </div>
          <button type="button" className="icon-btn mcp-path-pick" disabled={disabled} title="Remove this item" aria-label={`Remove item ${i + 1}`} onClick={() => onChange(draft.filter((_, j) => j !== i))}>
            <X {...SMALL} />
          </button>
        </div>
      ))}
      <div className="mcp-list-add">
        <button type="button" className="link small" disabled={disabled} onClick={() => onChange([...draft, blank])}>
          <Plus {...SMALL} /> Add {item.type === "any" ? "an item" : item.type}
        </button>
        {paths && (
          <button type="button" className="link small" disabled={disabled} onClick={() => void addFiles()}>
            <Files {...SMALL} /> Choose files
          </button>
        )}
        {draft.length === 0 && hint && <span className="muted small">{hint}</span>}
      </div>
    </div>
  );
}

/** An object: its properties, each drawn as its own kind. */
function ObjectInput({ field, draft, onChange, disabled }: { field: SchemaField; draft: { [key: string]: Draft }; onChange: (d: Draft) => void; disabled?: boolean }) {
  return (
    <div className="mcp-object">
      {(field.fields ?? []).map((f) => (
        <div key={f.name} className="mcp-object-row">
          <span className="mcp-object-key mono" title={f.description ? `${f.type} — ${f.description}` : f.type}>
            {f.name}
            {f.required && <span className="mcp-req-mark">*</span>}
          </span>
          <div className="mcp-object-value">
            <DraftInput field={f} draft={draft[f.name] ?? ""} onChange={(d) => onChange({ ...draft, [f.name]: d })} disabled={disabled} hint={placeholder(f)} />
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * A `date` or `datetime` field's calendar: a button that opens a month to
 * pick a day from, with a time under it for a datetime. It is drawn here, not
 * by the webview, whose own picker opens and does not close. The text box
 * stays what is sent, so an offset can still be typed; a picked datetime is
 * this machine's wall clock, written in UTC. A click outside, Escape or a
 * scroll closes it.
 */
function DatePick({ time, disabled, value, onPick }: { time: boolean; disabled?: boolean; value: string; onPick: (text: string) => void }) {
  const [at, setAt] = useState<{ top: number; left: number } | null>(null);
  const button = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const label = time ? "Choose a date and time" : "Choose a date";
  const close = () => setAt(null);
  const toggle = () => {
    if (at) return close();
    const r = button.current?.getBoundingClientRect();
    if (!r) return;
    // Under the button, kept inside the window.
    const left = Math.max(8, Math.min(r.right - CALENDAR_WIDTH, window.innerWidth - CALENDAR_WIDTH - 8));
    const height = time ? 300 : 250;
    const top = r.bottom + height + 8 > window.innerHeight ? Math.max(8, r.top - height - 4) : r.bottom + 4;
    setAt({ top, left });
  };
  useEffect(() => {
    if (!at) return;
    const outside = (e: MouseEvent) => {
      const t = e.target as Node;
      if (!panel.current?.contains(t) && !button.current?.contains(t)) close();
    };
    const key = (e: KeyboardEvent) => e.key === "Escape" && close();
    const scrolled = (e: Event) => !panel.current?.contains(e.target as Node) && close();
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", key);
    window.addEventListener("resize", close);
    document.addEventListener("scroll", scrolled, true);
    return () => {
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", key);
      window.removeEventListener("resize", close);
      document.removeEventListener("scroll", scrolled, true);
    };
  }, [at]);
  return (
    <>
      <button ref={button} type="button" className="icon-btn mcp-path-pick" disabled={disabled} title={label} aria-label={label} aria-haspopup="dialog" aria-expanded={!!at} onClick={toggle}>
        <Calendar {...SMALL} />
      </button>
      {at && (
        <div ref={panel} className="mcp-calendar" role="dialog" aria-label={label} style={{ top: at.top, left: at.left, width: CALENDAR_WIDTH }}>
          <CalendarPanel
            time={time}
            value={value}
            onPick={(text) => {
              onPick(text);
              close();
            }}
          />
        </div>
      )}
    </>
  );
}

const CALENDAR_WIDTH = 224;

/** The open calendar: a month, its days, and for a datetime the time and what sets it. */
function CalendarPanel({ time, value, onPick }: { time: boolean; value: string; onPick: (text: string) => void }) {
  // What the field holds, as a wall clock; now when it holds nothing readable.
  const start = splitLocal(time ? toLocalInput(value) : isDate(value) ? value : "");
  const today = splitLocal(localNow()) as NonNullable<ReturnType<typeof splitLocal>>;
  const [month, setMonth] = useState({ year: (start ?? today).year, month: (start ?? today).month });
  const [day, setDay] = useState(start ? isoDay(start) : "");
  const [clock, setClock] = useState(start ? start.time : today.time);
  const move = (by: number) => setMonth((m) => shiftMonth(m.year, m.month, by));
  const set = (d: string, t: string) => onPick(time ? fromLocalInput(`${d}T${t}`) : d);
  return (
    <>
      <div className="mcp-calendar-head">
        <button type="button" className="icon-btn" aria-label="Previous month" onClick={() => move(-1)}>
          <ChevronLeft {...SMALL} />
        </button>
        <span>
          {MONTHS[month.month - 1]} {month.year}
        </span>
        <button type="button" className="icon-btn" aria-label="Next month" onClick={() => move(1)}>
          <ChevronRight {...SMALL} />
        </button>
      </div>
      <div className="mcp-calendar-grid">
        {WEEKDAYS.map((w, i) => (
          <span key={i} className="mcp-calendar-weekday muted">
            {w}
          </span>
        ))}
        {monthGrid(month.year, month.month).map((d) => {
          const iso = isoDay(d);
          const cls = `${d.inMonth ? "" : "out"} ${iso === day ? "on" : ""} ${iso === isoDay(today) ? "today" : ""}`;
          return (
            <button
              key={iso}
              type="button"
              className={cls}
              aria-label={iso}
              aria-pressed={iso === day}
              onClick={() => {
                if (!time) return set(iso, clock);
                setDay(iso);
                if (!d.inMonth) setMonth({ year: d.year, month: d.month });
              }}
            >
              {d.day}
            </button>
          );
        })}
      </div>
      <div className="mcp-calendar-foot">
        {time && <input className="mono" type="time" step={1} aria-label="Time" value={clock} onChange={(e) => setClock(e.target.value || "00:00:00")} />}
        <button type="button" className="link small" onClick={() => set(isoDay(today), today.time)}>
          {time ? "Now" : "Today"}
        </button>
        {time && (
          <button type="button" className="btn small primary" disabled={!day} onClick={() => set(day, clock)}>
            Set
          </button>
        )}
      </div>
    </>
  );
}

/**
 * A `path` field's picker. The system dialog chooses files or folders, never
 * both at once, so the field has one button for each.
 */
function PathPick({ directory, disabled, from, onPick }: { directory: boolean; disabled?: boolean; from: string; onPick: (path: string) => void }) {
  const root = useApp((s) => s.root);
  const label = directory ? "Choose a folder" : "Choose a file";
  const pick = async () => {
    const picked = await openDialog({ directory, multiple: false, title: label, defaultPath: from || root || undefined });
    if (typeof picked === "string") onPick(picked);
  };
  return (
    <button type="button" className="icon-btn mcp-path-pick" disabled={disabled} title={label} aria-label={label} onClick={() => void pick()}>
      {directory ? <Folder {...SMALL} /> : <File {...SMALL} />}
    </button>
  );
}
