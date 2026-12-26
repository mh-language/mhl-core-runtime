// The composer's agent chip and the panel it opens, one row per question:
// which coding CLI writes the code (only the installed ones), with which
// model (the CLI's own list, searchable, or an id typed by hand), how much
// effort (a scale, for a CLI that takes one) and how much of the account's
// quota is used.
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { Check, ChevronDown, CircleAlert, Info, Search, Zap } from "lucide-react";
import { api } from "../lib/api";
import { ICON } from "../lib/icons";
import { AGENTS, agentChoices, agentLabel, effortApplies, effortFor, EFFORT_LABEL, EFFORT_LEVELS, type AgentId, type CliModel } from "./agents";
import { limitsView, type AgentLimits } from "./limits";
import { loadInstalled, loadModels, setAgent, setEffort, setModel, useChat } from "./store";

/** Devin lists well over a thousand variants: the list draws this many, the search finds the rest. */
const MAX_SHOWN = 150;
const DEFAULT = "__default__";
const CUSTOM = "__custom__";

const capital = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s);
const normalize = (s: string) =>
  s
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase();

function InfoTip({ text }: { text: string }) {
  return (
    <button type="button" className="cap-tip" aria-label={text} data-tip={text}>
      <Info {...ICON} size={12} />
    </button>
  );
}

interface Option {
  value: string;
  label: string;
  title: string;
  group: string;
}

