import { describe, expect, it } from "vitest";
import { agoLabel, limitsView, resetLabel, type AgentLimits } from "./limits";

const now = new Date(2026, 11, 26, 10, 0).getTime();
const at = (d: number, h: number, m = 0) => new Date(2026, 11, d, h, m).getTime() / 1000;
const limits = (over: Partial<AgentLimits>): AgentLimits => ({ agent: "codex", source: "query", seen_ms: now, windows: [], plan: "", blocked: "", error: "", ...over });

describe("resetLabel", () => {
  it("names the day only as far as needed", () => {
    expect(resetLabel(0, now)).toBe("");
    expect(resetLabel(at(26, 9), now)).toBe("already reset");
    expect(resetLabel(at(26, 14, 30), now)).toMatch(/^at /);
    expect(resetLabel(at(27, 9), now)).toMatch(/^tomorrow /);
    expect(resetLabel(new Date(2027, 0, 9, 9).getTime() / 1000, now)).toMatch(/^on /);
  });
});

describe("agoLabel", () => {
  it("goes from now to days", () => {
    expect(agoLabel(now, now)).toBe("now");
    expect(agoLabel(now - 12 * 60000, now)).toBe("12 min ago");
    expect(agoLabel(now - 3 * 3600000, now)).toBe("3 h ago");
    expect(agoLabel(now - 72 * 3600000, now)).toBe("3 days ago");
  });
});

describe("limitsView", () => {
  it("has a note alone while asking, with no source, or on an error", () => {
    expect(limitsView(null, "Codex", now)).toEqual({ rows: [], note: "Asking…", error: false });
    expect(limitsView(limits({ agent: "devin", source: "none" }), "Devin", now).note).toContain("Devin does not report");
    expect(limitsView(limits({ agent: "claude", source: "none" }), "Claude", now).note).toContain("after its first turn");
    expect(limitsView(limits({ error: "not logged in" }), "Codex", now)).toEqual({ rows: [], note: "not logged in", error: true });
  });

  it("gives each window a bar, a value and a level", () => {
    const view = limitsView(
      limits({
        plan: "prolite",
        blocked: "5 hours",
        windows: [
          { name: "weekly", used_pct: 37.4, resets_at: at(27, 9) },
          { name: "5 hours", used_pct: 100, resets_at: at(26, 14) },
          { name: "daily", used_pct: 85, resets_at: 0 },
          { name: "old", used_pct: 90, resets_at: at(26, 9) },
        ],
      }),
      "Codex",
      now,
    );
    expect(view.rows.map((r) => [r.name, r.value, r.level, r.width])).toEqual([
      ["weekly", "37%", "", 37.4],
      ["5 hours", "reached", "blocked", 100],
      ["daily", "85%", "warn", 85],
      ["old", "reset", "", 0],
    ]);
    expect(view.rows[0].reset).toMatch(/^resets tomorrow /);
    expect(view.rows[2].reset).toBe("");
    expect(view.note).toBe("prolite plan · asked now");
  });

  it("says a value came from the last call", () => {
    const view = limitsView(limits({ agent: "claude", source: "last_call", seen_ms: now - 5 * 60000, windows: [{ name: "5 hours", used_pct: null, resets_at: 0 }] }), "Claude", now);
    expect(view.rows[0].value).toBe("—");
    expect(view.note).toBe("seen 5 min ago, in the last call");
  });
});
