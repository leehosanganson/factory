import { test } from 'node:test';
import assert from 'node:assert/strict';
import { foldChoice } from '../src/folding.ts';

test('separate choices survive restart; another browser and bad data start open', () => {
  const data = new Map<string, string>();
  const storage = { getItem: (key: string) => data.get(key), setItem: (key: string, value: string) => data.set(key, value) };
  const left = foldChoice('sidebar', storage);
  left.save(true);
  assert.equal(foldChoice('sidebar', storage).read(), true);
  assert.equal(foldChoice('ticket', storage).read(), false);
  assert.equal(foldChoice('sidebar', { ...storage, getItem: () => null }).read(), false);
  assert.equal(foldChoice('sidebar', { ...storage, getItem: () => 'bad' }).read(), false);
  left.save(false);
  assert.equal(foldChoice('sidebar', storage).read(), false);
});

test('blocked reads and writes keep the choice until reload', () => {
  const denied = () => { throw Error('Denied'); };
  const storage = { getItem: denied, setItem: denied };
  const ticket = foldChoice('ticket', storage);
  assert.equal(ticket.read(), false);
  ticket.save(true);
  assert.equal(ticket.read(), true);
  assert.equal(foldChoice('ticket', storage).read(), false);
});
