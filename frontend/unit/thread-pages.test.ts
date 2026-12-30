import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readPages, type PageLink } from '../src/thread-pages.ts';

async function history() {
  const rows = Array.from({ length: 500 }, (_, i) => ({ id: String(i) }));
  const starts: number[] = [];
  const read = async (after?: PageLink) => {
    const start = Number(after?.next_cursor ?? 0);
    starts.push(start);
    const more = start + 50 < rows.length;
    return { threads: rows.slice(start, start + 50), has_more: more, next_cursor: more ? String(start + 50) : undefined };
  };
  const first = await readPages({ page: {} }, 'reset', read);
  let { pagination } = await readPages(first.pagination, 'older', read);
  return { rows, starts, async refresh() {
    starts.length = 0;
    const next = await readPages(pagination, 'quiet', read);
    pagination = next.pagination;
    return next.threads.map(row => row.id);
  } };
}

test('moving the last ticket to the top retains both pages', async () => {
  const { rows, starts, refresh } = await history();
  rows.unshift(...rows.splice(99, 1));
  assert.deepEqual(await refresh(), rows.slice(0, 100).map(row => row.id));
  assert.deepEqual(starts, [0, 50]);
});

for (const [reason, index] of [['deleted', 99], ['hidden', 23]] as const) {
  test(`a ${reason} ticket allows only one extra page`, async () => {
    const { rows, starts, refresh } = await history();
    rows.splice(index, 1);
    assert.ok(!(await refresh()).includes(String(index)));
    assert.deepEqual(starts, [0, 50, 100]);
  });
}

test('successive insertions retain displaced tickets without growing the read limit', async () => {
  const { rows, starts, refresh } = await history();
  for (let i = 1; i <= 100; i++) {
    rows.unshift({ id: `new${i}` });
    const ids = await refresh();
    assert.equal(ids[0], `new${i}`);
    if (i <= 50) assert.ok(ids.includes('99'));
    assert.deepEqual(starts, [0, 50, 100]);
  }
});

test('a short or empty history stops at the end', async () => {
  const { rows, starts, refresh } = await history();
  rows.length = 1;
  assert.deepEqual(await refresh(), ['0']);
  rows.length = 0;
  assert.deepEqual(await refresh(), []);
  assert.deepEqual(starts, [0]);
});

for (const cursor of [undefined, 'same']) {
  test(`a ${cursor ? 'repeated' : 'missing'} cursor fails the read`, async () => {
    let calls = 0;
    const previous = { page: {}, depth: 2, ids: ['a', 'b'] };
    await assert.rejects(readPages(previous, 'quiet', async () => {
      calls++;
      return { threads: [{ id: calls === 1 ? 'a' : 'b' }], has_more: true, next_cursor: cursor };
    }), /page link/);
    assert.equal(calls, cursor ? 2 : 1);
    assert.deepEqual(previous.ids, ['a', 'b']);
  });
}

test('an operator sequence must advance to older tickets', async () => {
  const previous = { page: { next_sequence: 50, snapshot_sequence: 100 } };
  await assert.rejects(readPages(previous, 'older', async () => ({
    threads: [{ id: 'x' }], has_more: true, next_sequence: 51, snapshot_sequence: 100,
  }), true), /page link/);
});
