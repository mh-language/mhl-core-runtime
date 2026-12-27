// The days a calendar shows for a month, and the small date arithmetic of
// the `date`/`datetime` picker (FieldInput.tsx). All in calendar terms, with
// no time zone: a day is a year, a month (1-12) and a day of the month.

export interface Day {
  year: number;
  month: number;
  day: number;
  /** False for the days of the months before and after that fill the first and last weeks. */
  inMonth: boolean;
}

const pad = (n: number, width = 2) => String(n).padStart(width, "0");

/** A day as a `date` writes it: YYYY-MM-DD. */
export function isoDay(d: { year: number; month: number; day: number }): string {
  return `${pad(d.year, 4)}-${pad(d.month)}-${pad(d.day)}`;
}

/** The six weeks, Sunday first, that hold a month: always 42 days, so the grid never changes height. */
export function monthGrid(year: number, month: number): Day[] {
  const first = new Date(Date.UTC(year, month - 1, 1));
  const start = new Date(first);
  start.setUTCDate(1 - first.getUTCDay());
  return Array.from({ length: 42 }, (_, i) => {
    const d = new Date(start);
    d.setUTCDate(start.getUTCDate() + i);
    return { year: d.getUTCFullYear(), month: d.getUTCMonth() + 1, day: d.getUTCDate(), inMonth: d.getUTCMonth() === month - 1 };
  });
}

/** The month `by` months after (or before) a month. */
export function shiftMonth(year: number, month: number, by: number): { year: number; month: number } {
  const d = new Date(Date.UTC(year, month - 1 + by, 1));
  return { year: d.getUTCFullYear(), month: d.getUTCMonth() + 1 };
}

/** A wall clock (`YYYY-MM-DDTHH:mm[:ss]`, or a day alone) split into its day and its time; null when it is neither. */
export function splitLocal(local: string): { year: number; month: number; day: number; time: string } | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})(?:T(\d{2}:\d{2}(?::\d{2})?))?$/.exec(local);
  if (!m) return null;
  return { year: +m[1], month: +m[2], day: +m[3], time: m[4] ?? "00:00:00" };
}

/** This machine's wall clock now, as `YYYY-MM-DDTHH:mm:ss`. */
export function localNow(now = new Date()): string {
  return `${isoDay({ year: now.getFullYear(), month: now.getMonth() + 1, day: now.getDate() })}T${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`;
}

export const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];
export const WEEKDAYS = ["S", "M", "T", "W", "T", "F", "S"];
