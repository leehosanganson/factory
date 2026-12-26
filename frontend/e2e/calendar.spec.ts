import { readFile } from 'node:fs/promises';
import type { Locator, Page, TestInfo } from '@playwright/test';
import { colour } from './colours.js';
import { expect, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { event, mockCalendar, ticket, type CalendarState } from './calendar-mock.js';
import { mockEvents, mockTickets, signIn } from './tickets-mock.js';

// Wednesday 16 December 2026, ten in the morning.
const now = new Date('2026-12-16T10:00:00Z');
test.use({ timezoneId: 'UTC', viewport: { width: 1440, height: 900 } });

const filled = (): Partial<CalendarState> => ({
  events: [
    event('retro', 'Retro', '2026-12-16T14:00', '2026-12-16T15:00', { place: 'Room 2' }),
    event('standup', 'Stand-up', '2026-12-14T09:30', '2026-12-14T10:00', { repeat: 'week' }),
    event('trip', 'Trip to Leeds', '2026-12-18', '2026-12-22'),
    event('lunch', 'Lunch with Priya', '2026-12-17T12:00', '2026-12-17T13:00', { can_edit: false, created_by: { id: 'bob', name: 'Bob Lee' } }),
  ],
  tickets: [ticket('menu', 'Write the spring menu', '2026-12-15', '2026-12-17'), ticket('photos', 'Choose photos', undefined, '2026-12-23', { mine: false, owner_name: 'Bob Lee', owner: 'bob' })],
  runs: [{ schedule_id: 's1', title: 'Weekly numbers', repository: 'fixture', assignee: { kind: 'agent', agent: 'codex' }, at: ['2026-12-21T08:00:00Z', '2026-12-28T08:00:00Z'], more: false }],
});

async function open(page: Page, info: TestInfo, start: Partial<CalendarState> = filled(), before?: () => Promise<void>) {
  await page.clock.setFixedTime(now);
  await mockTickets(page, []);
  const state = await mockCalendar(page, start);
  await before?.();
  await signIn(page, info);
  await page.evaluate(() => { location.hash = '#calendar'; });
  await expect(page.getByRole('heading', { level: 1, name: /^Calendar, / })).toBeVisible();
  return state;
}
const thing = (page: Page, key: string) => page.locator(`.calendar-surface [data-item="${key}"]`);
const cell = (page: Page, day: string) => page.locator(`.calendar-cell[data-day="${day}"]`);
const sheet = (page: Page) => page.locator('dialog.event-sheet');
const middle = async (one: Locator) => { const box = (await one.boundingBox())!; return { x: box.x + box.width / 2, y: box.y + box.height / 2 }; };
async function carry(page: Page, from: Locator, to: { x: number; y: number }, drop = true) {
  const start = await middle(from);
  await page.mouse.move(start.x, start.y); await page.mouse.down();
  await page.mouse.move(start.x + 10, start.y + 4); await page.mouse.move(to.x, to.y, { steps: 4 });
  if (drop) await page.mouse.up();
}
const week = (page: Page) => page.getByRole('button', { name: 'Week', exact: true }).click();

test('a month shows events, dated requests and the runs of schedules', async ({ page }, info) => {
  await open(page, info);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Calendar, December 2026');
  await expect(thing(page, 'event:retro')).toHaveAccessibleName(/Retro.*14:00/);
  await expect(thing(page, 'ticket:menu')).toHaveAttribute('href', '#request/menu');
  // A request stands on each of its days, a trip runs on into the next week.
  const span = await thing(page, 'ticket:menu').boundingBox(), day = await cell(page, '2026-12-15').boundingBox();
  expect(Math.abs(span!.width - day!.width * 3)).toBeLessThan(12);
  await expect(thing(page, 'event:trip')).toHaveCount(2);
  await expect(page.locator('.calendar-surface [data-kind="run"]')).toHaveCount(2);
  await expect(page.getByRole('button', { name: 'Wednesday 16 December, today' })).toBeVisible();
  // Another month, and back.
  await page.getByRole('button', { name: 'Next month' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Calendar, January 2027');
  await page.getByRole('button', { name: 'Today', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Calendar, December 2026');
});

test('project events have a consistent colour and a project name, while shared events keep the accent', async ({ page }, info) => {
  await open(page, info, { events: [
    event('planning', 'Planning', '2026-12-14', '2026-12-14', { repository: 'fixture' }),
    event('review', 'Review', '2026-12-15', '2026-12-15', { repository: 'fixture' }),
    event('release', 'Release', '2026-12-16', '2026-12-16', { repository: 'oceans' }),
    event('trip', 'Trip', '2026-12-17', '2026-12-17'),
  ] });
  const planning = thing(page, 'event:planning');
  await expect(planning).toHaveAccessibleName(/Planning.*fixture/);
  await expect(planning).toHaveAttribute('title', /fixture/);
  for (const colorScheme of ['light', 'dark'] as const) {
    // Without motion there is no fade, so the colour read here is the final one.
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const dot = (name: string) => thing(page, 'event:' + name).locator('.calendar-stamp');
    await expect(dot('planning')).toBeVisible();
    const fill = await dot('planning').evaluate((item) => getComputedStyle(item).backgroundColor);
    const shared = await colour(page, 'accent');
    expect(fill).not.toBe(shared);
    await expect(dot('review')).toHaveCSS('background-color', fill);
    await expect(dot('release')).not.toHaveCSS('background-color', fill);
    await expect(dot('trip')).toHaveCSS('background-color', shared);
  }
});

test('a schedule uses spare space for its title without covering another item', async ({ page }, info) => {
  await open(page, info, { runs: filled().runs, events: [event('call', 'Call', '2026-12-28T08:30', '2026-12-28T09:00')] });
  const run = thing(page, 'run:s1:2026-12-21:480');
  await expect(run).toHaveCSS('border-style', 'dashed');
  expect(await run.locator('.calendar-name').evaluate((name) => name.scrollWidth <= name.clientWidth)).toBe(true);
  const other = (await thing(page, 'run:s1:2026-12-28:480').boundingBox())!;
  expect(other.y + other.height).toBeLessThanOrEqual((await thing(page, 'event:call').boundingBox())!.y);
});

test('a meeting takes a free line for a title that does not fit beside its time', async ({ page }, info) => {
  await open(page, info, { events: [event('long', 'Design workshop', '2026-12-21T11:00', '2026-12-21T12:00'), event('short', 'Call', '2026-12-22T11:00', '2026-12-22T12:00')] });
  const long = thing(page, 'event:long'), short = thing(page, 'event:short');
  expect(await long.locator('.calendar-name').evaluate((name) => name.scrollWidth <= name.clientWidth)).toBe(true);
  expect((await long.boundingBox())!.height).toBeGreaterThan((await short.boundingBox())!.height * 1.5);
});

test('the line for now crosses no words', async ({ page }, info) => {
  await open(page, info, { events: [event('call', 'Call', '2026-12-16T09:30', '2026-12-16T11:00')] });
  await week(page);
  const line = (await page.locator('.calendar-now').boundingBox())!, call = (await thing(page, 'event:call').boundingBox())!;
  expect(line.y).toBeGreaterThan(call.y); expect(line.y).toBeLessThan(call.y + call.height);
  const above = await page.locator('.calendar-now').evaluate((now, key) => {
    now.style.pointerEvents = 'auto';
    const { left, width, top } = now.getBoundingClientRect();
    return [document.elementFromPoint(left + width / 2, top + 1)?.closest('[data-item]')?.getAttribute('data-item') === key, document.elementFromPoint(left + 1, top + 1) === now];
  }, 'event:call');
  expect(above).toEqual([true, true]);
});

test('the week shows the whole time on a 45-minute meeting', async ({ page }, info) => {
  await open(page, info, { events: [event('call', 'Call', '2026-12-16T10:00', '2026-12-16T10:45')] });
  await week(page);
  const time = thing(page, 'event:call').locator('.calendar-time');
  await expect(time).toHaveText('10:00 – 10:45');
  expect(await time.evaluate((one) => one.scrollHeight <= one.clientHeight && one.scrollWidth <= one.clientWidth)).toBe(true);
});

test('a full day says how many more it holds, and opens as a list', async ({ page }, info) => {
  await open(page, info, { events: Array.from({ length: 12 }, (_, index) => event(`e${index}`, `Event ${index}`, `2026-12-16T${String(index + 8).padStart(2, '0')}:00`, `2026-12-16T${String(index + 8).padStart(2, '0')}:30`)) });
  const more = cell(page, '2026-12-16').locator('.calendar-more');
  await expect(more).toBeVisible();
  const shown = await page.locator('.calendar-surface [data-kind="event"]').count();
  await expect(more).toHaveText(`+${12 - shown}`);
  await more.click();
  const list = page.getByRole('dialog', { name: 'Wednesday 16 December' });
  await expect(list.locator('.calendar-line')).toHaveCount(12);
  await list.locator('.calendar-line').last().click();
  await expect(sheet(page).getByLabel('Title')).toHaveValue('Event 11');
});

test('a new event starts from an empty day, and the same words are sent only once', async ({ page }, info) => {
  const state = await open(page, info);
  await cell(page, '2026-12-09').click({ position: { x: 60, y: 60 } });
  const form = sheet(page);
  await expect(form.getByLabel('Title')).toBeFocused();
  await expect(form.getByLabel('Starts', { exact: true })).toHaveValue('2026-12-09');
  await form.getByLabel('Title').fill('Dentist');
  await form.getByLabel('All day').uncheck();
  await form.getByLabel('Start time').fill('11:15');
  await expect(form.getByLabel('End time')).toHaveValue('12:15');
  state.refuse = 'abort';
  await form.getByRole('button', { name: 'Add event' }).click();
  await expect(form.locator('[data-message="error"]')).toBeVisible();
  await form.getByRole('button', { name: 'Add event' }).click();
  await expect(form).toBeHidden();
  await expect(page.locator('.calendar-surface').getByText('Dentist')).toBeVisible();
  expect(state.writes).toHaveLength(2);
  expect(state.writes[0].key).toBe(state.writes[1].key);
  expect(state.writes[1].body).toEqual({ title: 'Dentist', all_day: false, start: '2026-12-09T11:15', end: '2026-12-09T12:15', time_zone: 'UTC', repeat: '', repeat_until: '', repository: '', place: '', notes: '' });
});

test('one day of a repeating event changes alone, or all of its days', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:standup:2026-12-21').click();
  const form = sheet(page);
  await expect(form.getByLabel('Starts', { exact: true })).toHaveValue('2026-12-21');
  await expect(form.getByLabel('Repeats')).toHaveCount(0);
  await form.getByLabel('Start time').fill('11:00');
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(form).toBeHidden();
  expect(state.writes[0]).toMatchObject({ method: 'PUT', path: '/events/standup/occurrences/2026-12-21', body: { start: '2026-12-21T11:00', end: '2026-12-21T11:30', repeat: '', revision: 1 } });

  await thing(page, 'event:standup:2026-12-28').click();
  await form.getByRole('button', { name: 'All days' }).click();
  await expect(form.getByLabel('Starts', { exact: true })).toHaveValue('2026-12-14');
  await form.getByLabel('Title').fill('Daily');
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(form).toBeHidden();
  expect(state.writes[1]).toMatchObject({ method: 'PUT', path: '/events/standup', body: { title: 'Daily', start: '2026-12-14T09:30', repeat: 'week' } });

  await thing(page, 'event:standup:2026-12-28').click();
  await form.getByRole('button', { name: 'Delete event' }).click();
  const ask = page.getByRole('dialog', { name: 'Delete this event?' });
  await expect(ask).toContainText('only Monday 28 December');
  await ask.getByRole('button', { name: 'Delete' }).click();
  await expect(thing(page, 'event:standup:2026-12-28')).toHaveCount(0);
  await expect(thing(page, 'event:standup:2026-12-14')).toBeVisible();
  expect(state.writes[2]).toMatchObject({ method: 'DELETE', path: '/events/standup/occurrences/2026-12-28?revision=2' });
});

test('an event that somebody changed meanwhile is not written over', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:retro').click();
  const form = sheet(page);
  await form.getByLabel('Title').fill('Retrospective');
  state.refuse = 'conflict';
  state.events[0] = { ...state.events[0], title: 'Team retro', place: 'Room 5', start: '2026-12-16T16:00', end: '2026-12-16T17:00', revision: 4 };
  const save = form.getByRole('button', { name: 'Save', exact: true });
  await save.click();
  // What this person wrote stays, the rest is as somebody else left it.
  await expect(form.locator('[data-message="error"]')).toContainText('What you wrote is kept.');
  await expect(form.getByLabel('Title')).toHaveValue('Retrospective');
  await expect(form.getByLabel('Place (optional)')).toHaveValue('Room 5');
  await expect(form.getByLabel('Start time')).toHaveValue('16:00');
  await form.getByLabel('Notes (optional)').fill('Bring cake');
  await save.click();
  await expect(form).toBeHidden();
  expect(state.writes[1].body).toMatchObject({ title: 'Retrospective', place: 'Room 5', start: '2026-12-16T16:00', notes: 'Bring cake', revision: 4 });
});

test('an event that somebody deleted meanwhile says so', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:retro').click();
  state.events.shift();
  await sheet(page).getByRole('button', { name: 'Save', exact: true }).click();
  await expect(sheet(page).locator('[data-message="error"]')).toHaveText('Somebody deleted this event.');
  // The reason stays while Save cannot be used.
  await sheet(page).getByLabel('Title').fill('Retrospective');
  await expect(sheet(page).locator('[data-message="error"]')).toHaveText('Somebody deleted this event.');
  await expect(sheet(page).getByRole('button', { name: 'Save', exact: true })).toBeDisabled();
  await expect(sheet(page).getByRole('button', { name: 'Delete event' })).toBeDisabled();
});

test('a day that a series no longer has is not a deleted event', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:standup:2026-12-21').click();
  const form = sheet(page), save = form.getByRole('button', { name: 'Save', exact: true });
  await form.getByLabel('Title').fill('Daily');
  state.skipped.add('standup/2026-12-21');
  await save.click();
  await expect(form.locator('[data-message="error"]')).toHaveText('This event no longer takes place on Monday 21 December. Choose All days to change the others.');
  await form.getByRole('button', { name: 'All days' }).click();
  await expect(form.getByLabel('Title')).toHaveValue('Daily');
  await save.click();
  await expect(form).toBeHidden();
  expect(state.writes.at(-1)).toMatchObject({ method: 'PUT', path: '/events/standup', body: { title: 'Daily', start: '2026-12-14T09:30', repeat: 'week' } });
});

test('an event that somebody made repeat meanwhile opens with all its days', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:retro').click();
  const form = sheet(page), save = form.getByRole('button', { name: 'Save', exact: true });
  await form.getByLabel('Repeats').click();
  await page.getByRole('option', { name: 'Every day' }).click();
  state.refuse = 'conflict';
  state.events[0] = { ...state.events[0], repeat: 'week', revision: 2 };
  await save.click();
  await expect(form.getByRole('button', { name: 'All days' })).toHaveAttribute('aria-pressed', 'true');
  await save.click();
  await expect(form).toBeHidden();
  expect(state.writes.at(-1)).toMatchObject({ path: '/events/retro', body: { repeat: 'day', revision: 2 } });
});

