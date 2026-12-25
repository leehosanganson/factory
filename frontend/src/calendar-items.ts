import type { CalendarEvent, Occurrence } from './calendar-event';
import type { ScheduleAssignee } from './schedule-sheet';
import { threadLabel, type Thread } from './thread-card';
import { addDays, clockWords, daysBetween, localDay, localMinutes, longDay, minutesBetween, minutesOf, moveTime } from './calendar-days';

export type Runs = { schedule_id: string; title: string; repository: string; assignee: ScheduleAssignee; at: string[]; more: boolean };
export type CalendarAnswer = { events: Occurrence[]; tickets: Thread[]; runs: Runs[]; truncated: boolean };

// Item is one thing on the calendar. from and to are its first and last day. start and end are minutes of those days; a
// thing without them takes whole days.
export type Item = { key: string; title: string; repository: string; from: string; to: string; start?: number; end?: number } & (
  { kind: 'event'; shown: Occurrence } | { kind: 'ticket'; thread: Thread } | { kind: 'run'; runs: Runs; count: number });

// A schedule that runs more often than this in a day is one line for the whole day.
const busyRuns = 3;

export function itemsOf({ events, tickets, runs }: CalendarAnswer): Item[] {
  const items: Item[] = [];
  for (const shown of events) {
    const { event, occurrence } = shown, base = { kind: 'event' as const, key: `event:${event.id}:${occurrence}`, title: event.title, repository: event.repository, shown };
    if (event.all_day) { items.push({ ...base, from: shown.start!, to: shown.end! }); continue; }
    const start = new Date(shown.start_at!), end = new Date(shown.end_at!), from = localDay(start);
    let to = localDay(end), last = localMinutes(end);
    // What ends at midnight does not touch the day that begins then.
    if (!last && to > from) { to = addDays(to, -1); last = 24 * 60; }
    items.push({ ...base, from, to, start: localMinutes(start), end: last });
  }
  for (const thread of tickets) {
    const from = thread.start_date ?? thread.due_date, to = thread.due_date ?? thread.start_date;
    if (from && to) items.push({ kind: 'ticket', key: `ticket:${thread.id}`, title: threadLabel(thread), repository: thread.project ?? '', from, to, thread });
  }
  for (const run of runs) {
    const days = new Map<string, number[]>();
    for (const at of run.at) {
      const time = new Date(at), day = localDay(time);
      days.set(day, [...days.get(day) ?? [], localMinutes(time)]);
    }
    for (const [day, times] of days) {
      const base = { kind: 'run' as const, title: run.title, repository: run.repository, from: day, to: day, runs: run };
      if (times.length > busyRuns) items.push({ ...base, key: `run:${run.schedule_id}:${day}`, count: times.length });
      else for (const start of times) items.push({ ...base, key: `run:${run.schedule_id}:${day}:${start}`, count: 1, start, end: start });
    }
  }
  return items.sort((a, b) => a.from.localeCompare(b.from) || daysBetween(b.from, b.to) - daysBetween(a.from, a.to)
    || (a.start ?? -1) - (b.start ?? -1) || a.title.localeCompare(b.title) || a.key.localeCompare(b.key));
}

// wholeDays is true for what stands above the hours of a week: it has no time, or lasts a day or more.
export const wholeDays = ({ from, to, start, end }: Item) => start === undefined || daysBetween(from, to) * 24 * 60 + end! - start >= 24 * 60;

// Shift is how far something was moved.
export type Shift = { days: number; minutes: number };
export function shifted(item: Item, { days, minutes }: Shift): Item {
  if (item.start === undefined) return { ...item, from: addDays(item.from, days), to: addDays(item.to, days) };
  const start = `${item.from}T${clockWords(item.start)}`, length = daysBetween(item.from, item.to) * 24 * 60 + item.end! - item.start;
  const from = moveTime(start, days, minutes), to = moveTime(from, 0, length);
  const midnight = length > 0 && to.endsWith('T00:00');
  return { ...item, from: from.slice(0, 10), start: minutesOf(from.slice(11)), to: midnight ? addDays(to.slice(0, 10), -1) : to.slice(0, 10), end: midnight ? 24 * 60 : minutesOf(to.slice(11)) };
}

