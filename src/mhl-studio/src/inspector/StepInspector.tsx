// The inspector of a selected step, choice, parallel group or branch: where it
// sits (a way back to the workflow), its name, then what it calls, how long it
// may take and where the run goes after it.
import { useMemo, useState } from "react";
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, Code, GitBranch, Plus, Split, Square, Trash2, X } from "lucide-react";
import { edit, revealSpan } from "../app/controller";
import { set } from "../app/store";
import { END, FAIL, type GraphEdge, type GraphNode, type Workflow } from "../lib/types";
import { connect, deleteNode, insertState, moveNode, removeEdge, renameNode, setTimeoutClause, type Doc } from "../sync/edits";
import { addGroupVar, addMerge, removeGroupVar, removeMerge, sharedWrites } from "../sync/merge";
import { ChoiceEditor } from "./ChoiceEditor";
import { Inline, Section, StepGlyph } from "./parts";
import { TimeoutField } from "./TimeoutField";

function targetLabel(id: string) {
  return id === END ? "End" : id === FAIL ? "Fail" : id;
}

function kindOf(node: GraphNode) {
  if (node.kind === "parallel") return "parallel group";
  if (node.parent) return "branch";
  return node.choice ? "choice" : "step";
}

/** Where the run goes after the step: each transition, and a way to add one. */
function Transitions({ wf, node, out }: { wf: Workflow; node: GraphNode; out: GraphEdge[] }) {
  const [target, setTarget] = useState("");
  const tops = wf.nodes.filter((n) => !n.parent && n.id !== node.id);
  const isPipeline = wf.kind !== "workflow";
  return (
    <>
      {out.length === 0 && <p className="muted small">None — this step ends the run.</p>}
      {out.map((e, i) => {
        const terminal = e.to === END || e.to === FAIL;
        return (
          <div key={i} className="insp-edge">
            <span className={`pill kind-${e.kind}`}>{e.kind}</span>
            {e.label && <span className="mono insp-edge-label">{e.label}</span>}
            <span className="insp-edge-arrow">→</span>
            {terminal ? (
              <span className={`insp-edge-to ${e.to === FAIL ? "fail" : "end"}`}>{targetLabel(e.to)}</span>
            ) : (
              <button className="insp-edge-to mono" title={`Select ${e.to}`} onClick={() => set({ selection: e.to })}>
                {e.to}
              </button>
            )}
            <button className="insp-icon-btn" title="Remove this transition" aria-label="Remove this transition" onClick={() => void edit((d) => removeEdge(d, wf.name, e))}>
              <X size={13} />
            </button>
          </div>
        );
      })}
      <div className="insp-add">
        <select value={target} aria-label="New transition" onChange={(e) => setTarget(e.target.value)}>
          <option value="">Add a transition to…</option>
          {!isPipeline &&
            tops.map((n) => (
              <option key={n.id} value={n.id}>
                goto {n.id}
              </option>
            ))}
          <option value={END}>End — complete()</option>
          <option value={FAIL}>Fail — fail(…)</option>
        </select>
        <button
          className="insp-btn"
          disabled={!target}
          onClick={() => {
            void edit((d) => connect(d, wf.name, node.id, target));
            setTarget("");
          }}
        >
          Add
        </button>
      </div>
    </>
  );
}

/**
 * A parallel group's own vars: fresh each time the group starts, visible to
 * its branches and merge, gone after it — the place for what one branch
 * hands the merge (sync/merge.ts addGroupVar).
 */
