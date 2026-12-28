import { test } from 'node:test';
import { expect } from '@playwright/test';
import { fitWeek, follow, moveEvent, oneDay, placeDay, placeWeek, rebase, shifted, whenOn, wholeDays, withClock, withoutClock, type EventFields, type Span } from '../src/calendar-layout.ts';
import type { CalendarEvent } from '../src/calendar-event.ts';

// Monday 14 December 2026.
const monday = '2026-12-14';
const day = (number: number) => `2026-12-${number}`;
const bar = (key: string, from: number, to = from): Span => ({ key, from: day(from), to: day(to) });
const fields = (start: string, end: string, more: Partial<EventFields> = {}): EventFields => ({ title: 'Lunch', all_day: !start.includes('T'), start, end, repeat: '', repeat_until: '', repository: '', place: '', notes: '', time_zone: start.includes('T') ? 'Europe/London' : undefined, ...more });

test('a crowded day counts every thing it does not show, on each of its days', () => {
  const parts = placeWeek([bar('long', 14, 18), bar('a', 16), bar('b', 16), bar('pair', 16, 17), bar('c', 18)], monday);
  // Three lines: Wednesday needs four, so its last line is the count.
  const { shown, hidden } = fitWeek(parts, 3);
  expect(shown.map(({ item }) => item.key).sort()).toEqual(['c', 'long', 'pair']);
  expect(hidden).toEqual([0, 0, 2, 0, 0, 0, 0]);
  // A bar on the line of the count is left out on its other days too.
  const pairs = fitWeek(placeWeek([bar('long', 14, 18), bar('pair', 16, 17), bar('a', 16)], monday), 2);
  expect(pairs.shown.map(({ item }) => item.key)).toEqual(['long']);
  expect(pairs.hidden).toEqual([0, 0, 2, 1, 0, 0, 0]);
  expect(fitWeek(placeWeek([bar('a', 16), bar('b', 16)], monday), 2).hidden).toEqual([0, 0, 0, 0, 0, 0, 0]);
});

test('the thing that is carried stays, even where a day has one line', () => {
  const parts = placeWeek([bar('long', 14, 18), bar('mine', 16)], monday, 'mine');
  expect(fitWeek(parts, 1).shown).toHaveLength(0);
  const { shown, hidden } = fitWeek(parts, 1, 'mine');
  expect(shown.map(({ item }) => item.key)).toEqual(['mine']);
  expect(hidden).toEqual([1, 1, 1, 1, 1, 0, 0]);
});

test('a bar that began before the week or ends after it is cut there', () => {
  const [part] = placeWeek([{ key: 'trip', from: '2026-12-11', to: '2026-12-22' }], monday);
  expect(part).toMatchObject({ column: 0, days: 7, before: true, after: true });
});

test('a thing says when it is on each of its days', () => {
  const night = { key: 'night', kind: 'event' as const, from: day(16), to: day(18), start: 22 * 60, end: 90 };
  expect([16, 17, 18].map((one) => whenOn(night, day(one)))).toEqual(['22:00', 'All day', 'until 01:30']);
  expect(whenOn({ ...night, to: day(17), end: 24 * 60 }, day(17))).toBe('All day');
  const request = { ...bar('menu', 15, 17), kind: 'ticket' as const, thread: { due_date: day(17) } };
  expect([15, 17].map((one) => whenOn(request, day(one)))).toEqual(['to 17 Dec', 'Due']);
  expect(whenOn({ ...bar('begin', 15), kind: 'ticket', thread: {} }, day(15))).toBe('Starts');
  expect(whenOn({ ...bar('often', 15), kind: 'run', count: 24 }, day(15))).toBe('24×');
});

test('a thing keeps its length when it moves over midnight, a leap day or the change to summer time', () => {
  const late = { key: 'late', from: day(16), to: day(16), start: 22 * 60, end: 23 * 60 };
  expect(shifted(late, { days: 0, minutes: 60 })).toMatchObject({ from: day(16), to: day(16), start: 23 * 60, end: 24 * 60 });
  expect(shifted(late, { days: 0, minutes: 90 })).toMatchObject({ from: day(16), to: day(17), start: 23 * 60 + 30, end: 30 });
  expect(shifted(late, { days: 0, minutes: 150 })).toMatchObject({ from: day(17), to: day(17), start: 30, end: 90 });
  expect(moveEvent(fields('2028-02-28', '2028-02-29'), { days: 1, minutes: 0 })).toMatchObject({ start: '2028-02-29', end: '2028-03-01' });
  // The clocks of London go forward on 28 March 2027. The event keeps the time on the clock.
  expect(moveEvent(fields('2027-03-27T09:00', '2027-03-27T10:00'), { days: 1, minutes: 0 })).toMatchObject({ start: '2027-03-28T09:00', end: '2027-03-28T10:00' });
  expect(follow(fields('2026-12-16T22:00', '2026-12-17T01:00'), '2026-12-31T23:00').end).toBe('2027-01-01T02:00');
});

test('one day of a series is an event of its own', () => {
  const series: CalendarEvent = { ...fields('2026-12-14T23:30', '2026-12-15T00:30', { repeat: 'weekday', repeat_until: '2027-02-01' }), id: 'standup', revision: 1, created_by: { id: 'alice', name: 'Alice Ray' }, can_edit: true };
  expect(oneDay(series, '2026-12-31')).toMatchObject({ start: '2026-12-31T23:30', end: '2027-01-01T00:30', repeat: '', repeat_until: '' });
});

test('whole days give the hours back, and an event that ends at midnight takes one day', () => {
  const evening = fields('2026-12-16T22:00', '2026-12-17T00:00'), [without, clock] = withoutClock(evening);
  expect(without).toMatchObject({ all_day: true, start: '2026-12-16', end: '2026-12-16', time_zone: undefined });
  expect(withClock(without, clock)).toEqual(evening);
});

test('what a person changed stays when somebody else changed the rest', () => {
  const opened = fields('2026-12-16T12:00', '2026-12-16T13:00', { place: 'Room 2' });
  const theirs = { ...opened, title: 'Team lunch', place: 'Room 5', repeat: 'week' as const };
  expect(rebase(opened, opened, theirs)).toEqual(theirs);
  // A start and its end belong together.
  expect(rebase(opened, { ...opened, end: '2026-12-16T14:00' }, { ...theirs, start: '2026-12-16T15:00', end: '2026-12-16T16:00' }))
    .toEqual({ ...theirs, end: '2026-12-16T14:00' });
});

test('things at the same hour share the day, and a night stands on both its days', () => {
  const timed = (key: string, start: number, end: number, to = 16): Span => ({ key, from: day(16), to: day(to), start: start * 60, end: end * 60 });
  const slots = placeDay([timed('a', 9, 11), timed('b', 10, 12), timed('c', 11, 13), timed('d', 14, 15)], day(16));
  expect(slots.map(({ item, side, sides }) => [item.key, side, sides])).toEqual([['a', 0, 2], ['b', 1, 2], ['c', 0, 2], ['d', 0, 1]]);
  const night = timed('night', 22, 2, 17);
  expect(wholeDays(night)).toBe(false);
  expect(placeDay([night], day(16))[0]).toMatchObject({ top: 22 * 60, bottom: 24 * 60 });
  expect(placeDay([night], day(17))[0]).toMatchObject({ top: 0, bottom: 2 * 60 });
  expect(wholeDays(timed('long', 9, 9, 17))).toBe(true);
});
