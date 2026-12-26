// The bar above the preview: which file and workflow it shows, Run, and the
// switch between the flow and its code.
import { ChevronDown, Code, FileCode, PanelRightClose, Workflow, type LucideIcon } from "lucide-react";
import { openFile } from "../app/controller";
import { hasNoWorkflow, isMh, set, useStore } from "../app/store";
import { joinPath } from "../lib/api";
import { ICON } from "../lib/icons";
import { RunControls } from "../run/RunControls";
import { setPreview, useChat, type PreviewView } from "./store";

export function PreviewHead() {
  const root = useStore((s) => s.root);
  const files = useStore((s) => s.files);
  const activePath = useStore((s) => s.activePath);
  const graph = useStore((s) => s.graph);
  const workflow = useStore((s) => s.workflow);
  const noFlow = useStore(hasNoWorkflow);
  const view = useChat((s) => s.previewView);
  if (!root) return null;
  const mh = files.filter(isMh);
  const active = mh.find((f) => joinPath(root, f) === activePath) ?? "";
  const views: [PreviewView, string, LucideIcon][] = [
    ["design", "Flow", Workflow],
    ["code", "Code", Code],
  ];
  return (
    <div className="preview-head">
      {mh.length > 0 && (
        <label className="wf-select-wrap" title="The file the preview shows">
          <FileCode {...ICON} />
          <select className="wf-select" aria-label="File" value={active} onChange={(e) => void openFile(joinPath(root, e.target.value))}>
            {!active && <option value="">{activePath ? "another file" : "choose a file"}</option>}
            {mh.map((f) => (
              <option key={f} value={f}>
                {f}
              </option>
            ))}
          </select>
          <ChevronDown {...ICON} size={14} />
        </label>
      )}
      {graph && graph.workflows.length > 1 && (
        <label className="wf-select-wrap" title="The workflow the diagram shows and Run runs">
          <Workflow {...ICON} />
          <select className="wf-select" aria-label="Workflow" value={workflow ?? ""} onChange={(e) => set({ workflow: e.target.value, selection: null })}>
            {graph.workflows.map((w) => (
              <option key={w.name} value={w.name}>
                {w.name}
              </option>
            ))}
          </select>
          <ChevronDown {...ICON} size={14} />
        </label>
      )}
      <span className="spacer" />
      {activePath && !noFlow && <RunControls />}
      {!noFlow && (
        <div className="view-switch" role="group" aria-label="Preview">
          {views.map(([v, label, Icon]) => (
            <button key={v} className={view === v ? "active" : ""} aria-pressed={view === v} aria-label={label} title={label} onClick={() => setPreview({ previewView: v })}>
              <Icon {...ICON} />
            </button>
          ))}
        </div>
      )}
      <button className="tb-btn" onClick={() => setPreview({ previewOpen: false })} title="Hide the preview" aria-label="Hide preview">
        <PanelRightClose {...ICON} />
      </button>
    </div>
  );
}

/** What the preview shows before the folder has a workflow to draw. */
export function PreviewEmpty() {
  return (
    <div className="preview-empty muted">
      <Workflow {...ICON} size={28} />
      <p>The flow appears here as the agent writes it.</p>
    </div>
  );
}