function GroupVars({ wf, node, doc }: { wf: Workflow; node: GraphNode; doc: Doc }) {
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const add = () => {
    if (!name.trim()) return;
    void edit((d) => addGroupVar(d, wf.name, node.id, name, value)).then((ok) => ok && (setName(""), setValue("")));
  };
  const vars = node.vars ?? [];
  // The initial value is the declaration's own text after `=`.
  const initial = (span: [number, number]) => doc.text(span).replace(/^var\s+\w+\s*=\s*/, "").trim();
  return (
    <Section id="step.vars" title="Group vars" count={vars.length}>
      {vars.length === 0 && <p className="muted small">None. A group var lives only while the group runs: give each branch one to write, and read them in the merge.</p>}
      {vars.map((v) => (
        <div key={v.name} className="insp-edge">
          <b className="mono">{v.name}</b>
          <span className="insp-edge-arrow">=</span>
          <span className="mono insp-edge-label" title={initial(v.span)}>
            {initial(v.span)}
          </span>
          <button className="insp-icon-btn" title={`Remove var ${v.name}`} aria-label={`Remove var ${v.name}`} onClick={() => void edit((d) => removeGroupVar(d, wf.name, node.id, v.name))}>
            <X size={13} />
          </button>
        </div>
      ))}
      <div className="insp-add">
        <input className="mono" placeholder="name" aria-label="New group var name" value={name} spellCheck={false} onChange={(e) => setName(e.target.value)} onKeyDown={(e) => e.key === "Enter" && add()} />
        <input className="mono" placeholder='value, e.g. ""' aria-label="New group var initial value" value={value} spellCheck={false} onChange={(e) => setValue(e.target.value)} onKeyDown={(e) => e.key === "Enter" && add()} />
        <button className="insp-btn" disabled={!name.trim()} onClick={add}>
          Add
        </button>
      </div>
    </Section>
  );
}

/**
 * A parallel group's merge: what happens to the branches' writes at the
 * barrier. Without one, branches must write different vars; with one, it
 * combines a var several branches wrote (sync/merge.ts).
 */
function Merge({ wf, node, doc }: { wf: Workflow; node: GraphNode; doc: Doc }) {
  const shared = useMemo(() => sharedWrites(doc, wf, node), [doc, wf, node]);
  const m = node.merge;
  return (
    <Section
      id="step.merge"
      title="Merge"
      action={
        m ? (
          <button className="insp-btn ghost" onClick={() => void revealSpan(m.span)}>
            <Code size={13} /> Code
          </button>
        ) : (
          <button className="insp-btn ghost" onClick={() => void edit((d) => addMerge(d, wf.name, node.id))}>
            <Plus size={13} /> Add
          </button>
        )
      }
    >
      {m ? (
        <>
          {m.param ? (
            <p className="muted small">
              Runs once after every branch, in the workflow's scope. Each branch's vars are{" "}
              <span className="mono">
                {m.param}.&lt;Step&gt;.&lt;var&gt;
              </span>
              ; a var several branches wrote must be assigned here.
            </p>
          ) : (
            <p className="muted small">
              Runs once after every branch, in the workflow's scope: it reads the group's vars as <span className="mono">self.&lt;var&gt;</span>.
            </p>
          )}
          {m.calls.length > 0 && (
            <p className="small">
              <span className="muted">Calls </span>
              <span className="mono">{m.calls.join(", ")}</span>
            </p>
          )}
          <button className="insp-btn danger insp-start" onClick={() => void edit((d) => removeMerge(d, wf.name, node.id))}>
            <Trash2 size={13} /> Remove merge
          </button>
        </>
      ) : shared.length > 0 ? (
        <p className="choice-warn small">
          {shared.map((s) => `${s.name} (${s.by.join(", ")})`).join("; ")}: more than one branch assigns it, which fails the run at the barrier. Add a merge to combine them.
        </p>
      ) : (
        <p className="muted small">None: each var a branch writes lands as-is; two branches writing one var is an error.</p>
      )}
    </Section>
  );
}

