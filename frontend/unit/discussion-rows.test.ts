import assert from 'node:assert/strict';
import { suite, test } from 'node:test';
import { discussionRows, earlierRows, filterRows, rowKey, type Entry, type Run } from '../src/discussion-rows.ts';

const at = (minute: number) => new Date(Date.UTC(2026, 0, 1, 9, minute)).toISOString();
const entry = (id: string, minute: number, more: Partial<Entry> = {}): Entry =>
  ({ id, kind: 'comment', author: 'alice', author_kind: 'person', body: id, created_at: at(minute), ...more });
const run = (id: string, minute: number, more: Partial<Run> = {}): Run => ({ id, updated_at: at(minute), ...more });
const comments = (count: number, from = 0) => Array.from({ length: count }, (_, i) => entry('c' + (from + i), from + i));
const keys = (rows: (Entry | Run)[]) => rows.map(rowKey);
const build = (entries: Entry[], runs: Run[], more: { request?: Entry; answering?: boolean; readOnly?: boolean; actionable?: Run } = {}) =>
  discussionRows({ entries, runs, answering: false, readOnly: false, ...more });
// folded builds the rows and counts the earlier ones, the way the screen does.
const folded = (entries: Entry[], runs: Run[], more: { readOnly?: boolean; actionable?: Run; boundary?: string } = {}) => {
  const { rows, placed } = build(entries, runs, more);
  return earlierRows(rows, { placed, readOnly: false, ...more });
};

suite('rows', () => {
  test('the description is not repeated in the discussion', () => {
    const request = entry('r', 0, { kind: 'request' });
    assert.deepEqual(keys(build([request, entry('a', 1)], [], { request }).rows), ['entry:a']);
  });

  test('a run stands once, where its first reply or question is', () => {
    const j = run('j', 9, { reply: 'Done' });
    const entries = [entry('a', 1), entry('q', 2, { kind: 'question', job_id: 'j' }), entry('b', 3), entry('r', 4, { kind: 'result', job_id: 'j' })];
    assert.deepEqual(keys(build(entries, [j]).rows), ['entry:a', 'job:j', 'entry:b']);
  });

  test('a run without a reply yet stands by its time', () => {
    assert.deepEqual(keys(build([entry('a', 1), entry('b', 5)], [run('j', 3)]).rows), ['entry:a', 'job:j', 'entry:b']);
    assert.deepEqual(keys(build([entry('a', 1)], [run('j', 3)]).rows), ['entry:a', 'job:j']);
  });

  test('an older run with nothing to say is left out, unless it can be acted on or the page is read only', () => {
    const old = run('old', 1), now = run('now', 5);
    assert.deepEqual(keys(build([], [old, now]).rows), ['job:now']);
    assert.deepEqual(keys(build([], [old, now], { actionable: old }).rows), ['job:old', 'job:now']);
    assert.deepEqual(keys(build([], [old, now], { readOnly: true }).rows), ['job:old', 'job:now']);
  });

  test('file and refusal results count toward the four messages kept open', () => {
    const runs = [run('file', 5), run('refused', 6), run('new', 7, { reply: 'Done' })];
    const assets = [{ kind: 'file', job_id: 'file' }, { kind: 'refusal', job_id: 'refused' }];
    const { rows, placed } = discussionRows({ entries: comments(5), runs, assets, answering: false, readOnly: false });
    const earlier = earlierRows(rows, { placed, readOnly: false });
    assert.deepEqual(keys(rows.slice(earlier)), ['entry:c4', 'job:file', 'job:refused', 'job:new']);
  });

  test('a run that waits for an answer is not in the list', () => {
    const j = run('j', 2, { awaiting_answer: { question: 'Which?' } });
    assert.deepEqual(keys(build([entry('q', 2, { kind: 'question', job_id: 'j' }), entry('a', 3)], [j], { answering: true }).rows), ['entry:a']);
  });

  test('a comment and a run with the same id have their own keys', () => {
    assert.notEqual(rowKey(entry('x', 1)), rowKey(run('x', 1)));
  });
});

suite('filter', () => {
  const rows = [entry('a', 1), entry('s', 2, { kind: 'status' }), run('j', 3, { reply: 'Done' })];

  test('each filter keeps its own rows, and only All shows events', () => {
    assert.deepEqual(keys(filterRows(rows, 'All').history), ['entry:a', 'entry:s', 'job:j']);
    assert.deepEqual(keys(filterRows(rows, 'Comments').history), ['entry:a']);
    assert.deepEqual(keys(filterRows(rows, 'Results').history), ['job:j']);
  });

  test('with one kind of message there is nothing to choose', () => {
    const only = filterRows(rows.slice(0, 2), 'Results');
    assert.equal(only.mixed, false);
    assert.equal(only.filter, 'All');
    assert.equal(only.messages, 1);
    assert.deepEqual(keys(only.history), ['entry:a', 'entry:s']);
  });
});

suite('fold', () => {
  test('the last four messages stay open, and fewer than three rows are not worth folding', () => {
    for (const [count, earlier] of [[0, 0], [3, 0], [4, 0], [6, 0], [7, 3], [12, 8]]) assert.equal(folded(comments(count), []), earlier, `${count} comments`);
  });

  test('events fold with the messages but do not count as one', () => {
    const events = [8, 9, 10].map(i => entry('s' + i, i, { kind: 'status' }));
    assert.equal(folded([...comments(8), ...events], []), 4);
  });

  test('a run that works now does not push a message away', () => {
    assert.equal(folded(comments(7), [run('j', 20)]), 3);
    assert.equal(folded(comments(7), [run('j', 20, { reply: 'Done' })]), 4);
  });

  test('a run that can be acted on stays open with all that follows it', () => {
    const j = run('j', 3);
    assert.equal(folded(comments(12, 4), [j], { actionable: j }), 0);
    assert.equal(folded([...comments(3), ...comments(12, 4)], [j], { actionable: j }), 3);
    assert.equal(folded(comments(12), [run('late', 30)], { actionable: run('elsewhere', 1) }), 8);
  });

  test('on a read only page an older run does not hold the discussion open', () => {
    assert.equal(folded(comments(12, 4), [run('j', 3)], { readOnly: true }), 9);
  });

  test('new messages do not fold the row being read', () => {
    assert.equal(folded(comments(12), [], { boundary: 'entry:c5' }), 5);
    assert.equal(folded(comments(12), [], { boundary: 'entry:c1' }), 0);
    assert.equal(folded(comments(12), [], { boundary: 'entry:gone' }), 8);
  });
});
