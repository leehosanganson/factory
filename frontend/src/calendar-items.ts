import type { Occurrence } from './calendar-event';
import type { ScheduleAssignee } from './schedule-sheet';
import { threadLabel, type Thread } from './thread-card';
import { addDays, daysBetween, localDay, localMinutes, longDay } from './calendar-days';
import { timeWords, type Span } from './calendar-layout';

export type Runs = { schedule_id: string; title: string; repository: string; assignee: ScheduleAssignee; at: string[]; more: boolean };
export type CalendarAnswer = { events: Occurrence[]; tickets: Thread[]; runs: Runs[]; truncated: boolean };

// Item is one thing on the calendar.
export type Item = Span & { title: string; repository: string } & (
  { kind: 'event'; shown: Occurrence } | { kind: 'ticket'; thread: Thread } | { kind: 'run'; runs: Runs; count: number });

// eventKey names an event on the page. An event that does not repeat keeps its name on another day.
export const eventKey = ({ event, occurrence }: Occurrence) => event.repeat ? `event:${event.id}:${occurrence}` : `event:${event.id}`;

// A schedule that runs more often than this in a day is one line for the whole day.
const busyRuns = 3;

export function itemsOf({ events, tickets, runs }: CalendarAnswer): Item[] {
  const items: Item[] = [];
  for (const shown of events) {
    const { event } = shown, base = { kind: 'event' as const, key: eventKey(shown), title: event.title, repository: event.repository, shown };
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

const kindWords = { event: 'Event', ticket: 'Request', run: 'Scheduled' };
// spoken is an item's full name for someone who cannot see where it stands.
export function spoken(item: Item) {
  const days = item.from === item.to ? longDay(item.from) : `${longDay(item.from)} to ${longDay(item.to)}`;
  return [`${kindWords[item.kind]}: ${item.title}`, days, timeWords(item), item.kind === 'run' && item.count > 1 && `${item.count} times`].filter(Boolean).join(', ');
}