/** A select that can be searched; it opens upward, the panel sits low in the window. */
function ModelCombo({ id, options, value, disabled, onChoose }: { id: string; options: Option[]; value: string; disabled: boolean; onChoose: (value: string) => void }) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [at, setAt] = useState(-1);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const special = (o: Option) => o.value.startsWith("__");

  const terms = useMemo(() => normalize(query).split(/\s+/).filter(Boolean), [query]);
  // Every term must match label, id or family, in any order; the escape hatches always stay.
  const matching = useMemo(
    () => options.filter((o) => special(o) || terms.every((t) => normalize(`${o.label} ${o.value} ${o.group}`).includes(t))),
    [options, terms],
  );
  const visible = matching.slice(0, MAX_SHOWN);
  const count = matching.filter((o) => !special(o)).length;
  const total = options.filter((o) => !special(o)).length;
  const current = options.find((o) => o.value === value);

  useEffect(() => {
    if (!open) return;
    const outside = (e: MouseEvent) => !root.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", outside, true);
    return () => document.removeEventListener("mousedown", outside, true);
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const first = visible.findIndex((o) => !special(o));
    setAt(terms.length ? first : visible.findIndex((o) => o.value === value));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, query, options]);
  useEffect(() => {
    list.current?.querySelector(".combo-option.highlighted")?.scrollIntoView({ block: "nearest" });
  }, [at, open]);
  useEffect(() => {
    if (disabled) setOpen(false);
  }, [disabled]);

  const show = () => {
    if (disabled) return;
    setQuery("");
    setOpen(true);
  };
  const choose = (i: number) => {
    const option = visible[i];
    if (!option) return;
    setOpen(false);
    trigger.current?.focus();
    onChoose(option.value);
  };
  const key = (e: ReactKeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setAt(Math.min(visible.length - 1, at + 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setAt(Math.max(0, at - 1));
    } else if (e.key === "Enter") {
      e.preventDefault();
      choose(at);
    } else if (e.key === "Escape") {
      // Only the list closes: the panel stays.
      e.preventDefault();
      e.stopPropagation();
      e.nativeEvent.stopImmediatePropagation();
      setOpen(false);
      trigger.current?.focus();
    }
  };

  let group = "";
  return (
    <div className={`combo ${open ? "open" : ""}`} ref={root}>
      <button
        type="button"
        id={id}
        ref={trigger}
        className="combo-trigger"
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={disabled}
        title={current?.title || current?.label}
        onClick={() => (open ? setOpen(false) : show())}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            show();
          }
        }}
      >
        <span className="combo-value">{current?.label ?? ""}</span>
        <ChevronDown {...ICON} size={13} className="combo-caret" />
      </button>
      {open && (
        <div className="combo-popover">
          <div className="combo-search">
            <Search {...ICON} size={13} />
            <input autoFocus type="text" autoComplete="off" spellCheck={false} placeholder="Search models…" aria-label="Search models" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={key} />
          </div>
          <div className="combo-list" role="listbox" aria-label="Model" ref={list} onMouseDown={(e) => e.preventDefault()}>
            {count === 0 && <div className="combo-empty">No model found</div>}
            {visible.map((o, i) => {
              const head = o.group && o.group !== group ? o.group : "";
              group = o.group || group;
              const selected = o.value === value;
              return (
                <div key={o.value}>
                  {head && <div className="combo-group">{head}</div>}
                  <div
                    role="option"
                    aria-selected={selected}
                    className={`combo-option ${selected ? "selected" : ""} ${i === at ? "highlighted" : ""}`}
                    title={o.title}
                    onMouseMove={() => i !== at && setAt(i)}
                    onClick={() => choose(i)}
                  >
                    <span className="combo-option-label">{o.label}</span>
                    {selected && <Check {...ICON} size={13} />}
                  </div>
                </div>
              );
            })}
          </div>
          <div className="combo-footer">
            {terms.length || matching.length > visible.length ? `${Math.min(count, MAX_SHOWN)} of ${terms.length ? count : total}${matching.length > visible.length ? " shown: search to narrow" : ""}` : `${total} ${total === 1 ? "model" : "models"}`}
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * Bars of growing height, one per level. "Default" is a choice of its own:
 * with it the bars outline the level the model then runs at, when its CLI
 * says which.
 */
function EffortScale({ agent, value, fallback }: { agent: AgentId; value: string; fallback: string }) {
  const levels = EFFORT_LEVELS[agent] ?? [];
  const known = levels.includes(fallback) ? fallback : "";
  const filled = levels.indexOf(value || known);
  const caption = value ? EFFORT_LABEL[value] : known ? `default · ${EFFORT_LABEL[known]}` : "the CLI's default";
  const root = useRef<HTMLDivElement>(null);
  const choose = (next: string) => {
    setEffort(next);
    requestAnimationFrame(() => root.current?.querySelector<HTMLElement>(`[data-effort="${next}"]`)?.focus());
  };
  // Arrows walk Default → low → … → the highest, as in a radio group.
  const key = (e: ReactKeyboardEvent) => {
    if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(e.key)) return;
    const options = ["", ...levels];
    const step = e.key === "ArrowRight" || e.key === "ArrowUp" ? 1 : -1;
    e.preventDefault();
    choose(options[(options.indexOf(value) + step + options.length) % options.length]);
  };
  return (
    <div className={`effort-scale ${value ? "" : "is-default"}`} role="radiogroup" aria-label="Effort" ref={root} onKeyDown={key}>
      <button type="button" role="radio" data-effort="" aria-checked={!value} tabIndex={value ? -1 : 0} className="effort-default" onClick={() => choose("")} title={known ? `Use the default (${EFFORT_LABEL[known]})` : "Use the CLI's default"}>
        Default
      </button>
      <span className="effort-bars">
        {levels.map((level, i) => (
          <button
            key={level}
            type="button"
            role="radio"
            data-effort={level}
            aria-checked={value === level}
            tabIndex={value === level ? 0 : -1}
            aria-label={EFFORT_LABEL[level]}
            title={capital(EFFORT_LABEL[level])}
            className={`effort-bar ${i <= filled ? "on" : ""}`}
            onClick={() => choose(level)}
          >
            <span style={{ height: `${6 + ((i + 1) / levels.length) * 16}px` }} />
          </button>
        ))}
      </span>
      <span className="effort-caption" aria-live="polite">
        {caption}
      </span>
    </div>
  );
}

function Limits({ agent }: { agent: AgentId }) {
  const [limits, setLimits] = useState<AgentLimits | null>(null);
  useEffect(() => {
    let live = true;
    setLimits(null);
    api
      .agentLimits(agent)
      .catch((e): AgentLimits => ({ agent, source: "query", seen_ms: 0, windows: [], plan: "", blocked: "", error: String(e) }))
      .then((l) => live && setLimits(l));
    return () => {
      live = false;
    };
  }, [agent]);
  const view = limitsView(limits, agentLabel(agent));
  return (
    <div className="al-list" aria-live="polite">
      {view.rows.map((r) => (
        <div key={r.name} className={`al-row ${r.level}`} title={`${r.name}: ${r.value}${r.reset ? ` · ${r.reset}` : ""}`}>
          <span className="al-name">{r.name}</span>
          <span className="al-bar" aria-hidden>
            <span style={{ width: `${r.width}%` }} />
          </span>
          <span className="al-value">{r.value}</span>
          <span className="al-reset">{r.reset}</span>
        </div>
      ))}
      <p className={`al-note ${view.error ? "al-error" : ""}`}>{view.note}</p>
    </div>
  );
}

function ModelRow({ agent, value }: { agent: AgentId; value: string }) {
  const state = useChat((s) => s.models[agent]);
  const id = useId();
  const [custom, setCustom] = useState<string | null>(null);
  useEffect(() => setCustom(null), [agent]);

  const loading = state === undefined || state === "loading";
  const list: CliModel[] = Array.isArray(state) ? state : [];
  const item = list.find((m) => m.id === value);
  const failed = state && !Array.isArray(state) && state !== "loading" ? state.error : "";
  const options = useMemo<Option[]>(() => {
    if (loading) return [{ value: DEFAULT, label: "Loading…", title: "", group: "" }];
    return [
      { value: DEFAULT, label: "Use the agent's default", title: "The model the CLI picks on its own", group: "" },
      ...list.map((m) => ({ value: m.id, label: m.label, title: m.description || m.id, group: m.group ?? "" })),
      ...(value && !list.some((m) => m.id === value) ? [{ value, label: value, title: "Typed by hand", group: "" }] : []),
      { value: CUSTOM, label: "Custom…", title: "Type a model id", group: "" },
    ];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state, value]);

  const apply = () => {
    const typed = (custom ?? "").trim();
    if (!typed) return;
    setModel(typed);
    setCustom(null);
  };
  return (
    <div className="cap-block">
      <div className="cap-row">
        <label htmlFor={id}>Model</label>
        <ModelCombo
          id={id}
          options={options}
          value={value || DEFAULT}
          disabled={loading}
          onChoose={(v) => {
            if (v === CUSTOM) return setCustom(value);
            setCustom(null);
            setModel(v === DEFAULT ? "" : v);
          }}
        />
      </div>
      {custom !== null && (
        <div className="cap-custom">
          <input
            autoFocus
            type="text"
            aria-label="Model id"
            placeholder="model id"
            spellCheck={false}
            value={custom}
            onChange={(e) => setCustom(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                apply();
              }
            }}
          />
          <button type="button" className="cap-apply" onClick={apply}>
            Apply
          </button>
        </div>
      )}
      {(item?.description || failed) && (
        <small className={`cap-hint ${failed ? "warn" : ""}`}>
          {failed ? (
            <>
              {failed}. Use Custom to type a model, or{" "}
              <button type="button" className="cap-link" onClick={() => void loadModels(agent, true)}>
                ask again
              </button>
              .
            </>
          ) : (
            item?.description
          )}
        </small>
      )}
    </div>
  );
}