test('words written about one day stay when all days are chosen, and whole days give the time back', async ({ page }, info) => {
  await open(page, info);
  await thing(page, 'event:standup:2026-12-21').click();
  const form = sheet(page);
  await form.getByLabel('Title').fill('Daily');
  await form.getByLabel('Start time').fill('11:00');
  await form.getByRole('button', { name: 'All days' }).click();
  await expect(form.getByLabel('Title')).toHaveValue('Daily');
  await expect(form.getByLabel('Starts', { exact: true })).toHaveValue('2026-12-14');
  await expect(form.getByLabel('Start time')).toHaveValue('11:00');
  await form.getByLabel('All day').check();
  await form.getByLabel('All day').uncheck();
  await expect(form.getByLabel('Start time')).toHaveValue('11:00');
  await expect(form.getByLabel('End time')).toHaveValue('11:30');
  // A Saturday typed on the way to another date does not change how the event repeats.
  await form.getByLabel('Repeats').click();
  await page.getByRole('option', { name: 'Monday to Friday' }).click();
  await form.getByLabel('Starts', { exact: true }).fill('2026-12-19');
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(form.locator('[data-message="error"]')).toContainText('must start on one of those days');
  await form.getByLabel('Starts', { exact: true }).fill('2026-12-21');
  await expect(form.getByLabel('Repeats')).toContainText('Monday to Friday');
});

