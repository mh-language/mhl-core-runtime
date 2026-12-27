import { useEffect, useMemo, useState } from "react";
import { openFile, revealSpan } from "../app/controller";
import { currentWorkflow, useStore } from "../app/store";
import { Doc } from "../sync/edits";
import type { GraphNode } from "../lib/types";
import { ProblemsBar } from "./parts";
import { StepInspector } from "./StepInspector";
import { ToolInspector } from "./ToolInspector";
import { WorkflowInspector } from "./WorkflowInspector";

/** A text field that commits on Enter or blur, and resets when `value` changes. */
export function Field(props: {
  label: string;
  value: string;
  placeholder?: string;
  mono?: boolean;
  multiline?: boolean;
  disabled?: boolean;
  onCommit: (v: string) => void;
}) {
  const [v, setV] = useState(props.value);
  useEffect(() => setV(props.value), [props.value]);
  const commit = () => {
    if (v !== props.value) props.onCommit(v);
  };
  const common = {
    value: v,
    placeholder: props.placeholder,
    disabled: props.disabled,
    className: props.mono ? "mono" : undefined,
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setV(e.target.value),
    onBlur: commit,
  };
  return (
    <label className="field">
      <span>{props.label}</span>
      {props.multiline ? (
        <textarea
          {...common}
          rows={Math.min(18, Math.max(3, v.split("\n").length + 1))}
          spellCheck={false}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) commit();
          }}
        />
      ) : (
        <input {...common} spellCheck={false} onKeyDown={(e) => e.key === "Enter" && commit()} />
      )}
    </label>
  );
}

/**
 * The right panel: the selected tool, else the selected step, else the
 * workflow — with the open file's problems docked under whichever it is.
 */
export function Inspector() {
  const wf = useStore(currentWorkflow);
  const graph = useStore((s) => s.graph);
  const graphSource = useStore((s) => s.graphSource);
  const selection = useStore((s) => s.selection);
  const stale = useStore((s) => s.stale);
  const tool = useStore((s) => s.tool);
  const doc = useMemo(() => (graph ? new Doc(graphSource, graph) : null), [graph, graphSource]);
  if (doc && tool) {
    return (
      <>
        <fieldset className="inspector" disabled={stale}>
          <ToolInspector doc={doc} name={tool.name} method={tool.method} />
        </fieldset>
        <ProblemsBar />
      </>
    );
  }
  if (!wf || !doc) return <div className="inspector-body muted">Nothing selected. Pick a tool on the left to edit it.</div>;
  const node = wf.nodes.find((n) => n.id === selection);
  if (node?.file) return <ForeignInspector node={node} />;
  return (
    <>
      <fieldset className="inspector" disabled={stale}>
        {node ? <StepInspector key={node.id} wf={wf} node={node} doc={doc} /> : <WorkflowInspector key={wf.name} wf={wf} doc={doc} />}
      </fieldset>
      <ProblemsBar />
    </>
  );
}

/** A step another fragment of a merged partial workflow declares: shown, edited in its own file. */
function ForeignInspector({ node }: { node: GraphNode }) {
  const file = node.file!;
  return (
    <div className="inspector-body">
      <div className="inspector-kind">{node.kind} · another fragment</div>
      <h3 className="mono">{node.name}</h3>
      <p className="muted small">
        Declared in <span className="mono">{file}</span>, another fragment of this partial workflow. It is shown here so the whole flow
        reads in one diagram; edit it in its own file.
      </p>
      <div className="button-row">
        <button className="btn small" onClick={() => void openFile(file)}>
          Open file
        </button>
        <button className="btn small" onClick={() => void revealSpan(node.span, file)}>
          Show in code
        </button>
      </div>
    </div>
  );
}
