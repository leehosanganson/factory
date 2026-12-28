import assert from 'node:assert/strict';
import { suite, test } from 'node:test';

// The reader is in London, where summer time starts on 28 March 2027 and ends on 31 October 2027. The zone is set
// before the rules are read.
process.env.TZ = 'Europe/London';
const { cronFromPlan, describeCron, describeSchedule, nextRun, nextWords, onReaderClock, otherZone, planFrom } = await import('../src/schedule-rules.ts');

const at = (time: string) => new Date(time);
const next = (cron: string, zone: string, now: string) => nextRun(cron, zone, at(now))?.toISOString().slice(0, 16);

suite('the words for a repeat', () => {
  // The time itself is written the reader's way, so only the words around it are compared.
  const words: [string, RegExp][] = [
    ['0 9 * * *', /^Every day at 0?9:00/],
    ['0 9 * * 1-5', /^Every weekday at /],
    ['30 18 * * 0,6', /^Every Saturday and Sunday at /],
    ['0 9 * * 1,3,5', /^Every Monday, Wednesday and Friday at /],
    ['0 9 * * 0-6', /^Every day at /],
    ['0 * * * *', /^Every hour, on the hour$/],
    ['15 * * * *', /^Every hour, at 15 minutes past$/],
    ['0 9 28 * *', /^Every month on day 28 at /],
    ['* * * * *', /^Every minute$/],
    ['*/15 * * * *', /^Every 15 minutes$/],
    ['*/30 9-16 * * 1-5', /^Every weekday, every 30 minutes from .+ to .+$/],
  ];
  for (const [cron, said] of words) test(cron, () => assert.match(describeCron(cron), said));

  const custom = ['0 9 31 * *', '0 9 * * 5-1', '61 9 * * *', '0 24 * * *', '*/7 * * * *', '0 * * * 1-5', '0 9 1 1 *', '@daily', ''];
  for (const cron of custom) test(`${JSON.stringify(cron)} has no plain words`, () => assert.equal(describeCron(cron), 'Custom timing'));

  test("a zone is named only where it is not the reader's own", () => {
    assert.equal(otherZone('Europe/London'), '');
    assert.equal(otherZone('America/New_York'), 'New York');
    assert.match(describeSchedule({ cron: '0 9 * * *', zone: 'America/New_York' }), / \(New York\)$/);
  });
});

suite('the next run', () => {
  test('today while the time is still to come, otherwise the next day that is picked', () => {
    assert.equal(next('0 9 * * *', 'UTC', '2026-12-16T08:59:00Z'), '2026-12-16T09:00');
    assert.equal(next('0 9 * * *', 'UTC', '2026-12-16T09:00:00Z'), '2026-12-17T09:00', 'the run that starts now is not the next one');
    assert.equal(next('0 9 * * 1-5', 'UTC', '2026-12-18T10:00:00Z'), '2026-12-21T09:00', 'Friday to Monday');
    assert.equal(next('0 9 * * 3', 'UTC', '2026-12-16T10:00:00Z'), '2026-12-23T09:00', 'a whole week');
  });

  test('a year and a month end', () => {
    assert.equal(next('0 9 * * *', 'UTC', '2026-12-31T10:00:00Z'), '2027-01-01T09:00');
    assert.equal(next('0 * * * *', 'UTC', '2026-12-31T23:30:00Z'), '2027-01-01T00:00');
  });

  test('the clock of the zone decides the day', () => {
    // 23:00 on Sunday in New York is Monday in London.
    assert.equal(next('0 23 * * 0', 'America/New_York', '2026-12-18T12:00:00Z'), '2026-12-21T04:00');
  });

  test('a time keeps its place on the clock when summer time starts or ends', () => {
    assert.equal(next('0 9 * * *', 'Europe/London', '2027-03-27T10:00:00Z'), '2027-03-28T08:00');
    assert.equal(next('0 9 * * *', 'Europe/London', '2027-10-30T10:00:00Z'), '2027-10-31T09:00');
  });

  test('a time that the clock skips runs at the first moment after it, and one that comes twice runs first', () => {
    assert.equal(next('30 1 * * *', 'Europe/London', '2027-03-27T12:00:00Z'), '2027-03-28T01:00');
    assert.equal(next('30 1 * * *', 'Europe/London', '2027-10-30T12:00:00Z'), '2027-10-31T00:30');
  });

  test('custom timing and unknown zones cannot be told', () => {
    assert.equal(next('0 9 1 1 *', 'UTC', '2026-12-16T00:00:00Z'), undefined);
    assert.equal(next('0 9 * * *', 'Mars/Olympus', '2026-12-16T00:00:00Z'), undefined);
  });

  test('its words are today, tomorrow or a date, without a time the repeat already says', () => {
    const now = at('2026-12-16T08:00:00Z');
    assert.equal(nextWords('0 9 * * *', 'UTC', undefined, now), 'next today');
    assert.equal(nextWords('0 7 * * *', 'UTC', undefined, now), 'next tomorrow');
    assert.match(nextWords('0 9 1 1 *', 'UTC', '2027-01-01T09:00:00Z', now), /^next .*1.* at 0?9:00/, 'the server says when custom timing runs');
    assert.equal(nextWords('0 9 1 1 *', 'UTC', '2026-12-16T07:00:00Z', now), '', 'a time that has passed is not the next one');
  });
});

suite('the sheet', () => {
  const now = at('2026-12-16T08:00:00Z');
  const again = (cron: string, zone = 'Europe/London', when = now) => cronFromPlan(planFrom({ cron, time_zone: zone }, when));

  test('opening and saving without a change keeps the repeat', () => {
    for (const cron of ['0 9 * * *', '30 18 * * 0,6', '0 9 * * 1-5', '5 0 * * 2', '0 * * * *', '15 * * * *', '0 9 31 * *', '*/15 * * * *']) assert.equal(again(cron), cron);
  });

  test('a new schedule is every weekday at nine', () => assert.equal(cronFromPlan(planFrom(undefined, now)), '0 9 * * 1-5'));

  test("an old schedule kept in UTC moves to the reader's clock, also over midnight", () => {
    process.env.TZ = 'Europe/London';
    const summer = at('2027-07-01T08:00:00Z');
    assert.deepEqual(onReaderClock({ cron: '30 23 * * 5' }, summer), { cron: '30 0 * * 6', zone: 'Europe/London' });
    assert.deepEqual(onReaderClock({ cron: '30 23 28 * *' }, summer), { cron: '30 23 28 * *', zone: 'UTC' }, 'day 29 is missing in some months');
    assert.deepEqual(onReaderClock({ cron: '0 9 * * *', time_zone: 'America/New_York' }, summer), { cron: '0 9 * * *', zone: 'America/New_York' });
  });
});
