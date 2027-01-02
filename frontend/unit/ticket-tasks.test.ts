import { test } from 'node:test';
import assert from 'node:assert/strict';
import { moveTask, openWaits, taskActions, taskGroups, taskLine, type Task } from '../src/task-list.ts';

const person = { id: 'me', name: 'Sam', kind: 'person' as const };
const scout: Task = { id: 'a', text: 'Hotels', agent: 'scout', waits_for: [], open_waits: [], added_by: person, revision: 1, state: 'ready' };
const guide: Task = { ...scout, id: 'b', text: 'Food', agent: 'guide' };
const own: Task = { ...scout, agent: undefined, person, id: 'c', text: 'Pick', waits_for: ['a', 'b'], open_waits: ['a', 'b'], state: 'waiting' };
const running: Task = { ...guide, runs: [{ job_id: '1', state: 'running' }] };
const headings = (...tasks: Task[]) => taskGroups(tasks).map(g => g.heading);

test('independent agents take turns and open waits determine the heading', () => {
  assert.deepEqual(headings(scout, guide, own), ['First', 'Next', 'After both']);
  assert.deepEqual(headings(scout, running, own), ['Now', 'Next', 'After both']);
  // A task whose agent asks something is under way, not one that did not start.
  assert.deepEqual(headings({ ...scout, runs: [{ job_id: '1', state: 'needs_answer' }] }, guide, own), ['Now', 'Next', 'After both']);
  assert.deepEqual(headings({ ...scout, state: 'done' }, running, { ...own, open_waits: ['b'] }), ['', 'Now', 'After Food']);
});
test('task actions respect waits, history, ownership and closed or paired tickets', () => {
  const rows = [scout, running, own];
  const actions = (task: Task, edit = true, locked = false) => taskActions(task, rows, { edit, locked, me: 'me' });
  assert.deepEqual(actions(own), ['edit', 'when', 'up', 'skip', 'remove']);
  assert.deepEqual(actions(running), ['edit', 'when', 'up', 'down', 'complete', 'skip']);
  assert.ok(actions({ ...running, runs: [{ job_id: '1', state: 'failed' }] }).includes('retry'));
  assert.deepEqual(actions(scout, false), []);
  assert.deepEqual(actions(own, false), []);
  assert.deepEqual(actions({ ...own, open_waits: [], state: 'ready' }, false), ['complete']);
  assert.deepEqual(actions({ ...own, state: 'done', finished_by: person }, false), ['reopen']);
  assert.deepEqual(actions({ ...own, state: 'done' }, false), []);
  assert.deepEqual(actions(scout, true, true), []);
});

test('a task stays on one line, without the characters that the server refuses', () => {
  for (const code of [0, 10, 11, 12, 13, 0x85, 0x2028, 0x2029]) assert.equal(taskLine(`Find${String.fromCharCode(code)}hotels`), 'Find hotels', String(code));
  assert.equal(taskLine('One\r\n\u2028Two\tthree  four'), 'One Two\tthree  four');
});

// Keep the cases the same as those of TestPostgresTaskMoveWaits in internal/jobs/ticket_tasks_test.go.
test('a task that waits for all tasks above it still does after a move, and a choice stays', () => {
  const auto = 'a: | b: a | c: a b';
  for (const [name, before, from, to, want, keeps] of [
    ['last to the top', auto, 2, 0, 'c: | a: c | b: c a'],
    ['first to the bottom', auto, 0, 2, 'b: | c: b | a: b c'],
    ['a chosen No wait stays', 'a: | b: | c: a b', 1, 0, 'b: | a: b | c: b a'],
    ['a chosen wait stays', 'a: | b: a | c: a', 2, 0, 'c: a | a: | b: c a'],
    ['a circle through another task', 'a: | b: a | c: a b | d: b', 3, 0, 'd: b | a: | b: a | c: d a b'],
    ['a finished task keeps its waits', auto, 1, 0, 'b: | a: | c: b a', 'a'],
    ['nothing above changes', auto, 1, 1, auto],
  ] as [string, string, number, number, string, string?][]) {
    const tasks = before.split(' | ').map(line => { const [id, waits] = line.split(':'); return { id, waits_for: waits.split(' ').filter(Boolean) }; });
    const moved = moveTask(tasks, from, to, t => t.id === keeps);
    assert.equal(moved.map(t => [t.id + ':', ...t.waits_for].join(' ')).join(' | '), want, name);
  }
});

test('a skipped task passes on what it waited for', () => {
  const tasks = [{ id: 'a', waits_for: [], state: 'ready' }, { id: 'b', waits_for: ['a'], state: 'skipped' }, { id: 'c', waits_for: [], state: 'done' }] as unknown as Task[];
  assert.deepEqual(openWaits(tasks, { waits_for: ['b', 'c'] }), ['a']);
  assert.deepEqual(openWaits(tasks, { waits_for: ['c'] }), []);
});
