import assert from 'node:assert/strict';
import { suite, test } from 'node:test';
import { cardMove, comparePosition, gapsFor, laneOrder, threadLane, type Ticket } from '../src/board-order.ts';

const ticket = (id: string, more: Partial<Ticket> = {}): Ticket => ({ id, status: 'todo', ...more });
const ids = (rows: Ticket[]) => rows.map(({ id }) => id);

suite('the lane of a ticket', () => {
  const lanes: [string, Partial<Ticket>, string][] = [
    ['nobody started it', { status: 'todo' }, 'todo'],
    ['it waits for a computer', { status: 'in_progress', queued: true }, 'work'],
    ['an agent works', { status: 'in_progress' }, 'work'],
    ['the agent asked something', { status: 'needs_answer' }, 'attention'],
    ['the run was cut off', { status: 'need_attention' }, 'attention'],
    ['the result can be read', { status: 'done' }, 'finished'],
    ['the run failed', { status: 'done', outcome: 'failed' }, 'failed'],
    ['somebody stopped it', { status: 'done', outcome: 'stopped' }, 'stopped'],
    ['it is being stopped', { status: 'in_progress', stopping: true }, 'stopped'],
    ['it was approved', { status: 'done', completed_at: '2026-12-16T09:00:00Z' }, 'done'],
    ['it was closed after a failed run', { status: 'done', outcome: 'failed', completed_at: '2026-12-16T09:00:00Z' }, 'done'],
    ["the server's own state wins", { status: 'in_progress', state: 'review' }, 'finished'],
    ['this app does not know the state', { status: 'done', state: 'something new' }, 'finished'],
    ['this app does not know the status', { status: 'something new' }, 'work'],
    ['a refused push waits for a person', { status: 'done', state: 'review', delivery: { state: 'refused' } as Ticket['delivery'] }, 'attention'],
    ['a push is on its way', { status: 'done', state: 'review', delivery: { state: 'sending' } as Ticket['delivery'] }, 'work'],
  ];
  for (const [what, more, lane] of lanes) test(what, () => assert.equal(threadLane(ticket('a', more)), lane));

  test("someone else's failed run asks nothing of the reader", () => {
    assert.equal(threadLane(ticket('a', { status: 'done', outcome: 'failed', mine: false })), 'done');
  });
});

suite('the order of a lane', () => {
  const rows = [
    ticket('low', { priority: 'low', due_date: '2026-12-20', position: 1 }),
    ticket('plain', { position: 4 }),
    ticket('urgent', { priority: 'urgent', due_date: '2026-12-31', position: 2 }),
    ticket('high', { priority: 'high', due_date: '2026-12-20', position: 3 }),
    ticket('working', { status: 'in_progress', position: 9 }),
  ];

  test('cards stand where a person put them, or by the chosen order', () => {
    assert.deepEqual(ids(laneOrder(rows, 'todo', 'newest', true)), ['plain', 'high', 'urgent', 'low']);
    assert.deepEqual(ids(laneOrder(rows, 'todo', 'priority', true)), ['urgent', 'high', 'low', 'plain']);
    assert.deepEqual(ids(laneOrder(rows, 'todo', 'due', true)), ['high', 'low', 'urgent', 'plain'], 'the same day keeps the place');
  });

  test('the rows of a list without places keep the order of the server', () => {
    assert.deepEqual(ids(laneOrder(rows, 'todo', 'newest', false)), ['low', 'plain', 'urgent', 'high']);
  });

  test('a ticket that was just made has no place yet and stands on top', () => {
    assert.deepEqual(ids(laneOrder([...rows, ticket('new')], 'todo', 'newest', true))[0], 'new');
    assert.equal(comparePosition(undefined, undefined), 0);
    assert.equal(comparePosition(0, undefined), 1, 'place 0 is a place');
  });

  test("the reader's own questions stay above everything in Needs you", () => {
    const waiting = [
      ticket('cut off', { status: 'need_attention', priority: 'urgent', position: 9 }),
      ticket('not mine', { status: 'needs_answer', mine: false, position: 8 }),
      ticket('question', { status: 'needs_answer', priority: 'low', position: 1 }),
    ];
    assert.deepEqual(ids(laneOrder(waiting, 'attention', 'newest', true)), ['question', 'cut off', 'not mine']);
    assert.deepEqual(ids(laneOrder(waiting, 'attention', 'priority', true)), ['question', 'cut off', 'not mine']);
  });

  test('an empty lane is empty', () => assert.deepEqual(laneOrder(rows, 'failed', 'newest', true), []));
});

suite('moving a card', () => {
  const rows = ['a', 'b', 'c', 'd'].map((id) => ticket(id));
  const move = (id: string, index: number, list = rows, lane: 'todo' | 'attention' = 'todo') => {
    const made = cardMove(list, id, lane, index);
    return made && [made.to.above?.id, made.to.below?.id, made.place];
  };

  test('the card lands between the two cards of the gap', () => {
    assert.deepEqual(move('a', 3), ['c', 'd', 2]);
    assert.deepEqual(move('d', 1), ['a', 'b', 1]);
    assert.deepEqual(move('c', 0), [undefined, 'a', 0]);
    assert.deepEqual(move('b', 4), ['d', undefined, 3]);
  });

  test('undo knows the neighbours the card had', () => {
    const from = (id: string, index: number) => { const { above, below } = cardMove(rows, id, 'todo', index)!.from; return [above?.id, below?.id]; };
    assert.deepEqual(from('b', 4), ['a', 'c']);
    assert.deepEqual(from('a', 4), [undefined, 'b']);
    assert.deepEqual(from('d', 0), ['c', undefined]);
  });

  test('the gaps beside the card, and gaps outside the lane, move nothing', () => {
    for (const index of [1, 2, -1, 5]) assert.equal(move('b', index), undefined, `gap ${index}`);
    assert.equal(move('gone', 0), undefined);
    assert.equal(move('a', 1, [ticket('a')]), undefined, 'a card alone in its lane');
  });

  test('in Needs you a card stays among its own kind', () => {
    const waiting = [ticket('q1', { status: 'needs_answer' }), ticket('q2', { status: 'needs_answer' }), ticket('x', { status: 'need_attention' }), ticket('y', { status: 'need_attention' })];
    assert.deepEqual(gapsFor(waiting, 'q1', 'attention'), [0, 2]);
    assert.deepEqual(gapsFor(waiting, 'y', 'attention'), [2, 4]);
    assert.equal(move('q1', 3, waiting, 'attention'), undefined);
    assert.equal(move('y', 0, waiting, 'attention'), undefined);
    assert.deepEqual(move('y', 2, waiting, 'attention'), [undefined, 'x', 2], 'a question above is not its neighbour');
    assert.deepEqual(move('q1', 2, waiting, 'attention'), ['q2', undefined, 1]);
  });
});
