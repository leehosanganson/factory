import assert from 'node:assert/strict';
import { test } from 'node:test';
import { quietFor } from '../src/quiet-time.ts';

test('a quiet agent is timed in minutes, then hours, then days', () => {
  const now = Date.parse('2026-12-28T12:00:00Z');
  const words = (minutes: number) => quietFor(new Date(now - minutes * 60_000).toISOString(), now);
  assert.deepEqual([0, 4, 5, 119, 120, 179, 2879, 2880, 13507].map(words),
    ['', '', ' for 5 min', ' for 119 min', ' for 2 hours', ' for 2 hours', ' for 47 hours', ' for 2 days', ' for 9 days']);
});