// EventFields is what a person writes about an event.
export type EventFields = Pick<CalendarEvent, 'title' | 'all_day' | 'start' | 'end' | 'time_zone' | 'repeat' | 'repeat_until' | 'repository' | 'place' | 'notes'>;
export const fieldsOf = ({ title, all_day, start, end, time_zone, repeat, repeat_until, repository, place, notes }: CalendarEvent): EventFields =>
  ({ title, all_day, start, end, ...(time_zone && { time_zone }), repeat, repeat_until, repository, place, notes });

// moveEvent moves an event's first start and end on its own clock.
export function moveEvent<T extends { all_day: boolean; start: string; end: string }>(event: T, { days, minutes }: Shift): T {
  const move = (time: string) => event.all_day ? addDays(time, days) : moveTime(time, days, minutes);
  return { ...event, start: move(event.start), end: move(event.end) };
}

// oneDay is a repeating event as it is on one of its days, as an event of its own.
export function oneDay(event: CalendarEvent, occurrence: string): EventFields {
  const days = daysBetween(event.start.slice(0, 10), occurrence);
  return { ...fieldsOf(moveEvent(event, { days, minutes: 0 })), repeat: '', repeat_until: '' };
}

// follow keeps an event as long as it was when its start changes.
export function follow(fields: EventFields, start: string): EventFields {
  const end = fields.all_day ? addDays(start, daysBetween(fields.start, fields.end)) : moveTime(start, 0, minutesBetween(fields.start, fields.end));
  return { ...fields, start, end };
}

// timeWords is when an item is, in as few words as it takes.
export function timeWords({ from, to, start, end }: Item) {
  if (start === undefined) return '';
  return end === start && from === to ? clockWords(start) : `${clockWords(start)} – ${clockWords(end!)}`;
}

const kindWords = { event: 'Event', ticket: 'Request', run: 'Scheduled' };
// spoken is an item's full name for someone who cannot see where it stands.
export function spoken(item: Item) {
  const days = item.from === item.to ? longDay(item.from) : `${longDay(item.from)} to ${longDay(item.to)}`;
  return [`${kindWords[item.kind]}: ${item.title}`, days, timeWords(item), item.kind === 'run' && item.count > 1 && `${item.count} times`].filter(Boolean).join(', ');
}

// Placed is an item's part in one week: its first column, how many days it takes, and its line.
export type Placed = { item: Item; column: number; days: number; lane: number; before: boolean; after: boolean };

// placeWeek puts items on lines so that none covers another, the longest first.
export function placeWeek(items: Item[], first: string): Placed[] {
  const last = addDays(first, 6), lanes: boolean[][] = [];
  return items.filter(({ from, to }) => from <= last && to >= first).map((item) => {
    const column = Math.max(0, daysBetween(first, item.from)), end = Math.min(6, daysBetween(first, item.to));
    return { item, column, days: end - column + 1, before: item.from < first, after: item.to > last };
  }).sort((a, b) => b.days - a.days || (a.item.start ?? -1) - (b.item.start ?? -1)).map((part) => {
    const columns = Array.from({ length: part.days }, (_, index) => part.column + index);
    let lane = 0;
    while (columns.some((column) => lanes[lane]?.[column])) lane++;
    lanes[lane] ??= [];
    for (const column of columns) lanes[lane][column] = true;
    return { ...part, lane };
  }).sort((a, b) => a.column - b.column || a.lane - b.lane);
}

// Slot is a timed item's place in one day of the week view: side is which of the sides that overlapping things share.
export type Slot = { item: Item; top: number; bottom: number; side: number; sides: number };

// shortest is how many minutes of height the smallest item takes, so that its words fit.
const shortest = 30;
export function placeDay(items: Item[], day: string): Slot[] {
  const slots = items.filter(({ from, to, start }) => start !== undefined && from <= day && to >= day).map((item) => {
    const top = Math.min(item.from < day ? 0 : item.start!, 24 * 60 - shortest);
    return { item, top, bottom: Math.max(top + shortest, item.to > day ? 24 * 60 : item.end!), side: 0, sides: 1 };
  }).sort((a, b) => a.top - b.top || b.bottom - a.bottom);
  let group: Slot[] = [], until = 0;
  const close = () => { const sides = Math.max(0, ...group.map(({ side }) => side)) + 1; for (const slot of group) slot.sides = sides; group = []; };
  for (const slot of slots) {
    if (slot.top >= until) close();
    const taken = new Set(group.filter(({ bottom }) => bottom > slot.top).map(({ side }) => side));
    while (taken.has(slot.side)) slot.side++;
    group.push(slot);
    until = Math.max(until, slot.bottom);
  }
  close();
  return slots;
}
