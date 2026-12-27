import { describe, expect, it } from "vitest";
import {
  addInput,
  addWorkflow,
  applyEdits,
  connect,
  deleteNode,
  Doc,
  EditError,
  getBody,
  insertState,
  moveNode,
  removeEdge,
  removeInput,
  renameNode,
  setBody,
  setDescription,
  updateInput,
  setTimeoutClause,
  type EditResult,
} from "./edits";
import { OffsetMap } from "./offsets";
import { newWorkflowSource } from "./templates";
import { graphOf, MHL } from "./testutil";

const SRC = `// Order handling — ünïcödé comment stays put
agent Writer { engine: "cli/claude" }

/// Handles orders
workflow Orders {
    input kind: string = "small"

    // the first step
    step Intake {
        log("intake")
    }

    step Classify {
        goto match kind {
            "small" -> Ship
            _ -> fail("unknown")
        }
    }

    step Ship timeout 5m {
        log("ship")
    }
}
`;

function doc(src = SRC) {
  return new Doc(src, graphOf(src));
}

/** Applies an edit and re-graphs the result, which must still parse. */
function apply(d: Doc, r: EditResult) {
  const src = applyEdits(d.src, r.edits);
  const g = graphOf(src);
  expect(g.ok, `${src}\n${JSON.stringify(g.diagnostics)}`).toBe(true);
  return { src, g, wf: g.workflows[0], doc: new Doc(src, g) };
}

function trace(d: { wf: { edges: { from: string; to: string; kind: string }[] } }) {
  return d.wf.edges.map((e) => `${e.from}>${e.to}:${e.kind}`);
}