export function StepInspector({ wf, node, doc }: { wf: Workflow; node: GraphNode; doc: Doc }) {
  const out = wf.edges.filter((e) => e.from === node.id);
  const branches = wf.nodes.filter((n) => n.parent === node.id);
  const group = node.kind === "parallel";
  const gates = node.decisions ?? [];
  // A branch goes back to its group, anything else to the workflow.
  const back = node.parent ?? null;
  return (
    <div className="insp">
      <button className="insp-back" onClick={() => set({ selection: back })} title={back ? `Back to the group ${back}` : "Back to the workflow"}>
        <ChevronLeft size={14} />
        <span className="mono">{back ?? wf.name}</span>
      </button>

      <header className="insp-head">
        <div className={`insp-icon ${group ? "group" : node.choice ? "choice" : ""}`}>{group ? <Split size={18} /> : node.choice ? <GitBranch size={18} /> : <Square size={16} />}</div>
        <div className="insp-id">
          <Inline label="Name" className="insp-name mono" value={node.name} onCommit={(v) => void edit((d) => renameNode(d, wf.name, node.id, v))} />
          <div className="insp-meta">
            {kindOf(node)}
            {node.parent ? ` of ${node.parent}` : ""}
            {node.stage ? ` · stage ${node.stage}` : ""}
            {node.entry ? " · first to run" : ""}
          </div>
        </div>
      </header>

      <div className="insp-tools" role="toolbar" aria-label="Step actions">
        <button title="Move earlier" onClick={() => void edit((d) => moveNode(d, wf.name, node.id, -1))}>
          <ArrowUp size={14} /> Earlier
        </button>
        <button title="Move later" onClick={() => void edit((d) => moveNode(d, wf.name, node.id, 1))}>
          <ArrowDown size={14} /> Later
        </button>
        <button title="Show this step in the code" onClick={() => void revealSpan(node.span)}>
          <Code size={14} /> Code
        </button>
        <button className="danger" title="Delete this step" onClick={() => void edit((d) => deleteNode(d, wf.name, node.id)).then((ok) => ok && set({ selection: back }))}>
          <Trash2 size={14} /> Delete
        </button>
      </div>

      {gates.length > 0 && (
        <p className="insp-note">
          The run pauses here for a decision: <span className="mono">{gates.join(", ")}</span>.
        </p>
      )}

      {group && (
        <Section
          id="step.branches"
          title="Branches"
          count={branches.length}
          action={
            <button className="insp-btn ghost" onClick={() => void edit((d) => insertState(d, wf.name, "pass", { into: node.id }))}>
              <Plus size={13} /> Add
            </button>
          }
        >
          <p className="muted small">They run at the same time; the run goes on when all have finished.</p>
          <ol className="insp-list">
            {branches.map((b) => (
              <li key={b.id}>
                <button onClick={() => set({ selection: b.id })} title={`Edit ${b.name}`}>
                  <StepGlyph node={b} />
                  <span className="mono">{b.name}</span>
                  {b.calls.length > 0 && <span className="insp-list-note mono">{b.calls.join(", ")}</span>}
                  <ChevronRight size={13} />
                </button>
              </li>
            ))}
          </ol>
        </Section>
      )}
      {group && <GroupVars wf={wf} node={node} doc={doc} />}
      {group && <Merge wf={wf} node={node} doc={doc} />}

      {!group && !(node.choice && node.callSites.length === 0) && (
        <Section id="step.calls" title="Calls" count={node.callSites.length}>
          {node.callSites.length === 0 ? (
            <p className="muted small">This step calls no agent, tool or extension.</p>
          ) : (
            <ol className="insp-list">
              {node.callSites.map((c, i) => (
                <li key={i}>
                  <button onClick={() => void revealSpan(c.span)} title={c.text}>
                    <span className="mono">
                      <b>{c.receiver}</b>.{c.method}
                    </span>
                    {c.args && c.args.length > 0 && <span className="insp-list-note mono">{c.args.map((a) => a.name).join(", ")}</span>}
                    <Code size={13} />
                  </button>
                </li>
              ))}
            </ol>
          )}
        </Section>
      )}

      {node.choice && !node.parent && <ChoiceEditor wf={wf} node={node} choice={node.choice} />}

      {!node.parent && !node.choice && (
        <Section id="step.next" title={group ? "After the group" : "Then"} count={out.length}>
          <Transitions wf={wf} node={node} out={out} />
        </Section>
      )}

      <Section id="step.timeout" title="Timeout">
        <TimeoutField bare value={node.timeout} onCommit={(v) => void edit((d) => setTimeoutClause(d, wf.name, node.id, v))} />
        <p className="muted small">{node.timeout ? "Past it, the step fails like fail()." : "None: the step may take as long as it needs."}</p>
      </Section>
    </div>
  );
}
