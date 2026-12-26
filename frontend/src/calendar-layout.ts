import type { CalendarEvent } from './calendar-event.js';
import { addDays, clockWords, daysBetween, minutesBetween, minutesOf, moveTime, shortMonth } from './calendar-days.js';

// Span is when a thing on the calendar is. from and to are its first and last day. start and end are minutes of those
// days; a thing without them takes whole days.
export type Span = { key: string; from: string; to: string; start?: number; end?: number };

// wholeDays is true for what stands above the hours of a week: it has no time, or lasts a day or more.
export const wholeDays = ({ from, to, start, end }: Span) => start === undefined || daysBetween(from, to) * 24 * 60 + end! - start >= 24 * 60;

// Shift is how far something was moved.
export type Shift = { days: number; minutes: number; resize?: boolean };
export function shifted<T extends Span>(item: T, { days, minutes, resize }: Shift): T {
  const first = resize ? 0 : days;
  if (item.start === undefined) return { ...item, from: addDays(item.from, first), to: addDays(item.to, days) };
  const start = `${item.from}T${clockWords(item.start)}`;
  const length = daysBetween(item.from, item.to) * 24 * 60 + item.end! - item.start;
  const from = resize ? start : moveTime(start, days, minutes), to = moveTime(start, days, minutes + length);
  const midnight = length > 0 && to.endsWith('T00:00');
  return { ...item, from: from.slice(0, 10), start: minutesOf(from.slice(11)), to: midnight ? addDays(to.slice(0, 10), -1) : to.slice(0, 10), end: midnight ? 24 * 60 : minutesOf(to.slice(11)) };
}

// EventFields is what a person writes about an event.
export type EventFields = Pick<CalendarEvent, 'title' | 'all_day' | 'start' | 'end' | 'time_zone' | 'repeat' | 'repeat_until' | 'repository' | 'place' | 'notes'>;
export const fieldsOf = ({ title, all_day, start, end, time_zone, repeat, repeat_until, repository, place, notes }: CalendarEvent): EventFields =>
  ({ title, all_day, start, end, ...(time_zone && { time_zone }), repeat, repeat_until, repository, place, notes });

// moveEvent moves an event's first start and end on its own clock.
export function moveEvent<T extends { all_day: boolean; start: string; end: string }>(event: T, { days, minutes, resize }: Shift): T {
  const move = (time: string) => event.all_day ? addDays(time, days) : moveTime(time, days, minutes);
  return { ...event, start: resize ? event.start : move(event.start), end: move(event.end) };
}

// oneDay is a repeating event as it is on one of its days, as an event of its own.
export function oneDay(event: CalendarEvent, occurrence: string): EventFields {
  const days = daysBetween(event.start.slice(0, 10), occurrence);
  return { ...fieldsOf(moveEvent(event, { days, minutes: 0 })), repeat: '', repeat_until: '' };
}

const time = /^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2})?$/;
// complete is false while one of the fields for a day or a time is being typed.
export const complete = ({ start, end }: Pick<EventFields, 'start' | 'end'>) => time.test(start) && time.test(end) && start.length === end.length;

// rebase carries what a person changed in a form over to an event that is no longer what the form opened with. Fields
// that were not touched are the event's own. The times are one thing, and so is the repeating.
const together: (keyof EventFields)[][] = [['title'], ['all_day', 'start', 'end', 'time_zone'], ['repeat', 'repeat_until'], ['repository'], ['place'], ['notes']];
export function rebase(opened: EventFields, written: EventFields, now: EventFields): EventFields {
  return Object.assign({ ...now }, ...together.filter((names) => names.some((name) => opened[name] !== written[name]))
    .map((names) => Object.fromEntries(names.map((name) => [name, written[name]]))));
}

// otherDays turns what was written about one day of a repeating event into the same change of all its days, or back.
export function otherDays(opened: EventFields, written: EventFields, now: EventFields): EventFields {
  const times = complete(written) ? moveEvent(written, { days: daysBetween(opened.start.slice(0, 10), now.start.slice(0, 10)), minutes: 0 }) : now;
  return { ...written, all_day: times.all_day, start: times.start, end: times.end, time_zone: times.time_zone, repeat: now.repeat, repeat_until: now.repeat_until };
}

// Clock is what an event loses while it takes whole days: its times, and that it ended with a day.
export type Clock = { start: string; end: string; midnight: boolean; time_zone: string };
export function withoutClock(fields: EventFields): [EventFields, Clock] {
  const [from, start] = fields.start.split('T'), [to, end] = fields.end.split('T'), midnight = end === '00:00' && to > from;
  return [{ ...fields, all_day: true, start: from, end: midnight ? addDays(to, -1) : to, time_zone: undefined }, { start, end, midnight, time_zone: fields.time_zone! }];
}
export const withClock = (fields: EventFields, { start, end, midnight, time_zone }: Clock): EventFields =>
  ({ ...fields, all_day: false, start: `${fields.start}T${start}`, end: `${midnight ? addDays(fields.end, 1) : fields.end}T${end}`, time_zone });