test('the focus stays with an event that was saved, moved or deleted', async ({ page }, info) => {
  await open(page, info);
  const form = sheet(page);
  // One day of a series becomes an event of its own.
  await thing(page, 'event:standup:2026-12-21').click();
  await form.getByLabel('Title').fill('Late stand-up');
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(thing(page, 'event:event-new-1')).toBeFocused();
  await page.keyboard.press('Enter');
  await form.getByRole('button', { name: 'Delete event' }).click();
  await page.getByRole('dialog', { name: 'Delete this event?' }).getByRole('button', { name: 'Delete' }).click();
  await expect(thing(page, 'event:event-new-1')).toHaveCount(0);
  await expect(cell(page, '2026-12-21').locator('.calendar-date')).toBeFocused();
  await thing(page, 'event:retro').focus();
  await page.keyboard.press('Shift+ArrowDown');
  await expect(cell(page, '2026-12-23').locator('.calendar-date')).toBeVisible();
  await expect(page.locator('.action-toast')).toContainText('Moved to Wednesday 23 December.');
  await expect(thing(page, 'event:retro')).toBeFocused();
});

test('the focus goes along with a series that began long ago', async ({ page }, info) => {
  await open(page, info, { events: [event('standup', 'Stand-up', '2026-11-02T09:30', '2026-11-02T10:00', { repeat: 'week' })] });
  await thing(page, 'event:standup:2026-12-21').focus();
  await page.keyboard.press('Shift+ArrowRight');
  const form = sheet(page);
  await form.getByRole('button', { name: 'All days' }).click();
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(form).toBeHidden();
  await expect(thing(page, 'event:standup:2026-12-22')).toBeFocused();
});

