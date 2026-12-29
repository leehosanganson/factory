import test from 'node:test';
import assert from 'node:assert/strict';
import { Writes } from '../src/optimistic.ts';

test('a stalled ticket does not block another ticket', async () => {
  const writes = new Writes<{ id: string }>(undefined, row => row.id);
  const calls: string[] = [];
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  const jobs = ['a', 'a', 'b'].map(id => writes.enqueue({ id }, async () => {
    calls.push(id);
    if (id === 'a') await held;
  }));
  await Promise.resolve();
  assert.deepEqual(calls, ['a', 'b']);
  release();
  await Promise.all(jobs);
  assert.deepEqual(calls, ['a', 'b', 'a']);
});

test('three changes show immediately; a refusal removes only the middle one', async () => {
  const writes = new Writes<number>();
  const seen: number[][] = [];
  const saves = [1, 2, 3].map(n => writes.enqueue(n, async () => {
    seen.push(writes.snapshot());
    if (n === 2) throw new Error('refused');
  }));
  assert.deepEqual(writes.snapshot(), [1, 2, 3]);
  assert.deepEqual((await Promise.allSettled(saves)).map(s => s.status), ['fulfilled', 'rejected', 'fulfilled']);
  assert.deepEqual(seen, [[1, 2, 3], [2, 3], [3]]);
  assert.deepEqual(writes.snapshot(), []);
});

test('timeout releases the next write and keeps a failed comment in place for retry', async () => {
  const writes = new Writes<string>(5);
  const first = writes.enqueue('first', signal => new Promise<void>((_, reject) => signal.addEventListener('abort', () => reject(signal.reason))), { failed: () => 'retry' });
  const next = writes.enqueue('second', async () => {}, { saved: () => 'saved' });
  await assert.rejects(first, /abort/i);
  await next;
  assert.deepEqual(writes.snapshot(), ['retry', 'saved']);
  await writes.enqueue('sending again', async () => {}, { retry: 'retry', saved: () => 'first' });
  assert.deepEqual(writes.snapshot(), ['first', 'saved']);
});

test('reset on sign-out aborts, skips queued writes and silences late results', async () => {
  const writes = new Writes<string>();
  let release!: () => void;
  const calls: string[] = [];
  void writes.enqueue('old', signal => new Promise<void>(resolve => {
    release = resolve;
    signal.addEventListener('abort', () => calls.push('abort'));
  }), { saved: () => { calls.push('late'); } });
  void writes.enqueue('queued', async () => { calls.push('wrong user'); });
  await Promise.resolve();
  writes.reset();
  release();
  await writes.enqueue('new', async () => { calls.push('new'); });
  assert.deepEqual(calls, ['abort', 'new']);
  assert.deepEqual(writes.snapshot(), []);
});
