import assert from 'node:assert/strict';
import { suite, test } from 'node:test';
import { follow, noteNews } from '../src/asset-news.ts';
import { longAge, shortAge, updatedAgo } from '../src/dates.ts';
import { newestChange } from '../src/version-makers.ts';

const now = new Date(2026, 11, 16, 12, 0).getTime();
const minutes = (count: number) => now - count * 60_000;
const day = (time: number) => new Date(time).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
const month = (time: number) => new Date(time).toLocaleDateString(undefined, { month: 'short', year: 'numeric' });
const lastYear = new Date(2025, 10, 3).getTime();

suite('the age of an asset says the same everywhere', () => {
  const cases: [string, number, string, string, string][] = [
    ['this moment', minutes(0), 'now', 'just now', 'Just now'],
    ['under a minute', now - 59_999, 'now', 'just now', 'Just now'],
    ['a clock that is behind by three minutes', minutes(-3), 'now', 'just now', 'Just now'],
    ['a clock that is behind by a day', minutes(-1440), 'now', 'just now', 'Just now'],
    ['one minute', minutes(1), '1m', '1 min ago', '1m ago'],
    ['59 minutes', minutes(59), '59m', '59 min ago', '59m ago'],
    ['one hour', minutes(60), '1h', '1 hour ago', '1h ago'],
    ['23 hours', minutes(23 * 60 + 59), '23h', '23 hours ago', '23h ago'],
    ['one day', minutes(1440), '1d', '1 day ago', '1d ago'],
    ['29 days', minutes(29 * 1440), '29d', '29 days ago', '29d ago'],
    ['30 days', minutes(30 * 1440), day(minutes(30 * 1440)), day(minutes(30 * 1440)), day(minutes(30 * 1440))],
    ['a year ago', lastYear, month(lastYear), month(lastYear), month(lastYear)],
  ];
  for (const [name, time, short, long, text] of cases) test(name, () => {
    assert.equal(shortAge(time, now), short);
    assert.equal(longAge(time, now), long);
    assert.equal(updatedAgo(new Date(time), now), text);
  });
  test('a time that cannot be read shows nothing', () => assert.equal(shortAge(NaN, now), ''));
});

suite('who changed a note last', () => {
  const version = (makers: { name: string; agent?: string }[], who = 'Mira') => ({ time: '2026-12-16T09:00:00Z', who, makers });
  const cases: [string, string | undefined, ReturnType<typeof version> | undefined, { time?: string; by?: string }][] = [
    ['no versions', '2026-12-16T08:00:00Z', undefined, { time: '2026-12-16T08:00:00Z' }],
    ['one person', '2026-12-16T08:59:59Z', version([{ name: 'Mira' }]), { time: '2026-12-16T09:00:00Z', by: 'Mira' }],
    ['no time of the file yet', undefined, version([{ name: 'Mira' }]), { time: '2026-12-16T09:00:00Z', by: 'Mira' }],
    ['the file was written while its version was stored', '2026-12-16T09:00:01Z', version([{ name: 'you' }]), { time: '2026-12-16T09:00:00Z', by: 'you' }],
    ['the file changed outside Factory', '2026-12-16T10:00:00Z', version([{ name: 'Mira' }]), { time: '2026-12-16T10:00:00Z' }],
    ['two people', undefined, version([{ name: 'Mira' }, { name: 'Leo' }]), { time: '2026-12-16T09:00:00Z', by: 'Mira and Leo' }],
    ['an agent whose change a person approved', undefined, version([{ name: 'Mira', agent: 'Builder' }]), { time: '2026-12-16T09:00:00Z', by: 'Builder' }],
    ['four people', undefined, version([{ name: 'Mira' }, { name: 'Leo' }, { name: 'Ana' }, { name: 'Sam' }]), { time: '2026-12-16T09:00:00Z', by: 'Mira, Leo and 2 more' }],
    ['a removed person', undefined, version([{ name: 'Someone' }]), { time: '2026-12-16T09:00:00Z', by: undefined }],
    ['a known and a removed person', undefined, version([{ name: 'Mira' }, { name: 'Someone' }]), { time: '2026-12-16T09:00:00Z', by: undefined }],
    ['before names were recorded', undefined, version([], 'Before names were recorded'), { time: '2026-12-16T09:00:00Z', by: undefined }],
  ];
  for (const [name, listed, newest, want] of cases) test(name, () => assert.deepEqual(newestChange(listed, newest), want));
});

test('news of many changes is read once at a time, with every name heard meanwhile', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  Object.assign(globalThis, { window: globalThis });
  const reads: (string[] | undefined)[] = [];
  let done = () => {};
  const stop = follow(noteNews, (names) => { reads.push(names); return new Promise<void>((resolve) => { done = resolve; }); });
  const settle = async () => { done(); await new Promise((resolve) => setImmediate(resolve)); };
  noteNews.heard('{"projects":["garden"]}');
  noteNews.heard('{"projects":["kitchen","garden"]}');
  assert.deepEqual(reads, []);
  t.mock.timers.tick(1000);
  assert.deepEqual(reads, [['garden', 'kitchen']]);
  noteNews.heard('{"projects":["shed"]}');
  t.mock.timers.tick(5000);
  assert.equal(reads.length, 1, 'a second read waits for the first');
  await settle();
  t.mock.timers.tick(1000);
  assert.deepEqual(reads[1], ['shed']);
  noteNews.heard('{"projects":["shed"]}');
  noteNews.heard();
  await settle();
  t.mock.timers.tick(1000);
  assert.equal(reads[2], undefined, 'after a new connection anything may have changed');
  assert.equal(reads.length, 3);
  noteNews.heard('not JSON');
  stop();
  await settle();
  t.mock.timers.tick(5000);
  assert.equal(reads.length, 3, 'a page that was left reads nothing');
});