test('the focus stays on the page after an event is deleted from the list', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, info);
  const remove = async (key: string) => {
    await thing(page, key).first().click();
    await sheet(page).getByRole('button', { name: 'Delete event' }).click();
    await page.getByRole('dialog', { name: 'Delete this event?' }).getByRole('button', { name: 'Delete' }).click();
    await expect(thing(page, key)).toHaveCount(0);
  };
  await page.getByRole('button', { name: 'Agenda' }).click();
  await remove('event:retro');
  await expect(page.getByRole('heading', { level: 2, name: 'Wednesday 16 December' })).toBeFocused();
  // Nothing else is on the first day of the trip.
  await remove('event:trip');
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('an event carried onto a crowded day stays in sight', async ({ page }, info) => {
  await page.setViewportSize({ width: 1100, height: 560 });
  await open(page, info, { events: [event('retro', 'Retro', '2027-05-18T14:00', '2027-05-18T15:00'), ...Array.from({ length: 9 }, (_, index) => event(`e${index}`, `Event ${index}`, '2027-05-19', '2027-05-19'))] });
  // May 2027 takes six weeks, so a day here has one line.
  for (let month = 0; month < 5; month++) await page.getByRole('button', { name: 'Next month' }).click();
  await expect(cell(page, '2027-05-19').locator('.calendar-more')).toHaveText('+9');
  await thing(page, 'event:retro').focus();
  await page.keyboard.down('Shift');
  await page.keyboard.press('ArrowRight');
  await expect(cell(page, '2027-05-19').locator('.calendar-more')).toHaveText('+9');
  await expect(thing(page, 'event:retro')).toBeFocused();
  await page.keyboard.up('Shift');
});

