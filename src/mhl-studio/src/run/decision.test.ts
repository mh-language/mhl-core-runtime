import { describe, expect, it } from "vitest";
import { buildDecision, decisionFields, initialValue } from "./decision";

const REVIEW = {
  type: "object",
  title: "Review",
  properties: {
    action: { type: "string", description: "mhl enum Action", enum: ["Approve", "Revise", "Reject"] },
    feedback: { type: "string" },
    score: { type: "number" },
    urgent: { type: "boolean" },
  },
  required: ["action"],
};

describe("decision form", () => {
  it("has one field per property, enums as options", () => {
    const fields = decisionFields(REVIEW);
    expect(fields.map((f) => [f.name, f.kind, f.required])).toEqual([
      ["action", "enum", true],
      ["feedback", "string", false],
      ["score", "number", false],
      ["urgent", "boolean", false],
    ]);
    expect(fields[0].variants).toEqual(["Approve", "Revise", "Reject"]);
    expect(initialValue(fields[0])).toBe("Approve");
  });

  it("builds the decision, leaving out empty optional fields", () => {
    const fields = decisionFields(REVIEW);
    expect(buildDecision(fields, { action: "Revise", feedback: "", score: "3", urgent: "true" })).toEqual({ action: "Revise", score: 3, urgent: true });
    expect(() => buildDecision(fields, { action: "" })).toThrow(/action is required/);
    expect(() => buildDecision(fields, { action: "Approve", score: "x" })).toThrow(/number/);
  });

  it("takes a scalar decision as is", () => {
    const fields = decisionFields({ type: "boolean" });
    expect(fields).toMatchObject([{ name: "", kind: "boolean", required: true }]);
    expect(buildDecision(fields, { "": "true" })).toBe(true);
  });

  it("draws a decision with the tool form's fields: formats, lists, nested objects", () => {
    const fields = decisionFields({
      type: "object",
      properties: {
        report: { type: "string", format: "path" },
        due: { type: "string", format: "date" },
        links: { type: "array", items: { type: "string", format: "uri" } },
        owner: { type: "object", properties: { name: { type: "string" }, since: { type: "string", format: "date-time" } }, required: ["name"] },
      },
      required: ["report"],
    });
    expect(fields.map((f) => [f.name, f.kind, f.format ?? f.item?.format ?? ""])).toEqual([
      ["report", "string", "path"],
      ["due", "string", "date"],
      ["links", "list", "url"],
      ["owner", "object", ""],
    ]);
    expect(
      buildDecision(fields, {
        report: "./out.md",
        due: "2026-01-31",
        links: JSON.stringify(["https://a.dev", ""]),
        owner: JSON.stringify({ name: "Ada", since: "2026-01-31T09:30:00Z" }),
      }),
    ).toEqual({ report: "./out.md", due: "2026-01-31", links: ["https://a.dev"], owner: { name: "Ada", since: "2026-01-31T09:30:00Z" } });
    // An untouched list or object is left out, like an empty text.
    expect(buildDecision(fields, { report: "x", links: "", owner: JSON.stringify({ name: "" }) })).toEqual({ report: "x" });
    expect(() => buildDecision(fields, { report: "x", due: "31/01/2026" })).toThrow(/due: not a date/);
    expect(() => buildDecision(fields, { report: "x", links: '["a.dev"]' })).toThrow(/links: \[1\]: not a url/);
    expect(() => buildDecision(fields, { report: "x", owner: '{"since":"2026-01-31T09:30:00Z"}' })).toThrow(/owner: name: required/);
  });

  it("takes a scalar decision of any kind", () => {
    expect(buildDecision(decisionFields({ type: "string" }), { "": "" })).toBe("");
    expect(buildDecision(decisionFields({ type: "string", enum: ["A", "B"] }), { "": "B" })).toBe("B");
    expect(buildDecision(decisionFields({ type: "array", items: { type: "number" } }), { "": '["1","2"]' })).toEqual([1, 2]);
    expect(buildDecision(decisionFields({ type: "array", items: { type: "number" } }), { "": "" })).toEqual([]);
    expect(() => buildDecision(decisionFields({ type: "number" }), { "": "" })).toThrow(/required/);
    expect(() => buildDecision(decisionFields({ type: "string", format: "uri" }), { "": "x" })).toThrow(/the decision: not a url/);
  });
});
