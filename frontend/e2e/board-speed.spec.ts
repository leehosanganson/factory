import { expect, test } from './fixture.js';
import { card, mockEvents, mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';

// A long board does a bounded amount of work. The counts stand for work, not time: measured counts how often an item of
// a card's details row is measured, and drawn counts how often a card renders, which formats its time once.
type Work = { measured: number; drawn: number };
const statuses = ['todo', 'in_progress', 'done', 'needs_answer'];
const many = (): Row[] => Array.from({ length: 300 }, (_, index) => todoRow(`t${index}`, `Ticket number ${index}`, {
  position: 1000 - index, status: statuses[index % 4], priority: index % 3 ? undefined : 'high', labels: index % 5 ? undefined : ['Design', 'Launch', 'Ops'], due_date: index % 7 ? undefined : '2027-03-01',
}));

test('a refresh of 300 cards measures and draws only what changed', async ({ page }, info) => {
  test.setTimeout(90_000);
  await page.addInitScript(() => {
    const work: Work = { measured: 0, drawn: 0 };
    Object.assign(window, { work });
    const box = Element.prototype.getBoundingClientRect;
    Element.prototype.getBoundingClientRect = function () {
      if (this.parentElement?.classList.contains('ticket-label')) work.measured++;
      return box.call(this);
    };
    // Drawing a card reads its time from the ticket's text.
    window.Date = new Proxy(Date, { construct(target, args) {
      if (typeof args[0] === 'string') work.drawn++;
      return Reflect.construct(target, args);
    } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  const state = await mockTickets(page, many());
  const events = await mockEvents(page);
  await signIn(page, info);
  await expect(page.locator('.request-card')).toHaveCount(300);
  const work = () => page.evaluate(() => ({ ...(window as unknown as { work: Work }).work }));
  const settled = async () => {
    let before = await work();
    await expect(async () => {
      const now = await work();
      const same = now.measured === before.measured && now.drawn === before.drawn;
      before = now;
      expect(same).toBe(true);
    }).toPass({ intervals: [300] });
    return before;
  };
  const during = async (act: () => Promise<unknown>) => {
    const before = await settled();
    await act();
    const after = await settled();
    return { measured: after.measured - before.measured, drawn: after.drawn - before.drawn };
  };
  const refresh = async (ids: string[]) => {
    const read = page.waitForResponse('**/ui/api/v1/threads?limit=50');
    await events.send(ids);
    await read;
  };
  // Every card was drawn and measured at least once, so the counters see the work they are meant to count.
  const first = await settled();
  expect(first.drawn).toBeGreaterThanOrEqual(300);
  expect(first.measured).toBeGreaterThanOrEqual(300);

  await refresh(['t0']);
  expect(await during(() => refresh(['t0']))).toEqual({ measured: 0, drawn: 0 });

  state.rows = state.rows.map((row) => row.id === 't4' ? { ...row, title: 'Renamed', priority: 'urgent' } : row);
  const one = await during(async () => {
    await refresh(['t4']);
    await expect(card(page, 't4')).toContainText('Renamed');
  });
  expect(one.drawn).toBeGreaterThan(0);
  expect(one.drawn).toBeLessThanOrEqual(4);
  expect(one.measured).toBeLessThanOrEqual(120);

  // Opening the quick-add field and typing in it leaves the cards alone.
  const typed = await during(async () => {
    await page.getByRole('button', { name: 'Add to Todo' }).click();
    await page.keyboard.type('A new title');
  });
  expect(typed).toEqual({ measured: 0, drawn: 0 });
});
