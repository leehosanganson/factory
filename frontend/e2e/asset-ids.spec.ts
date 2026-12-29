import { readFile } from 'node:fs/promises';
import type { Page, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { LiveMock } from './live-mock.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { signIn } from './tickets-mock.js';

// Every asset has a short lasting ID. Tickets and schedules are read from the real server; the notes come from a mock,
// because this server has no Worker to read them.
const tag = (page: Page) => page.locator('.asset-tag:visible');
const copyButton = (page: Page) => page.getByRole('button', { name: /^Copy A-\d+$/ });
const menu = (page: Page) => page.getByRole('dialog', { name: 'Command menu', exact: true });
const search = (page: Page) => menu(page).getByRole('combobox', { name: 'Search Factory', exact: true });
const go = (page: Page, hash: string) => page.evaluate(to => { window.location.hash = to; }, hash);
const hashOf = (page: Page) => page.evaluate(() => window.location.hash);

async function send(page: Page, path: string, body: object, method = 'POST') {
  return page.evaluate(async ({ path, body, method }) => {
    const revision = method === 'DELETE' ? (await fetch('/ui/api/v1/' + path)).headers.get('ETag') ?? '' : '';
    const session = await (await fetch('/ui/session')).json() as { csrf: string; repositories: string[] };
    const answer = await fetch('/ui/api/v1/' + path, { method, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf, 'Idempotency-Key': crypto.randomUUID(), ...(revision && { 'If-Match': revision }) },
      body: method === 'DELETE' ? undefined : JSON.stringify({ repository: session.repositories[0], ...body }) });
    if (!answer.ok) throw new Error(`${path}: ${answer.status} ${await answer.text()}`);
    return (answer.status === 204 ? {} : await answer.json()) as { thread?: { id: string }; schedule?: { id: string } };
  }, { path, body, method });
}