test('a calendar that holds too much says so', async ({ page }, info) => {
  const state = await open(page, info);
  const note = page.locator('.notice', { hasText: 'This month holds too much to show all of it.' });
  await expect(note).toHaveCount(0);
  state.truncated = true;
  await page.getByRole('button', { name: 'Next month' }).click();
  await expect(note).toBeVisible();
  state.truncated = false;
  state.runs[0].more = true;
  await page.getByRole('button', { name: 'Today', exact: true }).click();
  await expect(note).toBeVisible();
});

test('an answer that comes late does not take the place of a newer one', async ({ page }, info) => {
  let release = () => {};
  const late = new Promise<void>((done) => { release = done; });
  let held = false;
  const state = await open(page, info, filled(), async () => {
    await page.route('**/ui/api/v1/calendar?**', async (route) => {
      if (!held && new URL(route.request().url()).searchParams.get('from') === '2026-12-28') {
        held = true;
        await late;
        return route.fulfill({ json: { events: [], tickets: [], runs: [], truncated: true } });
      }
      return route.fallback();
    });
  });
  const next = page.getByRole('button', { name: 'Next month' });
  await next.click();
  await expect.poll(() => held).toBe(true);
  await page.getByRole('button', { name: 'Today', exact: true }).click();
  await next.click();
  await expect(thing(page, 'event:standup:2027-01-04')).toBeVisible();
  const answered = page.waitForResponse((response) => response.url().includes('from=2026-12-28'));
  release();
  await answered;
  await page.waitForTimeout(200);
  await expect(thing(page, 'event:standup:2027-01-04')).toBeVisible();
  await expect(page.locator('.notice')).toHaveCount(0);
  expect(state.writes).toHaveLength(0);
});

