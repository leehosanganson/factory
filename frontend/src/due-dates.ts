import { localDay } from './calendar-days.ts';

// Build local calendar days without a time zone shift.
export function dueDayWords(day: string, showYear = false, weekday = true) {
  const [year, month, date] = day.split('-').map(Number);
  const value = new Date(year, month - 1, date);
  const prefix = weekday ? value.toLocaleDateString(undefined, { weekday: 'short' }) + ' ' : '';
  return prefix + value.toLocaleDateString(undefined, { day: 'numeric', month: 'short', ...(showYear && { year: 'numeric' }) });
}

// dueWords is the card text for a due date: "Overdue · Mon 15 Dec" on a request past its day that no one has finished, "Due today" on the day, otherwise "Due Mon 15 Dec". A Done request never reads as overdue.
export function dueWords(due: string | undefined, done: boolean, now: Date = new Date(), showYear = false): { text: string; overdue: boolean } | null {
  if (!due) return null;
  const today = localDay(now);
  if (!done && due < today) return { text: `Overdue · ${dueDayWords(due, showYear)}`, overdue: true };
  if (!done && due === today) return { text: 'Due today', overdue: false };
  return { text: `Due ${dueDayWords(due, showYear)}`, overdue: false };
}

// DueFilter is the board's due date filter: any request, overdue ones, ones due from today through the next 7 days, or ones with no due date.
export type DueFilter = 'any' | 'overdue' | 'week' | 'none';

// matchesDueFilter keeps a request for the board's due filter. Overdue uses the same rule as the card wording, so a Done request is never overdue.
export function matchesDueFilter(due: string | undefined, done: boolean, filter: DueFilter, now: Date = new Date()) {
  if (filter === 'any') return true;
  if (filter === 'none') return !due;
  if (filter === 'overdue') return dueWords(due, done, now)?.overdue === true;
  if (!due) return false;
  const weekOut = new Date(now);
  weekOut.setDate(weekOut.getDate() + 7);
  return due >= localDay(now) && due <= localDay(weekOut);
}

// compareDue orders requests by due date, soonest first, with undated requests last. Equal dates compare as 0, so a stable sort keeps their order.
export function compareDue(a: string | undefined, b: string | undefined) {
  if (a === b) return 0;
  if (!a) return 1;
  if (!b) return -1;
  return a < b ? -1 : 1;
}
