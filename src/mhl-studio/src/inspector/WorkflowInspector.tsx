// The inspector with no step selected: the workflow's identity, then what it
// takes (inputs), returns (output), how it runs (loop) and its steps.
import { useState } from "react";
import { ChevronRight, Code, Plus, Repeat, Workflow as WorkflowIcon } from "lucide-react";
import { closeStage, edit, openFile, openStage, revealSpan } from "../app/controller";
import { set, useStore } from "../app/store";
import { inputJourney, needsValue, type InputGroup } from "../lib/inputs";
import type { Workflow } from "../lib/types";
import { addInput, removeInput, renameWorkflow, setDescription, updateInput, type Doc } from "../sync/edits";
import { setLoop, setMax } from "../sync/header";
import { Inline, InputForm, propValue, Requirement, Section, StepGlyph } from "./parts";

/**
 * A staged workflow's inputs step by step — Start, then each stage in run
 * order — with the step the inspector shows marked; a click goes to a step
 * (a stage opens on its own diagram and fragment).
 */
function InputJourney({ journey, current }: { journey: InputGroup[]; current?: string }) {
  const go = (g: InputGroup) => {
    if (g.stage) return void openStage(g.stage);
    // Start: the workflow's own inputs, in the fragment that declares them.
    const file = g.inputs.find((i) => i.file)?.file;
    if (file) void openFile(file);
    else closeStage();
  };
  return (
    <ol className="io-journey" aria-label="Inputs, step by step">
      {journey.map((g, n) => {
        const here = g.stage === current;
        const waits = g.inputs.filter(needsValue).map((i) => i.name);
        const note = !g.inputs.length
          ? "no inputs"
          : g.stage
            ? waits.length
              ? `asks for ${waits.join(", ")}`
              : `${g.inputs.map((i) => i.name).join(", ")} · defaults`
            : g.inputs.map((i) => i.name).join(", ");
        return (
          <li key={g.stage ?? "$start"} className={here ? "here" : ""}>
            <button className="io-journey-step" disabled={here} onClick={() => go(g)} title={here ? "Shown above" : `Show ${g.stage ? `stage ${g.stage}` : "the start"}`}>
              <span className="io-journey-n">{n + 1}</span>
              <span className={g.stage ? "mono" : ""}>{g.stage ?? "Start"}</span>
              <span className="io-journey-note">{note}</span>
            </button>
          </li>
        );
      })}
    </ol>
  );
}

/**
 * `loop workflow X max N`: whether the steps run again after the last one,
 * and the iteration ceiling (sync/header.ts). A loop with no max ends only
 * through `repeat { stop_when }`, a `break` or `complete()`.
 */
function RunBehaviour({ wf }: { wf: Workflow }) {
  const [max, setMaxText] = useState(wf.max ?? "");
  const [seen, setSeen] = useState(wf.max);
  if (seen !== wf.max) {
    setSeen(wf.max);
    setMaxText(wf.max ?? "");
  }
  const hasRepeat = wf.props.some((p) => p.name === "repeat");
  const commit = () => max !== (wf.max ?? "") && void edit((d) => setMax(d, wf.name, max));
  const loop = (on: boolean) => on !== !!wf.loop && void edit((d) => setLoop(d, wf.name, on));
  return (
    <>
      <div className="insp-seg" role="radiogroup" aria-label="Run behaviour">
        <button role="radio" aria-checked={!wf.loop} className={!wf.loop ? "on" : ""} title="The steps run once" onClick={() => loop(false)}>
          Run once
        </button>
        <button role="radio" aria-checked={!!wf.loop} className={wf.loop ? "on" : ""} title="After the last step, the steps run again" onClick={() => loop(true)}>
          <Repeat size={13} /> Loop
        </button>
      </div>
      {wf.loop && (
        <>
          <label className="insp-max">
            Stop after
            <input
              className="mono"
              inputMode="numeric"
              aria-label="Max iterations"
              placeholder="∞"
              value={max}
              onChange={(e) => setMaxText(e.target.value.replace(/\D/g, "").replace(/^0+/, ""))}
              onBlur={commit}
              onKeyDown={(e) => e.key === "Enter" && commit()}
            />
            iterations
          </label>
          {!wf.max && !hasRepeat && <p className="choice-warn small">No max and no repeat {"{ stop_when }"}: the loop only ends at a break or complete().</p>}
          {hasRepeat && <p className="muted small">This {wf.kind} also has a repeat {"{ … }"} block; set max here or its max_iterations, not both.</p>}
        </>
      )}
      {wf.limits && (
        <p className="muted small">
          Limits come from <span className="mono">{wf.limits}</span>.
        </p>
      )}
    </>
  );
}