test("another person's event is read only, and unsaved words are kept from a slip", async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:lunch').click();
  await expect(sheet(page)).toContainText('Added by Bob Lee');
  await expect(sheet(page).getByRole('textbox')).toHaveCount(0);
  await sheet(page).getByRole('button', { name: 'Close' }).click();
  await carry(page, thing(page, 'event:lunch'), await middle(cell(page, '2026-12-10')));
  expect(state.writes).toHaveLength(0);
  if (await sheet(page).isVisible()) await sheet(page).getByRole('button', { name: 'Close' }).click();

  await page.getByRole('button', { name: 'New event', exact: true }).click();
  await sheet(page).getByLabel('Title').fill('Half');
  await page.keyboard.press('Escape');
  const ask = page.getByRole('dialog', { name: 'Discard this event?' });
  await ask.getByRole('button', { name: 'Cancel' }).click();
  await expect(sheet(page).getByLabel('Title')).toHaveValue('Half');
});

test('the mouse carries an event and a request to another day, and Undo brings them back', async ({ page }, info) => {
  const state = await open(page, info);
  await carry(page, thing(page, 'event:retro'), await middle(cell(page, '2026-12-09')));
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0]).toMatchObject({ method: 'PUT', path: '/events/retro', body: { start: '2026-12-09T14:00', end: '2026-12-09T15:00', revision: 1, place: 'Room 2' } });
  await expect(sheet(page)).toHaveCount(0);
  await page.locator('.action-toast').getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => state.writes.length).toBe(2);
  expect(state.writes[1]).toMatchObject({ body: { start: '2026-12-16T14:00', revision: 2 } });
  await expect(thing(page, 'event:retro')).toBeVisible();

  // The message stands above the calendar, which moves up when it goes.
  await expect(page.locator('.action-toast')).toHaveCount(0);
  // Taken at its middle day, the request keeps its length.
  await carry(page, thing(page, 'ticket:menu'), await middle(cell(page, '2026-12-23')));
  await expect.poll(() => state.writes.length).toBe(3);
  expect(state.writes[2]).toMatchObject({ path: '/threads/menu/due-date', body: { start_date: '2026-12-22', due_date: '2026-12-24' } });
  expect(new URL(page.url()).hash).toBe('#calendar');

  // A teammate's request does not move.
  await carry(page, thing(page, 'ticket:photos'), await middle(cell(page, '2026-12-10')));
  expect(new URL(page.url()).hash).toBe('#calendar');
  // Escape puts a request back.
  await carry(page, thing(page, 'ticket:menu'), await middle(cell(page, '2026-12-02')), false);
  await page.keyboard.press('Escape'); await page.mouse.up();
  await expect(page.locator('.calendar-surface [data-moving]')).toHaveCount(0);
  expect(state.writes).toHaveLength(3);
});

test('a second thing can be moved while the first is being saved', async ({ page }, info) => {
  let release = () => {};
  const saved = new Promise<void>((done) => { release = done; });
  const state = await open(page, info);
  await page.route('**/ui/api/v1/events/retro', async (route) => { await saved; await route.fallback(); });
  await carry(page, thing(page, 'event:retro'), await middle(cell(page, '2026-12-09')));
  await carry(page, thing(page, 'ticket:menu'), await middle(cell(page, '2026-12-23')));
  await expect.poll(() => state.writes.map(({ path }) => path)).toEqual(['/threads/menu/due-date']);
  // The calendar has been read again since, and the first one still stands where it was put.
  await expect.poll(() => state.reads.length).toBeGreaterThan(1);
  const inCell = async (day: string) => { const one = await middle(thing(page, 'event:retro')), box = (await cell(page, day).boundingBox())!; return one.x > box.x && one.x < box.x + box.width && one.y > box.y && one.y < box.y + box.height; };
  expect(await inCell('2026-12-09')).toBe(true);
  release();
  await expect.poll(() => state.writes.length).toBe(2);
  await page.waitForTimeout(300);
  expect(await inCell('2026-12-09')).toBe(true);
});

test('a repeating event that is carried asks which days', async ({ page }, info) => {
  const state = await open(page, info);
  await carry(page, thing(page, 'event:standup:2026-12-21'), await middle(cell(page, '2026-12-24')));
  await expect(sheet(page).getByLabel('Starts', { exact: true })).toHaveValue('2026-12-24');
  expect(state.writes).toHaveLength(0);
  await sheet(page).getByRole('button', { name: 'Save', exact: true }).click();
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0]).toMatchObject({ path: '/events/standup/occurrences/2026-12-21', body: { start: '2026-12-24T09:30' } });
});