describe.skipIf(!MHL)("edits round-trip through mhl graph", () => {
  it("inserts a state between two steps (Step Functions-style)", () => {
    const d = doc();
    const r = insertState(d, "Orders", "agent", { after: "Intake" });
    expect(r.select).toBe("Ask");
    const out = apply(d, r);
    expect(out.wf.nodes.map((n) => n.id)).toEqual(["Intake", "Ask", "Classify", "Ship"]);
    expect(trace(out).slice(0, 3)).toEqual(["$start>Intake:next", "Intake>Ask:next", "Ask>Classify:next"]);
    expect(out.wf.nodes[1].calls).toEqual(["Writer.run"]);
    expect(out.src).toContain("// Order handling — ünïcödé comment stays put");
    expect(out.src).toContain("    // the first step\n    step Intake {");
  });

  it("inserts before the first step, at the end, and into a parallel group", () => {
    let d = doc();
    let out = apply(d, insertState(d, "Orders", "pass", { before: "Intake" }));
    expect(out.wf.nodes[0].id).toBe("Step");
    out = apply(out.doc, insertState(out.doc, "Orders", "parallel", { end: true }));
    expect(out.wf.nodes.map((n) => n.id).slice(-3)).toEqual(["Fan", "FanLeft", "FanRight"]);
    // A new group comes with its merge, the place to combine its branches.
    expect(out.wf.nodes.find((n) => n.id === "Fan")!.merge?.param).toBe("branches");
    expect(out.g.diagnostics).toEqual([]);
    out = apply(out.doc, insertState(out.doc, "Orders", "approval", { into: "Fan" }));
    expect(out.wf.nodes.find((n) => n.id === "Fan")!.children).toEqual(["FanLeft", "FanRight", "Approve"]);
    // A branch added later lands before the merge, which stays the group's last member.
    expect(out.src.indexOf("step Approve")).toBeLessThan(out.src.indexOf("merge (branches)"));
    expect(out.g.diagnostics).toEqual([]);
    d = out.doc;
    expect(() => insertState(d, "Orders", "choice", { into: "Fan" })).toThrow(EditError);
  });

  it("fills an empty workflow body", () => {
    const d = doc("workflow Empty {\n}\n");
    const out = apply(d, insertState(d, "Empty", "succeed", { end: true }));
    expect(out.src).toBe("workflow Empty {\n    step Done {\n        complete()\n    }\n}\n");
    const d2 = doc("workflow Inline { }\n");
    expect(apply(d2, insertState(d2, "Inline", "pass", { end: true })).wf.nodes).toHaveLength(1);
  });

  it("renames a step and every reference to it", () => {
    const d = doc();
    const out = apply(d, renameNode(d, "Orders", "Ship", "Deliver"));
    expect(out.wf.nodes.map((n) => n.id)).toContain("Deliver");
    expect(trace(out)).toContain("Classify>Deliver:match");
    expect(() => renameNode(d, "Orders", "Ship", "Intake")).toThrow(/already exists/);
    expect(() => renameNode(d, "Orders", "Ship", "9x")).toThrow(/valid name/);
  });

  it("deletes a step with its lines", () => {
    const d = doc();
    const out = apply(d, deleteNode(d, "Orders", "Intake"));
    expect(out.wf.nodes.map((n) => n.id)).toEqual(["Classify", "Ship"]);
    expect(out.src).not.toMatch(/\n\n\n/);
  });

  it("sets, changes and clears a timeout", () => {
    let d = doc();
    let out = apply(d, setTimeoutClause(d, "Orders", "Intake", "30s"));
    expect(out.wf.nodes[0].timeout).toBe("30s");
    out = apply(out.doc, setTimeoutClause(out.doc, "Orders", "Ship", "1h"));
    expect(out.wf.nodes.find((n) => n.id === "Ship")!.timeout).toBe("1h");
    d = out.doc;
    out = apply(d, setTimeoutClause(d, "Orders", "Ship", ""));
    expect(out.src).toContain("    step Ship {");
    expect(() => setTimeoutClause(d, "Orders", "Ship", "5 minutes")).toThrow(EditError);
  });

  it("replaces and clears a timeout that names a limits declaration's value", () => {
    const src = `limits Polling {
    timeouts: { deploy: 5m }
}

workflow Ship {
    step Deploy timeout Polling.timeouts.deploy {
        log("deploy")
    }
}
`;
    const d = new Doc(src, graphOf(src));
    expect(d.workflow("Ship").nodes[0].timeout).toBe("Polling.timeouts.deploy");
    let out = apply(d, setTimeoutClause(d, "Ship", "Deploy", "30s"));
    expect(out.src).toContain("    step Deploy timeout 30s {");
    out = apply(d, setTimeoutClause(d, "Ship", "Deploy", ""));
    expect(out.src).toContain("    step Deploy {");
  });

  it("connects steps with goto, complete() and fail()", () => {
    const d = doc();
    let out = apply(d, connect(d, "Orders", "Ship", "Intake"));
    expect(trace(out)).toContain("Ship>Intake:goto");
    expect(out.wf.nodes.find((n) => n.id === "Ship")!.fallsThrough).toBe(false);
    // retargets the now-unconditional trailing goto instead of adding another
    out = apply(out.doc, connect(out.doc, "Orders", "Ship", "Classify"));
    expect(trace(out).filter((t) => t.startsWith("Ship>"))).toEqual(["Ship>Classify:goto"]);
    out = apply(out.doc, connect(out.doc, "Orders", "Intake", "$end"));
    expect(trace(out)).toContain("Intake>$end:end");
    // connecting to the step it already falls into is a no-op
    expect(connect(d, "Orders", "Intake", "Classify").edits).toEqual([]);
  });

  it("removes a goto line and a match arm", () => {
    const d = doc();
    let out = apply(d, connect(d, "Orders", "Ship", "Intake"));
    const g = out.wf.edges.find((e) => e.kind === "goto")!;
    out = apply(out.doc, removeEdge(out.doc, "Orders", g));
    expect(trace(out)).not.toContain("Ship>Intake:goto");
    const arm = out.wf.edges.find((e) => e.kind === "match" && e.to === "Ship")!;
    out = apply(out.doc, removeEdge(out.doc, "Orders", arm));
    expect(trace(out).filter((t) => t.startsWith("Classify>"))).toEqual(["Classify>$fail:match"]);
  });

  it("removes a route arm (the canvas draws it leaving the route's node)", () => {
    const src = `workflow R {
    input kind: string = "a"
    route Pick(k: string) {
        "a" -> A
        "b" -> B
        _ -> fail("unknown")
    }
    step Gate {
        goto Pick(kind)
    }
    step A {
        complete()
    }
    step B {
        complete()
    }
}
`;
    const d = doc(src);
    const arm = d.graph.workflows[0].routes[0].arms.find((a) => a.target === "B")!;
    const out = apply(d, removeEdge(d, "R", { from: "route:Pick", to: "B", kind: "route", via: "Pick", label: arm.pattern, span: arm.targetSpan }));
    expect(out.wf.routes[0].arms.map((a) => a.pattern)).toEqual(['"a"', "_"]);
    expect(trace(out).filter((t) => t.startsWith("Gate>"))).toEqual(["Gate>A:route", "Gate>$fail:route"]);
  });

  it("graphs an entry route: marked entry, the start edges are its arms", () => {
    const g = graphOf(`workflow R {
    input k: string = "a"
    step First { }
    entry route Pick(k: string) {
        "a" -> A
        _ -> fail("unknown")
    }
    step A { complete() }
}
`);
    expect(g.ok, JSON.stringify(g.diagnostics)).toBe(true);
    const wf = g.workflows[0];
    expect(wf.routes[0]).toMatchObject({ name: "Pick", entry: true });
    expect(trace({ wf }).filter((t) => t.startsWith("$start>"))).toEqual(["$start>A:route", "$start>$fail:route"]);
    expect(wf.edges.filter((e) => e.from === "$start").every((e) => e.via === "Pick")).toBe(true);
  });

  it("reads and replaces a step body", () => {
    const d = doc();
    expect(getBody(d, "Orders", "Classify")).toBe('goto match kind {\n    "small" -> Ship\n    _ -> fail("unknown")\n}');
    const out = apply(d, setBody(d, "Orders", "Intake", 'log("a")\nif (kind == "x") goto Ship'));
    expect(trace(out)).toContain("Intake>Ship:goto");
    expect(out.src).toContain('    step Intake {\n        log("a")\n        if (kind == "x") goto Ship\n    }');
  });

  it("moves a step", () => {
    const d = doc();
    const out = apply(d, moveNode(d, "Orders", "Ship", -1));
    expect(out.wf.nodes.map((n) => n.id)).toEqual(["Intake", "Ship", "Classify"]);
  });

  it("rewrites an input in place", () => {
    const d = doc();
    let out = apply(d, updateInput(d, "Orders", "kind", "size", "number", "3"));
    expect(out.wf.inputs.map((i) => `${i.name}:${i.type}=${i.default}`)).toEqual(["size:number=3"]);
    out = apply(out.doc, updateInput(out.doc, "Orders", "size", "size", "number", ""));
    expect(out.wf.inputs[0].default).toBeUndefined();
    expect(updateInput(out.doc, "Orders", "size", "size", "number", "").edits).toEqual([]);
    expect(() => updateInput(out.doc, "Orders", "size", "1x", "number", "")).toThrow("not a valid input name");
    expect(() => updateInput(out.doc, "Orders", "nope", "x", "number", "")).toThrow("not found");
  });

  it("edits inputs and the description", () => {
    const d = doc();
    let out = apply(d, addInput(d, "Orders", "approved", "bool", "false"));
    expect(out.wf.inputs.map((i) => `${i.name}:${i.type}=${i.default}`)).toEqual(["kind:string=\"small\"", "approved:bool=false"]);
    out = apply(out.doc, removeInput(out.doc, "Orders", "kind"));
    expect(out.wf.inputs.map((i) => i.name)).toEqual(["approved"]);
    expect(out.wf.description).toBe("Handles orders");
    out = apply(out.doc, setDescription(out.doc, "Orders", 'Says "hi"'));
    expect(out.wf.description).toBe('Says "hi"');
    expect(out.src).toContain('\n/// Says "hi"\nworkflow Orders {\n    input approved');
    out = apply(out.doc, setDescription(out.doc, "Orders", "Handles orders.\n\nNever ships twice."));
    expect(out.wf.description).toBe("Handles orders.\n\nNever ships twice.");
    expect(out.src).toContain("/// Handles orders.\n///\n/// Never ships twice.\nworkflow Orders {");
    out = apply(out.doc, setDescription(out.doc, "Orders", ""));
    expect(out.wf.description).toBeUndefined();
    expect(out.src).not.toContain("///");
    expect(out.src).toContain('agent Writer { engine: "cli/claude" }\n\nworkflow Orders {');
  });

  it("moves an old description: property to the /// block", () => {
    const d = doc(SRC.replace("/// Handles orders\nworkflow Orders {\n", 'workflow Orders {\n    description: "Handles orders"\n'));
    expect(d.workflow("Orders").description).toBe("Handles orders");
    const out = apply(d, setDescription(d, "Orders", "Handles orders."));
    expect(out.wf.description).toBe("Handles orders.");
    expect(out.src).toContain("\n/// Handles orders.\nworkflow Orders {\n    input kind");
    expect(out.src).not.toContain("description:");
    expect(out.g.diagnostics).toEqual([]);
  });

  it("adds a new workflow to the file", () => {
    const d = doc();
    const r = addWorkflow(d, newWorkflowSource);
    const out = apply(d, r);
    expect(out.g.workflows.map((w) => w.name)).toEqual(["Orders", "Workflow"]);
  });
});

describe("OffsetMap", () => {
  it("maps UTF-8 byte offsets onto UTF-16 indices", () => {
    const s = "aé😀b";
    const m = new OffsetMap(s);
    // bytes: a=0, é=1..2, 😀=3..6, b=7
    expect(m.toUtf16(0)).toBe(0);
    expect(m.toUtf16(1)).toBe(1);
    expect(m.toUtf16(3)).toBe(2);
    expect(m.toUtf16(7)).toBe(4);
    expect(m.toUtf16(8)).toBe(5);
    expect(m.toByte(4)).toBe(7);
  });

  it("is the identity for ASCII", () => {
    const m = new OffsetMap("abc");
    expect(m.toUtf16(2)).toBe(2);
    expect(m.toByte(2)).toBe(2);
  });
});
