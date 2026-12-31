import assert from 'node:assert/strict';
import { test } from 'node:test';
import { acceptAll, decisions, reloadPicks, changedLines, wordChanges } from '../src/note-picks.ts';

const one = { id: 'one', seen: 'a', choice: false, text: 'never sent' };
const conflict = { id: 'two', seen: 'b', choice: true };

test('no pages cannot be confirmed; one sends only the receipt fields', () => {
  assert.equal(decisions([], {}), undefined);
  assert.deepEqual(decisions([one], acceptAll([one])), [{ id: 'one', seen: 'a', pick: 'keep' }]);
});

test('accept all selects every ordinary change, never a version', () => {
  const pages = Array.from({ length: 29 }, (_, i) => ({ ...one, id: String(i) }));
  const all = [...pages, conflict];
  const picks = acceptAll(all);
  assert.equal(decisions(all, picks), undefined);
  const body = decisions(all, { ...picks, two: 'mine' });
  assert.equal(body?.length, 30);
  assert.deepEqual(body?.at(-1), { id: 'two', seen: 'b', pick: 'mine' });
  assert.equal(decisions([{ ...conflict, occupied: true }], { two: 'agent' }), undefined);
});

test('an existing note blocks an addition even without occupied', () => {
  const added = { ...conflict, status: 'added', current: { path: 'pages/Lake.md', text: 'Already here' } };
  assert.equal(decisions([added], { two: 'agent' }), undefined);
  assert.deepEqual(reloadPicks([conflict], { two: 'agent' }, [added], []), {});
  assert.deepEqual(decisions([added], { two: 'mine' }), [{ id: 'two', seen: 'b', pick: 'mine' }]);
});

test('reload clears named or newly changed notes and preserves unchanged choices by ID', () => {
  const other = { ...one, id: 'other' };
  const picks = reloadPicks([one, conflict, other], { one: 'drop', two: 'agent', other: 'keep' }, [conflict, { ...other, seen: 'later' }, one], ['one']);
  assert.deepEqual(picks, { two: 'agent' });
});

test('word changes leave shared words unmarked, even between edits', () => {
  const runs = wordChanges('Bring tea and salt.', 'Bring milk and sugar.')!;
  assert.deepEqual(runs.filter(r => r.kind === 'removed').map(r => r.text), ['tea', 'salt']);
  assert.deepEqual(runs.filter(r => r.kind === 'added').map(r => r.text), ['milk', 'sugar']);
  assert.equal(wordChanges('![Before](old.png)', '![After](new.png)'), undefined);
  assert.equal(wordChanges('abc '.repeat(500), 'def '.repeat(500)), undefined);
});

test('compare current with combined without marking unchanged lines', () => {
  assert.deepEqual(changedLines('mine\na\nend', 'mine\nb\nend'), { before: 'a', after: 'b' });
});
