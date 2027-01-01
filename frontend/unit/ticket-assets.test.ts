import assert from 'node:assert/strict';
import test from 'node:test';
import { assetLines, changeAsset, type TicketAsset } from '../src/ticket-assets.ts';

const page = (n: number): TicketAsset => ({ asset_id: `A-${n}`, kind: 'page', title: `🌱 Plan ${n}`, project: 'site', file: `${n}.md`, at: new Date(n * 1000).toISOString(), removable: true });

test('each delivered request keeps its host, reference and own review state', () => {
  const pull = { kind: 'pull_request', at: page(1).at, removable: false, number: 3 };
  const { lines } = assetLines([
    { ...pull, url: 'https://github.com/team/site/pull/3', state: 'merged' },
    { ...pull, url: 'https://git.example/team/site/-/merge_requests/3', state: 'waiting' },
    { ...pull, url: 'https://github.com/team/map/pull/3', state: 'changes_requested' },
    { ...pull, url: 'https://github.com/team/app/pull/3', state: 'closed' },
  ]);
  assert.deepEqual(lines.map(({ host, title, state }) => [host, title, state]), [
    ['GitHub', 'Pull request #3', 'merged'], ['GitLab', 'Merge request !3', 'open'],
    ['GitHub', 'Pull request #3', 'changes requested'], ['GitHub', 'Pull request #3', 'closed'],
  ]);
});

test('empty and older tickets have no section; future kinds do not break known links', () => {
  for (const rows of [undefined, [], [{ ...page(1), kind: 'future' }]]) assert.deepEqual(assetLines(rows).lines, []);
  const title = 'x'.repeat(200);
  const rows = assetLines([{ ...page(2), kind: 'constructor' }, { ...page(1), title }]);
  assert.equal(rows.lines.length, 1);
  assert.equal(rows.total, 1);
  assert.equal(rows.lines[0].title, title);
  assert.equal(rows.more, 0);
});

for (const n of [1, 6, 30, 100]) test(`${n} assets keep the server's newest-first order and show five at first`, () => {
  const rows = Array.from({ length: n }, (_, i) => page(n - i));
  const { lines, more, total } = assetLines(rows);
  assert.equal(total, n);
  assert.equal(assetLines(rows, true).total, n);
  assert.deepEqual(lines.map(x => x.title), rows.slice(0, 5).map(x => x.title));
  assert.equal(more, Math.max(0, n - 5));
  assert.equal(assetLines(rows, true).lines.length, n);
});

test('only safe result links appear, even without titles or makers', () => {
  const pull = { kind: 'pull_request', number: 12, url: 'https://github.com/team/site/pull/12', at: '', removable: false };
  assert.equal(assetLines([pull]).lines[0].title, 'Pull request #12');
  assert.equal(assetLines([pull]).lines[0].href, pull.url);
  for (const url of ['javascript:alert(1)', '//example.org', 'https://']) assert.equal(assetLines([{ ...pull, url }]).lines.length, 0);
  const download = { kind: 'download', job_id: 'a/b', files: 3, at: '', removable: false };
  assert.equal(assetLines([download]).lines[0].href, '/ui/api/v1/jobs/a%2Fb/download');
  assert.equal(assetLines([download]).lines[0].title, 'Download 3 files');
  assert.equal(assetLines([{ ...download, files: 1 }]).lines[0].title, 'Download 1 file');
});

test('repeated adds replace by ID; removal only changes that ID in the latest read', () => {
  const added = changeAsset([page(1)], 'A-2', page(2));
  assert.deepEqual(changeAsset(added, 'A-2', page(2)), [page(2), page(1)]);
  assert.deepEqual(changeAsset([page(3), ...added], 'A-2'), [page(3), page(1)]);
});

test('each group expands independently, including on older servers', () => {
  const by = { kind: 'person', id: 'alice', name: 'Alice' };
  const rows = Array.from({ length: 30 }, (_, i) => [page(i), { ...page(i + 30), by }]).flat();
  assert.equal(assetLines(rows).more, 25);
  assert.equal(assetLines(rows, true, 'mentioned').lines.length, 30);
  assert.equal(assetLines([{ ...page(1), by, group: 'changed' }]).lines.length, 1);
  assert.equal(assetLines([{ ...page(1), group: 'mentioned' }]).lines.length, 0);
});

test('Changed shows a returned file once with the latest contributor and keeps separate files with the same name', () => {
  const file = (id: number, name: string): TicketAsset => ({ ...page(id), kind: 'file', title: 'Sign.fig', group: 'changed',
    by: { id: name, name, kind: 'agent' }, removable: false });
  const rows = [file(1, 'Designer'), file(2, 'Reviewer'), file(1, 'Writer')];
  const { lines } = assetLines(rows);
  assert.deepEqual(lines.map(({ title, row }) => [title, row.by?.name]), [['Sign.fig', 'Designer'], ['Sign.fig', 'Reviewer']]);
});
