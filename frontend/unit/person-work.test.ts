import assert from 'node:assert/strict';
import test from 'node:test';
import { personWorking, requestStatus } from '../src/ticket-status.ts';

test('only a started ticket in Working represents a person at work', () => {
  const ticket = { status: 'todo', state: 'working', started_at: '2026-12-19T09:00:00Z' };
  assert.equal(personWorking(ticket), true);
  assert.equal(requestStatus(ticket).word, 'Working');
  assert.equal(personWorking({ ...ticket, state: 'done' }), false);
  assert.equal(personWorking({ ...ticket, state: 'todo' }), false);
  assert.equal(personWorking({ status: 'in_progress', state: 'working' }), false);
  assert.equal(personWorking({ status: 'todo' }), false);
});