test('Shift and the arrow keys carry an event across weeks and save once', async ({ page }, info) => {
  const state = await open(page, info);
  await thing(page, 'event:retro').focus();
  await page.keyboard.down('Shift');
  await page.keyboard.press('ArrowRight'); await page.keyboard.press('ArrowDown');
  await expect(thing(page, 'event:retro')).toBeFocused();
  expect(state.writes).toHaveLength(0);
  await page.keyboard.up('Shift');
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0].body).toMatchObject({ start: '2026-12-24T14:00' });
});

test('resizing a meeting keeps its start and moves only the end', async ({ page }, info) => {
  const state = await open(page, info);
  await week(page);
  const grip = thing(page, 'event:retro').locator('.calendar-resize');
  const { x, y } = await middle(grip);
  await carry(page, grip, { x, y: y + 24 });
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0].body).toMatchObject({ start: '2026-12-16T14:00', end: '2026-12-16T15:30' });
});

test('a week shows the hours, and a drag there also changes the time', async ({ page }, info) => {
  const state = await open(page, info);
  await week(page);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Calendar, December 2026');
  const retro = thing(page, 'event:retro'), box = (await retro.boundingBox())!, friday = await middle(cell(page, '2026-12-18').last());
  await expect(page.locator('.calendar-now')).toBeVisible();
  await carry(page, retro, { x: friday.x, y: box.y + box.height / 2 + 72 });
  await expect.poll(() => state.writes.length).toBe(1);
  expect(state.writes[0].body).toMatchObject({ start: '2026-12-18T15:30', end: '2026-12-18T16:30' });
  // The message about the move takes a line above the calendar, which moves the hours down.
  await expect(page.locator('[data-toast]')).toContainText('Moved to Friday 18 December.');
  // An empty hour makes an event at that hour.
  const column = page.locator('.calendar-column[data-day="2026-12-15"]'), place = (await column.boundingBox())!;
  await page.mouse.click(place.x + 40, place.y + 13 * 48 + 30);
  await expect(sheet(page).getByLabel('Start time')).toHaveValue('13:30');
  await expect(sheet(page).getByLabel('End time')).toHaveValue('14:30');
  // The view is remembered.
  await page.keyboard.press('Escape');
  await page.reload();
  await expect(page.getByRole('button', { name: 'Week', exact: true })).toHaveAttribute('aria-pressed', 'true');
});

test('events at the same time stand side by side, and each time is whole', async ({ page }, info) => {
  await open(page, info, { events: [event('retro', 'Retro', '2026-12-16T14:00', '2026-12-16T15:30'), event('menu', 'Plan the spring menu', '2026-12-16T14:30', '2026-12-16T16:00')] });
  await page.getByRole('button', { name: 'Week' }).click();
  const times = page.locator('.calendar-block .calendar-time');
  await expect(times).toHaveText(['14:00', '14:30']);
  expect(await times.evaluateAll((all) => all.every((one) => one.scrollWidth <= one.clientWidth && one.getBoundingClientRect().bottom <= one.parentElement!.getBoundingClientRect().bottom))).toBe(true);
});

test('filters leave out a kind or other projects', async ({ page }, info) => {
  await open(page, info);
  await page.getByRole('button', { name: 'Filter the calendar' }).click();
  await page.getByLabel('Schedules').uncheck();
  await expect(page.locator('.calendar-surface [data-kind="run"]')).toHaveCount(0);
  await expect(thing(page, 'event:retro')).toBeVisible();
  await page.getByLabel('Events').uncheck();
  await expect(page.locator('.calendar-surface [data-kind="event"]')).toHaveCount(0);
  await expect(thing(page, 'ticket:menu')).toBeVisible();
});

test('a calendar that could not be read says so and can be tried again', async ({ page }, info) => {
  const state = await open(page, info, { ...filled(), fail: true });
  await expect(page.locator('[data-message="error"]')).toContainText('Factory could not load the calendar.');
  state.fail = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(thing(page, 'event:retro')).toBeVisible();
});