// follow keeps an event as long as it was when its start changes.
export function follow(fields: EventFields, start: string): EventFields {
  const end = fields.all_day ? addDays(start, daysBetween(fields.start, fields.end)) : moveTime(start, 0, minutesBetween(fields.start, fields.end));
  return { ...fields, start, end };
}

// timeWords is when an item is, in as few words as it takes.
export function timeWords({ from, to, start, end }: Span) {
  if (start === undefined) return '';
  return end === start && from === to ? clockWords(start) : `${clockWords(start)} – ${clockWords(end!)}`;
}

// startOn is the minute at which something begins on a day, for a thing that has a time there.
const startOn = ({ from, start }: Span, day: string) => from === day ? start : undefined;

// whenOn says when a thing is on one of its days: a thing that began before says when it ends.
export function whenOn(item: Span & { kind: 'event' | 'ticket' | 'run'; count?: number; thread?: { due_date?: string } }, day: string) {
  const { from, to, start, end } = item;
  if (item.kind === 'run' && item.count! > 1) return `${item.count}×`;
  if (start !== undefined) return from === day ? clockWords(start) : to === day && end! < 24 * 60 ? `until ${clockWords(end!)}` : 'All day';
  if (item.kind === 'ticket' && !item.thread?.due_date) return 'Starts';
  if (to > day) return `to ${Number(to.slice(8))} ${shortMonth(to)}`;
  return item.kind === 'ticket' ? 'Due' : 'All day';
}
// onDay is what a day holds: what takes the whole day or began before it, then the rest by the clock.
export const onDay = <T extends Span>(items: T[], day: string) => items.filter(({ from, to }) => from <= day && to >= day)
  .sort((a, b) => (startOn(a, day) ?? -1) - (startOn(b, day) ?? -1));

// Placed is an item's part in one week: its first column, how many days it takes, and its line.
export type Placed<T extends Span = Span> = { item: T; column: number; days: number; lane: number; before: boolean; after: boolean };

// placeWeek puts items on lines so that none covers another, the longest first. The one with the key top comes before all.
export function placeWeek<T extends Span>(items: T[], first: string, top?: string): Placed<T>[] {
  const last = addDays(first, 6), lanes: boolean[][] = [];
  return items.filter(({ from, to }) => from <= last && to >= first).map((item) => {
    const column = Math.max(0, daysBetween(first, item.from)), end = Math.min(6, daysBetween(first, item.to));
    return { item, column, days: end - column + 1, before: item.from < first, after: item.to > last };
  }).sort((a, b) => Number(b.item.key === top) - Number(a.item.key === top) || b.days - a.days || (a.item.start ?? -1) - (b.item.start ?? -1)).map((part) => {
    const columns = Array.from({ length: part.days }, (_, index) => part.column + index);
    let lane = 0;
    while (columns.some((column) => lanes[lane]?.[column])) lane++;
    lanes[lane] ??= [];
    for (const column of columns) lanes[lane][column] = true;
    return { ...part, lane };
  }).sort((a, b) => a.column - b.column || a.lane - b.lane);
}

// fitWeek leaves out what has no room when a day shows only so many lines. The last line of a crowded day says how many
// are missing, and a thing that would cross such a day there is left out on all its days and counted on each. The one
// with the key keep always stays.
export function fitWeek<T extends Span>(parts: Placed<T>[], lanes: number, keep?: string): { shown: Placed<T>[]; hidden: number[] } {
  const holds = (part: Placed<T>, column: number) => part.column <= column && part.column + part.days > column;
  const crowded = Array.from({ length: 7 }, (_, column) => parts.some((part) => part.lane >= lanes && holds(part, column)));
  const fits = (part: Placed<T>) => part.item.key === keep || part.lane < lanes - 1 || (part.lane < lanes && !crowded.some((full, column) => full && holds(part, column)));
  return { shown: parts.filter(fits), hidden: crowded.map((_, column) => parts.filter((part) => !fits(part) && holds(part, column)).length) };
}

// Slot is a timed item's place in one day of the week view: side is which of the sides that overlapping things share.
export type Slot<T extends Span = Span> = { item: T; top: number; bottom: number; side: number; sides: number };

// shortest is how many minutes of height the smallest item takes, so that its words fit.
const shortest = 30;
export function placeDay<T extends Span>(items: T[], day: string): Slot<T>[] {
  const slots = items.filter(({ from, to, start }) => start !== undefined && from <= day && to >= day).map((item) => {
    const top = Math.min(item.from < day ? 0 : item.start!, 24 * 60 - shortest);
    return { item, top, bottom: Math.max(top + shortest, item.to > day ? 24 * 60 : item.end!), side: 0, sides: 1 };
  }).sort((a, b) => a.top - b.top || b.bottom - a.bottom);
  let group: Slot<T>[] = [], until = 0;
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