export function WorkflowInspector({ wf, doc }: { wf: Workflow; doc: Doc }) {
  // The input whose form is open: its name, or "+" for a new one.
  const [editing, setEditing] = useState<string | null>(null);
  const stageFocus = useStore((s) => s.stageFocus);
  // The stage this file's fragment declares (a merged graph's other stages carry `file`).
  const ownStage = wf.stages?.find((st) => !st.file)?.name;
  // A staged workflow's inputs are shown one step at a time: the stage this
  // view is (the open fragment's, or the focused one), else what the run
  // needs to start — the other steps listed below as a journey to go to.
  const staged = !!wf.stages?.length;
  const viewStage = ownStage ?? (stageFocus && wf.stages?.some((st) => st.name === stageFocus) ? stageFocus : undefined);
  const journey = inputJourney(wf.inputs, wf.stages ?? []);
  const shown = staged ? (journey.find((g) => g.stage === viewStage)?.inputs ?? []) : wf.inputs;

  const steps = wf.nodes.filter((n) => !n.parent);
  const output = wf.props.find((p) => p.name === "output");
  const others = wf.props.filter((p) => p.name !== "description" && p.name !== "output");
  // A property another fragment declares is not in this file's text.
  const valueOf = (p: { name: string; span: [number, number]; file?: string }) => (p.file ? null : propValue(doc.text(p.span), p.name));
  const outputText = output && valueOf(output);

  return (
    <div className="insp">
      <header className="insp-head">
        <div className="insp-icon">
          <WorkflowIcon size={18} />
        </div>
        <div className="insp-id">
          <Inline
            label="Name"
            className="insp-name mono"
            value={wf.name}
            onCommit={(v) => void edit((d) => renameWorkflow(d, wf.name, v)).then((ok) => ok && set({ workflow: v }))}
          />
          <div className="insp-meta">
            {wf.partial ? "partial " : ""}
            {wf.kind} · {steps.length} {steps.length === 1 ? "step" : "steps"} · {wf.loop ? `loops${wf.max ? ` ×${wf.max}` : ""}` : "runs once"}
          </div>
        </div>
      </header>
      <Inline
        label="Description"
        multiline
        className="insp-desc"
        value={wf.description ?? ""}
        placeholder="Add a description — what is this workflow for?"
        onCommit={(v) => void edit((d) => setDescription(d, wf.name, v))}
      />

      <Section
        id="wf.inputs"
        title={viewStage ? `Inputs · ${viewStage}` : "Inputs"}
        count={shown.length}
        action={
          !wf.param && (
            <button className="insp-btn ghost" onClick={() => setEditing("+")}>
              <Plus size={13} /> Add
            </button>
          )
        }
      >
        {staged && (
          <p className="muted small">
            {viewStage
              ? shown.some(needsValue)
                ? `The run stops on entering ${viewStage} until these are given.`
                : `Asked on entering ${viewStage}; all have defaults, so the run never stops for them.`
              : "Needed when the run starts. Each stage asks for its own on entering it — see the journey below."}
          </p>
        )}
        {wf.param ? (
          <div className="insp-code mono" title="A typed signature: add a field to that type to add an input">
            ({wf.param.name}: {wf.param.type}){wf.returns ? `: ${wf.returns}` : ""}
          </div>
        ) : (
          <>
            {shown.length === 0 && editing !== "+" && (
              <p className="muted small">{viewStage ? "This stage asks for no inputs." : "No inputs yet. An input is a value the caller gives when the run starts."}</p>
            )}
            {shown.map((i) =>
              editing === i.name ? (
                <div key={i.name} className="insp-card open">
                  <InputForm
                    input={i}
                    onSave={(n, t, def) => edit((d) => updateInput(d, wf.name, i.name, n, t, def))}
                    onRemove={() => void edit((d) => removeInput(d, wf.name, i.name)).then((ok) => ok && setEditing(null))}
                    onDone={() => setEditing(null)}
                  />
                </div>
              ) : (
                <button
                  key={i.name}
                  className="insp-card"
                  title={i.file ? `Declared in ${i.file} — show it` : `Edit input ${i.name}`}
                  onClick={() => (i.file ? void revealSpan(i.span, i.file) : setEditing(i.name))}
                >
                  <span className="insp-card-top">
                    <b className="mono">{i.name}</b>
                    <span className="insp-type mono">{i.type}</span>
                    <span className="spacer" />
                    <Requirement input={i} />
                  </span>
                  {i.doc && <span className="insp-card-doc">{i.doc}</span>}
                </button>
              ),
            )}
            {editing === "+" && (
              <div className="insp-card open">
                <InputForm onSave={(n, t, def) => edit((d) => addInput(d, wf.name, n, t, def))} onDone={() => setEditing(null)} />
              </div>
            )}
            {ownStage && (
              <p className="muted small">
                This fragment is stage <span className="mono">{ownStage}</span>: an input added here is asked for when the run enters it, not at the start.
              </p>
            )}
            {staged && <InputJourney journey={journey} current={viewStage} />}
          </>
        )}
      </Section>

      {wf.routes.length > 0 && (
        <Section id="wf.routes" title="Routes" count={wf.routes.length}>
          {wf.routes.map((r) => (
            <button key={r.name} className="insp-prop" onClick={() => void revealSpan(r.span, r.file)} title="Show in code">
              <span className="mono">
                {r.entry ? "entry " : ""}
                {r.name}({r.params.join(", ")})
              </span>
              <span>
                {r.arms.length} {r.arms.length === 1 ? "arm" : "arms"}
              </span>
            </button>
          ))}
        </Section>
      )}

      <Section
        id="wf.output"
        title="Output"
        action={
          output && (
            <button className="insp-btn ghost" onClick={() => void revealSpan(output.span, output.file)}>
              <Code size={13} /> Code
            </button>
          )
        }
      >
        {!output ? (
          <p className="muted small">Not declared: the run returns every variable.</p>
        ) : outputText ? (
          <pre className="insp-code mono">{outputText}</pre>
        ) : (
          <p className="muted small">Declared in another fragment.</p>
        )}
      </Section>

      <Section id="wf.run" title="Run behaviour">
        <RunBehaviour wf={wf} />
        {others.map((p) => (
          <button key={p.name} className="insp-prop" onClick={() => void revealSpan(p.span, p.file)} title="Show in code">
            <span className="mono">{p.name}</span>
            <span className="mono">{valueOf(p)?.replace(/\s+/g, " ") ?? "…"}</span>
          </button>
        ))}
      </Section>

      <Section id="wf.steps" title="Steps" count={steps.length}>
        {steps.length === 0 ? (
          <p className="muted small">None yet. Drag a state from the bar above the diagram onto it.</p>
        ) : (
          <ol className="insp-list">
            {steps.map((n) => (
              <li key={n.id}>
                <button onClick={() => set({ selection: n.id })} title={`Edit ${n.name}`}>
                  <StepGlyph node={n} />
                  <span className="mono">{n.name}</span>
                  {n.calls.length > 0 && <span className="insp-list-note mono">{n.calls.join(", ")}</span>}
                  <ChevronRight size={13} />
                </button>
              </li>
            ))}
          </ol>
        )}
      </Section>
    </div>
  );
}
