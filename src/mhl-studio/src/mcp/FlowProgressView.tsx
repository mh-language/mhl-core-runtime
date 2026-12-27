// The workflow a tool runs, drawn while it runs: the Designer's diagram,
// read-only, with each step's state and the path taken so far. What feeds
// it is progress.ts — a tools/call's progress notifications, or an async
// run's status.
import { useEffect, useMemo, useState } from "react";
import { Background, Controls, MarkerType, ReactFlow, ReactFlowProvider, useReactFlow, type Edge } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { api, joinPath } from "../lib/api";
import type { Workflow } from "../lib/types";
import { isMh, useStore as useApp } from "../app/store";
import { layoutWorkflow, takenEdges, type FlowEdgeData, type Layout } from "../canvas/layout";
import { nodeTypes, RunStatusContext } from "../canvas/nodes";
import { edgeTypes } from "../canvas/ElkEdge";
import { FIT } from "../canvas/viewport";
import type { FlowProgress } from "./progress";

/** The steps of every stage drawn, not one card per stage: the point is to see which step runs. */
const VIEW = { expanded: true } as const;

/** `text` may declare workflow or pipeline `name` (a cheap test before graphing the file). */
export function mayDeclare(text: string, name: string): boolean {
  return new RegExp(`\\b(?:workflow|pipeline)\\s+${name.replace(/[^A-Za-z0-9_]/g, "")}\\b`).test(text);
}

/**
 * The workflow named `name` among the workspace's saved files, as `mhl graph`
 * sees it — whole, when it is split in `partial` fragments. Null when no file
 * declares it (an alias, a server started on another folder).
 */
export async function findWorkflow(name: string, root: string, files: string[]): Promise<Workflow | null> {
  let fragment: Workflow | null = null;
  for (const rel of files.filter(isMh)) {
    const path = joinPath(root, rel);
    try {
      const src = await api.readFile(path);
      if (!mayDeclare(src, name)) continue;
      const g = await api.graph(path, src);
      const wf = g.ok ? g.workflows.find((w) => w.name === name) : undefined;
      if (!wf) continue;
      if (!wf.partial) return wf;
      // The fragment that starts it imports the others: merged from there.
      if (wf.nodes.some((n) => n.entry) || wf.routes.some((r) => r.entry)) {
        const merged = await api.graph(path, src, { merged: true });
        return (merged.ok && merged.workflows.find((w) => w.name === name)) || wf;
      }
      fragment ??= wf;
    } catch {
      // unreadable or not graphable: another file may still declare it
    }
  }
  return fragment;
}

function Diagram({ wf, progress }: { wf: Workflow; progress: FlowProgress }) {
  const scheme = useApp((s) => s.scheme);
  const flow = useReactFlow();
  const [layout, setLayout] = useState<Layout>({ nodes: [], edges: [] });
  useEffect(() => {
    let cancelled = false;
    layoutWorkflow(wf, VIEW)
      .then((l) => {
        if (cancelled) return;
        setLayout(l);
        requestAnimationFrame(() => void flow.fitView({ ...FIT, minZoom: 0.2, duration: 0 }));
      })
      .catch((e) => console.error("layout", e));
    return () => {
      cancelled = true;
    };
  }, [wf, flow]);

  const taken = useMemo(() => takenEdges(wf, progress.visits, progress.ended, VIEW), [wf, progress.visits, progress.ended]);
  const edges: Edge[] = useMemo(
    () =>
      layout.edges.map((e) => {
        const d = e.data as FlowEdgeData;
        const isTaken = taken.has(`${d.edge.from}>${d.edge.to}`);
        return { ...e, data: { ...d, taken: isTaken }, markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16 }, zIndex: isTaken ? 2 : 1 };
      }),
    [layout.edges, taken],
  );
  return (
    <RunStatusContext.Provider value={progress.statuses}>
      <ReactFlow
        nodes={layout.nodes}
        edges={edges}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        nodesDraggable={false}
        nodesConnectable={false}
        elementsSelectable={false}
        nodesFocusable={false}
        edgesFocusable={false}
        deleteKeyCode={null}
        selectionKeyCode={null}
        multiSelectionKeyCode={null}
        colorMode={scheme}
        minZoom={0.2}
        maxZoom={2}
      >
        <Background gap={20} size={1} />
        <Controls showInteractive={false} position="top-right" fitViewOptions={{ ...FIT, minZoom: 0.2 }} />
      </ReactFlow>
    </RunStatusContext.Provider>
  );
}

/**
 * The diagram of tool `tool`'s workflow with `progress` on it. Nothing at
 * all when the workflow is not in the open folder, which `onMissing` tells
 * the caller. `version` changes when the server reloaded its files.
 */
export function FlowProgressView({ tool, progress, version, onMissing }: { tool: string; progress: FlowProgress; version?: unknown; onMissing?: () => void }) {
  const root = useApp((s) => s.root);
  const files = useApp((s) => s.files);
  const [wf, setWf] = useState<Workflow | null>(null);
  useEffect(() => {
    let live = true;
    setWf(null);
    const done = (w: Workflow | null) => {
      if (!live) return;
      setWf(w);
      if (!w) onMissing?.();
    };
    if (root) void findWorkflow(tool, root, files).then(done);
    else done(null);
    return () => {
      live = false;
    };
    // `files` is a new array on every listing: its content is what matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tool, root, files.join("\n"), version]);
  if (!wf) return null;
  return (
    <div className="mcp-flow" aria-label={`Progress of ${tool}`}>
      <ReactFlowProvider>
        <Diagram wf={wf} progress={progress} />
      </ReactFlowProvider>
    </div>
  );
}
