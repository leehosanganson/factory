import assert from 'node:assert/strict';
import { test } from 'node:test';
import { compareDue, dueDayWords, dueWords, matchesDueFilter, type DueFilter } from '../src/due-dates.ts';

// Wednesday 16 December 2026, one minute before midnight and one minute after it, on the reader's own clock.
const late = new Date(2026, 11, 16, 23, 59);
const early = new Date(2026, 11, 17, 0, 1);

test('a ticket is late only after its day has ended', () => {
  assert.deepEqual(dueWords('2026-12-16', false, late), { text: 'Due today', overdue: false });
  assert.deepEqual(dueWords('2026-12-16', false, early), { text: `Overdue · ${dueDayWords('2026-12-16')}`, overdue: true });
  assert.deepEqual(dueWords('2026-12-17', false, late), { text: `Due ${dueDayWords('2026-12-17')}`, overdue: false });
});

test('a finished ticket is never late, and a ticket without a date says nothing', () => {
  assert.equal(dueWords('2025-01-01', true, late)?.overdue, false);
  assert.equal(dueWords(undefined, false, late), null);
  assert.equal(dueWords('', false, late), null);
});

test('a due day keeps its number in every time zone', () => {
  const zone = process.env.TZ;
  try {
    for (process.env.TZ of ['Pacific/Kiritimati', 'Pacific/Pago_Pago', 'UTC']) {
      assert.match(dueDayWords('2027-03-01', true), /\b0?1\b/, process.env.TZ);
      assert.match(dueDayWords('2027-03-01', true), /2027/, process.env.TZ);
    }
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test('the filter for the next 7 days holds today and the seventh day, and nothing that is late', () => {
  const kept = (filter: DueFilter, done = false) => ['2026-12-15', '2026-12-16', '2026-12-23', '2026-12-24', undefined].filter((due) => matchesDueFilter(due, done, filter, late));
  assert.deepEqual(kept('week'), ['2026-12-16', '2026-12-23']);
  assert.deepEqual(kept('overdue'), ['2026-12-15']);
  assert.deepEqual(kept('overdue', true), []);
  assert.deepEqual(kept('none'), [undefined]);
  assert.equal(kept('any').length, 5);
});

test('the soonest date comes first and tickets without a date last, in the order they had', () => {
  const rows = [{ id: 'none' }, { id: 'new year', due: '2027-01-01' }, { id: 'none too' }, { id: 'december', due: '2026-12-31' }, { id: 'also december', due: '2026-12-31' }];
  assert.deepEqual(rows.sort((a, b) => compareDue(a.due, b.due)).map(({ id }) => id), ['december', 'also december', 'new year', 'none', 'none too']);
});
