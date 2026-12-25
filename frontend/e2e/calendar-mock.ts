import type { Page } from '@playwright/test';
import { addDays, daysBetween } from '../src/calendar-days.js';
import type { CalendarEvent, Occurrence } from '../src/calendar-event.js';
import { todoRow, type Row } from './tickets-mock.js';

// A calendar server on Playwright routes, for one time zone: UTC, which is the browser's own in these specs.
export const zone = 'UTC';
const base = { revision: 1, all_day: false, time_zone: zone, repeat: '' as const, repeat_until: '', repository: '', place: '', notes: '', created_by: { id: 'alice', name: 'Alice Ray' }, can_edit: true };
export const event = (id: string, title: string, start: string, end: string, more: Partial<CalendarEvent> = {}): CalendarEvent => {
  const all_day = !start.includes('T');
  return { ...base, ...(all_day && { time_zone: undefined }), id, title, all_day, start, end, ...more };
};
export const ticket = (id: string, task: string, start_date: string | undefined, due_date: string | undefined, more: Partial<Row> = {}) => todoRow(id, task, { start_date, due_date, ...more });
export type Run = { schedule_id: string; title: string; repository: string; assignee: { kind: 'agent' | 'person'; agent?: string; owner?: string }; at: string[]; more: boolean };

const steps: Record<string, number> = { day: 1, week: 7, month: 0, year: 0 };
function occurrences(event: CalendarEvent, from: string, to: string, skipped: Set<string>): Occurrence[] {
  const first = event.start.slice(0, 10), length = daysBetween(first, event.end.slice(0, 10)), found: Occurrence[] = [];
  const step = steps[event.repeat] ?? 0;
  for (let day = first; day < to; day = addDays(day, step)) {
    const last = addDays(day, length);
    if (last >= from && !(event.repeat_until && day > event.repeat_until) && !skipped.has(`${event.id}/${day}`)) {
      found.push(event.all_day ? { event, occurrence: day, start: day, end: last }
        : { event, occurrence: day, start_at: `${day}${event.start.slice(10)}:00Z`, end_at: `${last}${event.end.slice(10)}:00Z` });
    }
    if (!step) break;
  }
  return found;
}

export type CalendarState = {
  events: CalendarEvent[]; tickets: Row[]; runs: Run[]; truncated: boolean; fail: boolean;
  // skipped holds the days that a series leaves out, as "id/day". writes records each change as it arrived; refuse
  // answers the next one with a conflict, or not at all.
  skipped: Set<string>;
  writes: { method: string; path: string; body: Record<string, unknown> | null; key?: string }[]; refuse?: 'conflict' | 'abort'; reads: string[];
};

export async function mockCalendar(page: Page, start: Partial<CalendarState> = {}): Promise<CalendarState> {
  const state: CalendarState = { events: [], tickets: [], runs: [], truncated: false, fail: false, skipped: new Set(), writes: [], reads: [], ...start };
  const { skipped } = state;
  let made = 0;
  await page.route('**/ui/api/v1/calendar?**', (route) => {
    const query = new URL(route.request().url()).searchParams, from = query.get('from')!, to = query.get('to')!;
    state.reads.push(`${from}/${to}`);
    if (state.fail) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    const days = (row: Row) => [row.start_date ?? row.due_date!, row.due_date ?? row.start_date!];
    return route.fulfill({ json: {
      events: state.events.flatMap((one) => occurrences(one, from, to, skipped)),
      tickets: state.tickets.filter((row) => (row.start_date || row.due_date) && days(row)[0] < to && days(row)[1] >= from),
      runs: state.runs.map((run) => ({ ...run, at: run.at.filter((at) => at.slice(0, 10) >= from && at.slice(0, 10) < to) })).filter((run) => run.at.length),
      truncated: state.truncated,
    } });
  });
  await page.route(/\/ui\/api\/v1\/events(\/|\?|$)/, async (route) => {
    const request = route.request(), url = new URL(request.url()), [id, , occurrence] = url.pathname.split('/').slice(5);
    const at = state.events.findIndex((one) => one.id === id), found = state.events[at];
    const missing = () => route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    if (request.method() === 'GET') return found ? route.fulfill({ json: found }) : missing();
    const body = request.method() === 'DELETE' ? null : request.postDataJSON() as Record<string, unknown>;
    state.writes.push({ method: request.method(), path: url.pathname.slice('/ui/api/v1'.length) + url.search, body, key: request.headers()['idempotency-key'] });
    if (state.refuse === 'abort') { state.refuse = undefined; return route.abort('failed'); }
    if (request.method() !== 'POST' && (!found || (occurrence && skipped.has(`${id}/${occurrence}`)))) return missing();
    if (state.refuse === 'conflict') { state.refuse = undefined; return route.fulfill({ status: 409, json: { error: { code: 'conflict', message: 'The event changed.' } } }); }
    if (request.method() === 'POST' || (occurrence && body)) {
      const { revision: _revision, ...fields } = body!;
      const next = { ...base, ...fields, id: `event-new-${++made}`, revision: 1 } as CalendarEvent;
      if (occurrence) skipped.add(`${id}/${occurrence}`);
      state.events.push(next);
      return route.fulfill({ status: occurrence ? 200 : 201, json: next });
    }
    if (request.method() === 'DELETE') {
      if (occurrence) skipped.add(`${id}/${occurrence}`); else state.events.splice(at, 1);
      return route.fulfill({ status: 204 });
    }
    state.events[at] = { ...found, ...body, revision: found.revision + 1 } as CalendarEvent;
    return route.fulfill({ json: state.events[at] });
  });
  await page.route('**/ui/api/v1/threads/*/due-date', (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]), body = route.request().postDataJSON() as Record<string, string | null>;
    state.writes.push({ method: 'PUT', path: `/threads/${id}/due-date`, body });
    const dates = { start_date: body.start_date ?? undefined, due_date: body.due_date ?? undefined };
    Object.assign(state.tickets.find((row) => row.id === id)!, dates);
    return route.fulfill({ json: { id, ...dates } });
  });
  return state;
}
