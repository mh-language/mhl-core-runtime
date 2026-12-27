import { describe, expect, it } from "vitest";
import { isoDay, localNow, monthGrid, shiftMonth, splitLocal } from "./calendar";

describe("calendar", () => {
  it("lays a month out in six weeks, Sunday first", () => {
    const g = monthGrid(2026, 1); // 1 January 2026 is a Thursday
    expect(g).toHaveLength(42);
    expect(isoDay(g[0])).toBe("2025-12-28");
    expect(g[0].inMonth).toBe(false);
    expect(isoDay(g[4])).toBe("2026-01-01");
    expect(g[4].inMonth).toBe(true);
    expect(isoDay(g[41])).toBe("2026-02-07");
    expect(g.filter((d) => d.inMonth)).toHaveLength(31);
  });

  it("knows a leap February and a month that starts on Sunday", () => {
    expect(monthGrid(2024, 2).filter((d) => d.inMonth)).toHaveLength(29);
    expect(monthGrid(2026, 2).filter((d) => d.inMonth)).toHaveLength(28);
    expect(isoDay(monthGrid(2026, 2)[0])).toBe("2026-02-01");
  });

  it("moves across a year's end", () => {
    expect(shiftMonth(2026, 12, 1)).toEqual({ year: 2027, month: 1 });
    expect(shiftMonth(2026, 1, -1)).toEqual({ year: 2025, month: 12 });
    expect(shiftMonth(2026, 6, -18)).toEqual({ year: 2024, month: 12 });
  });

  it("splits a wall clock into its day and time", () => {
    expect(splitLocal("2026-01-31T09:30:15")).toEqual({ year: 2026, month: 1, day: 31, time: "09:30:15" });
    expect(splitLocal("2026-01-31T09:30")).toEqual({ year: 2026, month: 1, day: 31, time: "09:30" });
    expect(splitLocal("2026-01-31")).toEqual({ year: 2026, month: 1, day: 31, time: "00:00:00" });
    expect(splitLocal("")).toBeNull();
    expect(splitLocal("tomorrow")).toBeNull();
  });

  it("writes now as a wall clock", () => {
    expect(localNow(new Date(2026, 0, 5, 7, 8, 9))).toBe("2026-01-05T07:08:09");
  });
});