export function AgentPicker() {
  const agent = useChat((s) => s.agent);
  const model = useChat((s) => s.model[s.agent]);
  const effort = useChat((s) => s.effort[s.agent]);
  const installed = useChat((s) => s.installed);
  const models = useChat((s) => s.models[s.agent]);
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLSpanElement>(null);
  const selectId = useId();
  useEffect(() => void loadInstalled(), []);

  const choices = agentChoices(AGENTS, installed, agent);
  // Asked up front, not on opening: the chip shows the model by its name.
  useEffect(() => {
    if (installed?.includes(agent)) void loadModels(agent);
  }, [agent, installed]);
  useEffect(() => {
    if (!open) return;
    const key = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    const click = (e: MouseEvent) => !wrap.current?.contains(e.target as Node) && setOpen(false);
    window.addEventListener("keydown", key);
    window.addEventListener("mousedown", click);
    return () => {
      window.removeEventListener("keydown", key);
      window.removeEventListener("mousedown", click);
    };
  }, [open]);

  const item = Array.isArray(models) ? models.find((m) => m.id === model) : undefined;
  const sent = effortFor(agent, model, effort);
  const applies = effortApplies(agent, model);
  // What an unset effort means: the model's own default, where its CLI tells it.
  const fallback = item?.default_effort ?? "";
  const level = applies ? sent || fallback : "";
  const name = choices.missing ? choices.placeholder : [agentLabel(agent), item?.label ?? model].filter(Boolean).join(" · ");
  return (
    <span className="chat-agent-picker" ref={wrap}>
      <button
        className={`chip ${choices.missing ? "warn" : ""}`}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        title={choices.hint || `Choose the agent and its model (${name}${level ? `, ${EFFORT_LABEL[level]} effort` : ""})`}
      >
        {choices.missing ? <CircleAlert {...ICON} size={13} /> : <Zap {...ICON} size={13} />}
        <span className="chip-text">{name}</span>
        {level && EFFORT_LABEL[level] && <span className="chip-effort">{capital(EFFORT_LABEL[level])}</span>}
      </button>
      {open && (
        <div className="chat-agent-panel" role="dialog" aria-label="Agent and model">
          <div className="cap-title">Agent and model</div>
          <div className="cap-row">
            <label htmlFor={selectId}>Agent</label>
            <select id={selectId} value={choices.missing ? "" : agent} disabled={!choices.options.length} onChange={(e) => e.target.value && setAgent(e.target.value as AgentId)}>
              {choices.missing && (
                <option value="" disabled>
                  {choices.placeholder}
                </option>
              )}
              {choices.options.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </div>
          {choices.hint && (
            <small className="cap-hint warn" role="status">
              {choices.hint}
            </small>
          )}
          {!choices.missing && (
            <>
              <ModelRow agent={agent} value={model} />
              {applies && (
                <div className="cap-row">
                  <span className="cap-label">
                    <span>Effort</span>
                    <InfoTip text="How much the model reasons before it acts. Less effort answers sooner and costs less; more makes fewer mistakes on hard tasks." />
                  </span>
                  <EffortScale agent={agent} value={sent} fallback={fallback} />
                </div>
              )}
              <div className="cap-row cap-limits">
                <span className="cap-label">
                  <span>Limits</span>
                  <InfoTip text="How much of your account's quota with this agent is used in each window, and when it resets. It counts all use of the account, not only mhl studio's." />
                </span>
                <Limits agent={agent} />
              </div>
            </>
          )}
        </div>
      )}
    </span>
  );
}