test.describe('live', () => {
  test.use({ liveBoard: true });
  test('what a teammate adds appears without a reload', async ({ page }, info) => {
    let events!: Awaited<ReturnType<typeof mockEvents>>;
    const state = await open(page, info, filled(), async () => { events = await mockEvents(page); });
    await expect(thing(page, 'event:retro')).toBeVisible();
    state.events.push(event('party', 'Party', '2026-12-11', '2026-12-11'));
    await events.send([]);
    await expect(thing(page, 'event:party')).toBeVisible();
  });
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });
  test('the month opens on today, picks another day and still offers the whole agenda', async ({ page }, info) => {
    await open(page, info);
    const today = page.getByRole('heading', { level: 2, name: 'Wednesday 16 December' });
    await expect(today).toBeInViewport();
    await expect(page.getByRole('heading', { level: 2, name: 'Monday 14 December' })).not.toBeInViewport();
    await page.getByRole('button', { name: /^Monday 14 December,/ }).click();
    await expect(page.getByRole('heading', { name: 'Monday 14 December' })).toBeVisible();
    await page.getByRole('button', { name: 'Agenda' }).click();
    await expect(page.locator('.calendar-list-day')).toHaveCount(11);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.getByRole('button', { name: 'New event', exact: true }).click();
    await expect(sheet(page).getByLabel('Title')).toBeFocused();
  });
  test('a request with only a start says that it starts', async ({ page }, info) => {
    await open(page, info, { tickets: [ticket('begin', 'Begin the menu', '2026-12-18', undefined)] });
    await page.getByRole('button', { name: /^Friday 18 December,/ }).click();
    await expect(page.locator('.calendar-line', { hasText: 'Begin the menu' })).toContainText('Starts');
  });
  test('long titles wrap and Save stays visible while editing all days', async ({ page }, info) => {
    const title = 'December roadmap and research priorities for the next quarter';
    await open(page, info, { events: [event('sync', title, '2026-12-16T09:30', '2026-12-16T10:00', { repeat: 'week', repository: 'fixture' })] });
    const item = thing(page, 'event:sync:2026-12-16');
    await expect(item).toBeInViewport();
    expect(await item.locator('.calendar-name').evaluate((name) => name.scrollWidth <= name.clientWidth)).toBe(true);
    await item.click();
    const form = sheet(page);
    await form.getByRole('button', { name: 'All days' }).click();
    await expect(form.getByLabel('Until (optional)')).toBeInViewport();
    await expect(form.getByRole('button', { name: 'Save', exact: true })).toBeInViewport({ ratio: 1 });
  });
  test('a new event can be saved without scrolling', async ({ page }, info) => {
    await open(page, info);
    await page.getByRole('button', { name: 'New event' }).click();
    const form = sheet(page), save = form.getByRole('button', { name: 'Add event' });
    await expect(save).toBeInViewport({ ratio: 1 });
    expect((await form.locator('.event-all-day').boundingBox())!.height).toBeGreaterThanOrEqual(44);
  });
});

async function openReal(page: Page, info: TestInfo, as: 'token' | 'submitterToken') {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
  await page.goto(`${fixture.url}#calendar`);
  await page.getByLabel('Access token').fill(fixture[as]);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { level: 1, name: /^Calendar, / })).toBeVisible();
  await expect(page.locator('.calendar-surface[data-loading]')).toHaveCount(0);
}
test.describe('with the real server', () => {
  test.use({ liveBoard: true });
  test('an event for a project reaches a teammate at once, and only its creator can change it', async ({ page, browser }, info) => {
    await openReal(page, info, 'token');
    const theirs = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 }, timezoneId: 'America/New_York' });
    try {
      const other = await theirs.newPage();
      await openReal(other, info, 'submitterToken');
      const title = `Tasting ${info.workerIndex}-${Date.now()}`;
      await page.getByRole('button', { name: 'New event', exact: true }).click();
      const form = sheet(page);
      await form.getByLabel('Title').fill(title);
      await form.getByLabel('All day').uncheck();
      await form.getByLabel('Start time').fill('15:00');
      await form.getByLabel('End time').fill('16:00');
      await form.getByRole('button', { name: 'Add event' }).click();
      await expect(form).toBeHidden();
      const mine = page.locator('.calendar-item', { hasText: title }), seen = other.locator('.calendar-item', { hasText: title });
      await expect(mine).toContainText('15:00');
      // The other browser stands in New York.
      await expect(seen).toContainText(/10:00|11:00/);
      await seen.click();
      await expect(sheet(other)).toContainText('Added by');
      await expect(sheet(other).getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
      await sheet(other).getByRole('button', { name: 'Close' }).click();

      await mine.click();
      await form.getByLabel('Title').fill(`${title}, moved`);
      await form.getByRole('button', { name: 'Save', exact: true }).click();
      await expect(form).toBeHidden();
      await expect(seen).toContainText('moved');
      await mine.click();
      await form.getByRole('button', { name: 'Delete event' }).click();
      await page.getByRole('dialog', { name: 'Delete this event?' }).getByRole('button', { name: 'Delete' }).click();
      await expect(mine).toHaveCount(0);
      await expect(seen).toHaveCount(0);
    } finally { await theirs.close(); }
  });
});
