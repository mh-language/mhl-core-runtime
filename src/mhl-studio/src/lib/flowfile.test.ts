import { describe, expect, it } from "vitest";
import { declaresFlow, pickFlowFile } from "./flowfile";

describe("declaresFlow", () => {
  it("sees a workflow or pipeline declaration, with its modifiers", () => {
    expect(declaresFlow("workflow Main {\n}")).toBe(true);
    expect(declaresFlow("/// Doc\nexport loop pipeline Refine max 3 {")).toBe(true);
    expect(declaresFlow("  partial workflow Story stage Build {")).toBe(true);
  });

  it("is not fooled by a tool file, a comment or a field", () => {
    expect(declaresFlow("export tool Verdict {\n  ok(): bool -> true\n}")).toBe(false);
    expect(declaresFlow("// workflow Main is in main.mh\ntool T {}")).toBe(false);
    expect(declaresFlow("tool T {\n  f(): any -> { workflow: 1 }\n}")).toBe(false);
  });
});

describe("pickFlowFile", () => {
  const files: Record<string, string> = { "/p/main.mh": "workflow Main {}", "/p/tools/slug.mh": "export tool Slug {}", "/p/agents.mh": "export agent A {}" };
  const read = async (p: string) => {
    if (!(p in files)) throw new Error("gone");
    return files[p];
  };

  it("prefers the file with the workflow, whatever was written last", async () => {
    expect(await pickFlowFile(["/p/main.mh", "/p/agents.mh", "/p/tools/slug.mh"], read, false)).toBe("/p/main.mh");
  });

  it("falls back to the last file only when nothing is shown yet", async () => {
    expect(await pickFlowFile(["/p/agents.mh", "/p/tools/slug.mh", "/p/gone.mh"], read, false)).toBe("/p/gone.mh");
    expect(await pickFlowFile(["/p/agents.mh", "/p/tools/slug.mh"], read, true)).toBeNull();
    expect(await pickFlowFile([], read, false)).toBeNull();
  });
});
