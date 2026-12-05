// The mhl TextMate grammar (src/mhl-vscode/syntaxes/mhl.tmLanguage.json),
// tokenized the way the studio's editor does it: shiki with its JavaScript
// regex engine. The same grammar highlights `.mh` in VS Code.
import { describe, expect, it } from "vitest";
import { createHighlighterCore } from "shiki/core";
import { createJavaScriptRegexEngine } from "shiki/engine/javascript";
import grammar from "../../../mhl-vscode/syntaxes/mhl.tmLanguage.json";

async function scopesOf(code: string): Promise<Map<string, string[]>> {
  const h = await createHighlighterCore({
    themes: [],
    langs: [{ ...(grammar as object), name: "mhl" } as never],
    engine: createJavaScriptRegexEngine({ forgiving: true }),
  });
  const out = new Map<string, string[]>();
  for (const line of h.codeToTokensBase(code, { lang: "mhl", includeExplanation: true }))
    for (const t of line)
      for (const e of t.explanation ?? []) {
        const word = e.content.trim();
        if (word) out.set(`${out.has(word) ? word + "#2" : word}`, e.scopes.map((s) => s.scopeName));
      }
  return out;
}

describe("mhl grammar", () => {
  it("highlights a fragment's header stage, after a typed signature too", async () => {
    for (const header of ["partial workflow Story stage Build {", "partial workflow Story(req: In): Out max 3 stage Build {"]) {
      const s = await scopesOf(`${header}\n    step A { log(1) }\n}\n`);
      expect(s.get("stage"), header).toContain("storage.type.declaration.mhl");
      expect(s.get("Build"), header).toContain("entity.name.label.mhl");
    }
  });

  it("highlights `sensitive` on an extensible property, after its type or its `in` list", async () => {
    for (const line of [
      'headers: object sensitive ["Authorization", "Cookie"] /// request headers',
      "token: string sensitive",
      'mode: string in ["a", "b"] sensitive /// doc',
    ]) {
      const s = await scopesOf(`extensible demo {\n    properties: {\n        ${line}\n    }\n}\n`);
      expect(s.get("sensitive"), line).toContain("storage.modifier.mhl");
    }
  });

  it("leaves `sensitive` alone where it is a plain name", async () => {
    const s = await scopesOf("pipeline P {\n    step A {\n        var sensitive = 1\n        log(sensitive)\n        var x = sensitive\n    }\n}\n");
    const plain = [...s].filter(([word]) => word.includes("sensitive"));
    expect(plain.length).toBeGreaterThanOrEqual(1);
    for (const [word, scopes] of plain) expect(scopes, word).not.toContain("storage.modifier.mhl");
  });

  it("leaves `stage` alone where it is a plain name", async () => {
    const s = await scopesOf("partial workflow W {\n    input stage: string = \"x\"\n    step_start: (step) -> { log(step.stage) }\n}\n");
    const plain = [...s].filter(([word]) => word.replace(/^\./, "").startsWith("stage"));
    expect(plain.length).toBeGreaterThanOrEqual(2); // the input's name and the member access
    for (const [, scopes] of plain) expect(scopes).not.toContain("storage.type.declaration.mhl");
  });
});
