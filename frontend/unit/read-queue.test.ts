import { test } from 'node:test';
import { expect } from '@playwright/test';
import { readQueue } from '../src/read-queue.ts';

// held starts reads by name in one queue, and ends them one at a time.
function held() {
  const queued = readQueue();
  const running = new Map<string, () => void>();
  const add = (name: string, limit: number, signal = new AbortController().signal) =>
    queued(() => new Promise<void>((done) => { running.set(name, () => { running.delete(name); done(); }); }), limit, signal);
  const end = async (name: string) => {
    running.get(name)!();
    await new Promise((done) => setTimeout(done));
  };
  return { add, end, names: () => [...running.keys()] };
}

test('a waiting read keeps its own limit when reads with a higher limit end', async () => {
  const { add, end, names } = held();
  for (const name of ['list 1', 'list 2', 'list 3']) void add(name, 3);
  for (const name of ['card 1', 'card 2', 'card 3']) void add(name, 2);
  expect(names()).toEqual(['list 1', 'list 2', 'list 3']);
  await end('list 1');
  expect(names(), 'two lists are still running').toEqual(['list 2', 'list 3']);
  void add('list 4', 3);
  await end('list 2');
  expect(names()).toEqual(['list 3', 'list 4']);
  await end('list 3');
  expect(names()).toEqual(['list 4', 'card 1']);
  await end('list 4');
  expect(names()).toEqual(['card 1', 'card 2']);
});

test('a read that is no longer wanted leaves the queue', async () => {
  const { add, end, names } = held();
  const leaving = new AbortController();
  void add('first', 1);
  const gone = add('gone', 1, leaving.signal);
  void add('next', 1);
  leaving.abort(new Error('left'));
  await expect(gone).rejects.toThrow('left');
  await end('first');
  expect(names()).toEqual(['next']);
});