// open signs in. Only an admin sees the schedules.
async function open(page: Page, info: TestInfo, width: number, admin = false) {
  await page.setViewportSize({ width, height: 844 });
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  if (!admin) return signIn(page, info);
  const { url, token } = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// expectCopied presses the ID and returns it.
async function expectCopied(page: Page) {
  const button = copyButton(page);
  const id = (await button.getAttribute('aria-label'))!.slice('Copy '.length);
  const before = (await button.boundingBox())!.width;
  await button.click();
  await expect(page.locator('[data-announcer="polite"]')).toHaveText('Copied.');
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(id);
  expect((await button.boundingBox())!.width, 'nothing beside it moves').toBeCloseTo(before);
  return id;
}

// expectAtEdge checks that the ID ends where the content of its bar ends, or right beside the fold button that ends there.
async function expectAtEdge(page: Page, bar: string) {
  const gap = await page.locator(bar).evaluate(element => {
    const text = document.createRange();
    text.selectNodeContents(element.querySelector('.asset-tag-id > span')!);
    const edge = element.getBoundingClientRect().right - parseFloat(getComputedStyle(element).paddingRight);
    const fold = element.querySelector('.fold-ticket')?.getBoundingClientRect();
    const id = text.getBoundingClientRect().right;
    return fold?.width ? { button: edge - fold.right, id: fold.left - id, beside: 9 } : { button: 0, id: edge - id, beside: 1 };
  });
  expect(Math.abs(gap.button), 'the bar ends at its edge').toBeLessThan(1);
  expect(gap.id, 'the ID never lies under the button').toBeGreaterThan(-1);
  expect(gap.id, 'the ID stands beside the edge or the button').toBeLessThan(gap.beside);
}

for (const width of [1440, 390]) {
  test(`a ticket and a schedule show their type and ID, copy it and open by it, at ${width}`, async ({ page }, info) => {
    test.setTimeout(60_000);
    await open(page, info, width, true);
    const run = Date.now().toString(36);
    const ticket = (await send(page, 'threads', { task: `Hang the sign ${run}`, start: false })).thread!.id;
    const schedule = (await send(page, 'schedules', { task: `Sweep the floor ${run}`, cron: '0 0 1 1 *' })).schedule!.id;

    await go(page, '#request/' + ticket);
    const sheet = page.getByRole('dialog');
    await expect(tag(page)).toContainText(/^TicketA-\d+/);
    const id = await expectCopied(page);
    for (const name of ['Open full page', 'Close']) {
      await expect(sheet.getByRole(name === 'Close' ? 'button' : 'link', { name, exact: true })).toBeInViewport({ ratio: 1 });
    }
    if (width === 390) expect((await copyButton(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await go(page, `#request/${ticket}/page`);
    await expect(copyButton(page)).toHaveAccessibleName('Copy ' + id);
    await expect(tag(page)).toContainText('Ticket');
    await expectAtEdge(page, '.request-top');
    await expectNoHorizontalScroll(page);

    // The address takes the asset's own address, so Back leads to where the person was.
    await go(page, '#goals');
    await go(page, '#asset/' + id.toLowerCase());
    await expect.poll(() => hashOf(page)).toBe('#request/' + ticket);
    await expect(copyButton(page)).toHaveAccessibleName('Copy ' + id);
    await page.goBack();
    await expect.poll(() => hashOf(page)).toBe('#goals');

    await go(page, '#everything');
    await page.getByRole('searchbox', { name: 'Search', exact: true }).fill(id.toLowerCase());
    await expect(page.locator('.every-link')).toHaveText([`Hang the sign ${run}`]);
    // The row marks the ID it was found by, whole and on one line.
    const found = page.locator('.every-row .every-id');
    await expect(found.locator('mark')).toHaveText(id);
    await expect(found).toBeInViewport({ ratio: 1 });
    expect(await found.evaluate(cell => cell.scrollWidth <= cell.clientWidth && cell.getClientRects().length === 1 && cell.getBoundingClientRect().height < 24)).toBe(true);
    await page.getByRole('searchbox', { name: 'Search', exact: true }).fill(run);
    // The schedule was made after the ticket, and the newest change comes first.
    await expect(found).toHaveText([/^A-\d+$/, id]);
    await expect(found.locator('mark')).toHaveCount(0);
    await expectNoHorizontalScroll(page);

    // The schedule is found by its ID too, and its own address opens its sheet.
    await go(page, '#operations/' + schedule);
    const edit = page.getByRole('dialog', { name: 'Edit schedule', exact: true });
    await expect(edit).toBeVisible();
    await expect(tag(page)).toContainText(/^ScheduleA-\d+/);
    await expectAtEdge(page, '.schedule-title');
    const scheduleID = await expectCopied(page);
    expect(scheduleID).not.toBe(id);
    await edit.getByRole('button', { name: 'Cancel', exact: true }).click();
    await expect(edit).toBeHidden();
    await expect.poll(() => hashOf(page)).toBe('#operations');

    await page.keyboard.press('Control+k');
    await search(page).fill(scheduleID.toLowerCase());
    await expect(menu(page).getByRole('option').first()).toContainText(`Sweep the floor ${run}`);
    await expect(menu(page).getByRole('option').first()).toHaveAttribute('aria-selected', 'true');
    await search(page).press('Enter');
    await expect(edit).toBeVisible();
    await expect(copyButton(page)).toHaveAccessibleName('Copy ' + scheduleID);
    await page.keyboard.press('Escape');
    await expect(edit).toBeHidden();
    await go(page, '#asset/' + scheduleID);
    await expect(edit).toBeVisible();
    // Other specs share this server and count its schedules.
    await send(page, 'schedules/' + schedule, {}, 'DELETE');
  });

  test(`a note shows its type and ID, and the word follows the type, at ${width}`, async ({ page }, info) => {
    await openNote(page, info, width);
    await go(page, '#asset/A-7');
    await expect.poll(() => hashOf(page)).toBe('#notebook/shop/plan.md');
    await expect(tag(page)).toContainText('NoteA-7');
    expect(await expectCopied(page)).toBe('A-7');
    await expect(page.locator('.page-tools').getByRole('button', { name: 'Page options', exact: true })).toBeInViewport({ ratio: 1 });
    await page.getByRole('button', { name: 'Type: Note', exact: true }).click();
    await page.getByRole('menuitemradio', { name: 'Decision', exact: true }).click();
    await expect(tag(page)).toContainText('DecisionA-7');
    await expectNoHorizontalScroll(page);
  });
}

// openNote signs in to a server with the note Plan, whose ID is A-7. It opens live.
async function openNote(page: Page, info: TestInfo, width = 1440) {
  const root = '/ui/api/v1/folder/notebooks';
  const note = { file: 'plan.md', asset_id: 'A-7', title: 'The plan', type: 'note', hash: 'a'.repeat(64), size: 11, updated_at: '2026-12-09T09:00:00Z' };
  await page.route(`**${root}**`, route => {
    const path = new URL(route.request().url()).pathname.slice(root.length);
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'shop', title: 'Shop' }] } });
    if (path === '/shop/pages') return route.fulfill({ json: { pages: [note], pictures: [{ file: 'front.png', size: 3, asset_id: 'A-8' }], truncated: false, skipped: [] } });
    if (path === '/shop/pages/plan.md') return route.fulfill({ json: { page: note, content: '# The plan\n' } });
    if (path === '/search') return route.fulfill({ json: { results: [{ ...note, notebook: 'shop', notebook_title: 'Shop', snippet: 'See A-7.' }], truncated: false } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  const live = new LiveMock('# The plan\n\nBuy tiles.\n');
  live.assetID = 'A-7';
  await live.attach(page, 'shop', 'plan.md');
  await page.route('**/ui/api/v1/assets/*', route => {
    const id = new URL(route.request().url()).pathname.split('/').at(-1);
    if (id === 'A-7') return route.fulfill({ json: { asset_id: id, kind: 'page', project: 'shop', file: 'plan.md' } });
    if (id === 'A-8') return route.fulfill({ json: { asset_id: id, kind: 'picture', project: 'shop', file: 'front.png' } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Resource not found.' } } });
  });
  await open(page, info, width);
}

test('both searches find a note and a picture by their ID', async ({ page }, info) => {
  await openNote(page, info);
  await page.keyboard.press('Control+k');
  await search(page).fill('a-7');
  const options = menu(page).getByRole('option');
  // The text search finds the note too. It is listed once, first.
  await expect(options).toHaveCount(1);
  await expect(options).toHaveAccessibleName(/^Note\s+The plan\s+shop\s+A-7$/i);
  await search(page).fill('A-8');
  await expect(options.first()).toContainText('front.png');
  await search(page).fill('A-7');
  await expect(options.first()).toContainText('The plan');
  await search(page).press('Enter');
  await expect(page.getByRole('heading', { level: 1, name: 'The plan', exact: true })).toBeVisible();
  await expect(copyButton(page)).toHaveAccessibleName('Copy A-7');

  await go(page, '#everything');
  await page.getByRole('searchbox', { name: 'Search', exact: true }).fill('a-8');
  await expect(page.locator('.every-link').filter({ hasText: 'front.png' })).toBeVisible();
});

test('an ID that opens nothing says so, and a failed read can be tried again', async ({ page }, info) => {
  await open(page, info, 390);
  for (const id of ['A-99999999', 'nothing']) {
    await go(page, '#asset/' + id);
    await expect(page.getByText('This asset is not available.', { exact: true })).toBeVisible();
  }
  await expectNoHorizontalScroll(page);
  const ticket = (await send(page, 'threads', { task: 'Oil the hinges', start: false })).thread!.id;
  await page.route('**/ui/api/v1/assets/A-5', route => route.fulfill({ status: 500, json: { error: { message: 'Failed.' } } }));
  await go(page, '#asset/A-5');
  await expect(page.getByText('This asset could not be opened.', { exact: true })).toBeVisible();
  await page.route('**/ui/api/v1/assets/A-5', route => route.fulfill({ json: { asset_id: 'A-5', kind: 'ticket', id: ticket } }));
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect.poll(() => hashOf(page)).toBe('#request/' + ticket);
});

test('a server without the ID still shows the type', async ({ page }, info) => {
  await open(page, info, 1440);
  const ticket = (await send(page, 'threads', { task: 'Prune the hedge', start: false })).thread!.id;
  await page.route(`**/ui/api/v1/threads/${ticket}`, async route => {
    const answer = await route.fetch();
    await route.fulfill({ response: answer, body: (await answer.text()).replaceAll('"asset_id"', '"other"') });
  });
  await go(page, '#request/' + ticket);
  await expect(tag(page)).toContainText('Ticket');
  await expect(copyButton(page)).toHaveCount(0);
});
