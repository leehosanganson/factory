import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { visitPage } from './navigation.js';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue } from './page-editor.js';

// One action model: a change shows one toast in the page's message slot with Undo for 10 seconds, then leaves an Undo
// chip on its card or line. Z undoes the latest change. Requests and notebooks are mocked; sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const people = [
  { id: 'alice', name: 'Alice Ray' },
  { id: 'bob', name: 'Bob Lee' },
];
type Row = { id: string; title: string; status: string; mine: boolean; created_at: string; updated_at: string; project: string; owner?: string; owner_name?: string; owner_mine?: boolean };
const rows: Row[] = [
  { id: 'undo-plain', title: 'Unassigned work', status: 'done', mine: true, created_at: created, updated_at: created, project: 'fixture' },
  { id: 'undo-other', title: 'Other work', status: 'done', mine: true, created_at: created, updated_at: created, project: 'fixture' },
];
type Said = { tone: string; text: string };

async function runtime(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
}

// listen records every message the announcer regions are given.
async function listen(page: Page) {
  await page.addInitScript(() => {
    const record: { tone: string; text: string }[] = [];
    const last = new Map<Element, string>();
    (window as unknown as { said: typeof record }).said = record;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) {
        const text = region.textContent ?? '';
        if (text && text !== last.get(region)) record.push({ tone: region.getAttribute('data-announcer') ?? '', text });
        last.set(region, text);
      }
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
}
const said = (page: Page) => page.evaluate(() => (window as unknown as { said: Said[] }).said.slice());
// heard waits until a region of that tone was given the words. Polite messages said close together are read as one.
const heard = (page: Page, tone: string, text: string) =>
  expect.poll(async () => (await said(page)).filter((entry) => entry.tone === tone).map((entry) => entry.text).join(' ')).toContain(text);

// mockOwners keeps each request's owner between reads, as the server does, and records every owner write.
// options is read on every write, so a test can turn failSave on and off between saves. board is the requests the board lists.
async function mockOwners(page: Page, options: { failSave?: boolean } = {}, board: Row[] = rows) {
  const live = new Map<string, Partial<Row>>();
  const view = (row: Row): Row => ({ ...row, ...live.get(row.id) });
  const saves: string[] = [];
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: board.map(view), has_more: false } }));
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
  for (const row of board) {
    const jobs = row.status === 'done' ? [{ id: `${row.id}-job`, status: 'succeeded', created_at: created, updated_at: created }] : [];
    await page.route(`**/ui/api/v1/threads/${row.id}`, (route) => route.fulfill({ json: { thread: view(row), jobs, read_only: false } }));
  }
  await page.route('**/ui/api/v1/threads/*/owner', async (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    const owner = (route.request().postDataJSON() as { owner: string }).owner;
    saves.push(owner);
    if (options.failSave) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    const person = people.find((candidate) => candidate.id === owner);
    const fields: Partial<Row> = person ? { owner: person.id, owner_name: person.name, owner_mine: person.id === 'alice' } : { owner: undefined, owner_name: undefined, owner_mine: false };
    live.set(id, fields);
    return route.fulfill({ json: { id, owner_mine: fields.owner_mine ?? false, ...(person ? { owner: person.id, owner_name: person.name } : {}) } });
  });
  return saves;
}

async function signIn(page: Page, role: 'submitter' | 'operator' = 'submitter') {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
const toast = (page: Page) => page.locator('.action-toast');

// setOwner opens the request's sheet and picks a new owner in its Assignee picker.
async function setOwner(page: Page, id: string, owner: string) {
  await card(page, id).locator('.thread-select').click();
  await saveOwner(page, owner);
}
const ownerNames: Record<string, string> = { alice: 'Alice Ray', bob: 'Bob Lee' };
async function saveOwner(page: Page, owner: string) {
  await page.getByRole('dialog', { name: 'Ticket review' }).locator('.request-context').getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: ownerNames[owner], exact: true }).click();
}
// unowned is the card's Assignee picker with nobody picked.
const unowned = (page: Page, id: string) => card(page, id).getByRole('button', { name: 'Assignee: No one, waiting for you', exact: true });

function overlaps(a: { x: number; y: number; width: number; height: number }, b: { x: number; y: number; width: number; height: number }) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

async function expectNoOverlap(target: Locator, others: Locator) {
  const box = await target.boundingBox();
  expect(box).not.toBeNull();
  for (const other of await others.all()) {
    const otherBox = await other.boundingBox();
    if (otherBox) expect(overlaps(box!, otherBox), 'the toast must not cover a card').toBe(false);
  }
}

test.describe('undo on the requests board', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('an owner change shows one toast with Undo in the page message slot, and Undo writes the old owner back', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(card(page, 'undo-plain').getByRole('button', { name: 'Assignee: Bob Lee, waiting for them', exact: true })).toBeVisible();
    await expect(page.locator('.peek-messages > .action-toast')).toHaveText(/Assigned to Bob Lee\./);
    await page.keyboard.press('Escape');
    // One message, in the Requests page's message slot, clear of every card.
    await expect(toast(page)).toHaveCount(1);
    await expect(page.locator('[data-page="requests"] > .page-messages > .action-toast')).toHaveText(/Assigned to Bob Lee\./);
    await expect(page.locator('[data-message]:visible').filter({ hasText: /Assigned to/ })).toHaveCount(1);
    await expectNoOverlap(toast(page), page.locator('article.request-card'));
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page)).toHaveCount(0);
    await expect(unowned(page, 'undo-plain')).toBeVisible();
    expect(saves).toEqual(['bob', '']);
    await heard(page, 'polite', 'Undone: Assigned to Bob Lee');
    await expect(card(page, 'undo-plain').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
  });

  test('after 10 seconds the toast ends and the card keeps an Undo chip that still works', async ({ page }) => {
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveCount(1);
    await expect(card(page, 'undo-plain').getByRole('button', { name: 'Undo: Assigned to Bob Lee', exact: true })).toHaveCount(0);
    await expect(toast(page).locator('kbd')).toHaveText('Z');
    await page.clock.runFor(9_000);
    await expect(toast(page)).toBeVisible();
    await page.clock.runFor(1_500);
    await expect(toast(page)).toHaveCount(0);
    const chip = card(page, 'undo-plain').getByRole('button', { name: 'Undo: Assigned to Bob Lee', exact: true });
    await expect(chip).toBeVisible();
    expect((await chip.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expect(card(page, 'undo-other').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
    await chip.click();
    await expect(chip).toHaveCount(0);
    await expect(unowned(page, 'undo-plain')).toBeVisible();
    expect(saves).toEqual(['bob', '']);
  });

  test('a slow answer from before Undo does not put the old owner back', async ({ page }) => {
    await mockOwners(page);
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    const release: (() => void)[] = [];
    let answered = 0;
    // Both answers were written while Bob still had the ticket, and arrive after Undo.
    for (const [path, body] of [
      ['**/ui/api/v1/threads/undo-plain', { thread: { ...rows[0], owner: 'bob', owner_name: 'Bob Lee' }, jobs: [], read_only: false }],
      ['**/ui/api/v1/threads?limit=50', { threads: [{ ...rows[0], owner: 'bob', owner_name: 'Bob Lee' }, rows[1]], has_more: false }],
    ] as const) await page.route(path, async (route) => {
      await new Promise<void>((resolve) => release.push(resolve));
      await route.fulfill({ json: body });
      answered++;
    }, { times: 1 });
    await expect.poll(() => release.length, { timeout: 20_000 }).toBe(2);
    await page.getByRole('button', { name: 'Undo', exact: true }).click();
    const owner = page.getByRole('dialog', { name: 'Ticket review' }).getByRole('button', { name: 'Assignee: No one', exact: true });
    await expect(owner).toBeVisible();
    // Any moment with the old owner counts, because a choice made then is refused as outdated.
    await page.evaluate(() => {
      const seen = window as unknown as { back: boolean };
      seen.back = false;
      new MutationObserver(() => { seen.back ||= !!document.querySelector('[aria-label^="Assignee: Bob Lee"]'); })
        .observe(document, { subtree: true, childList: true, attributes: true });
    });
    release.forEach((next) => next());
    await expect.poll(() => answered).toBe(2);
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => (window as unknown as { back: boolean }).back)).toBe(false);
    await expect(owner).toBeVisible();
  });

  test('Z undoes the latest change, says when there is nothing to undo, and is ignored while typing', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveCount(1);
    // Typing z in a field types it; nothing is undone.
    const field = page.getByPlaceholder('Add a comment');
    await field.click();
    await page.keyboard.press('z');
    await expect(field).toHaveValue('z');
    expect(saves).toEqual(['bob']);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
    await page.getByRole('heading', { name: 'Board', exact: true }).click();
    await page.keyboard.press('z');
    await expect(unowned(page, 'undo-plain')).toBeVisible();
    expect(saves).toEqual(['bob', '']);
    await heard(page, 'polite', 'Undone: Assigned to Bob Lee');
    await page.keyboard.press('z');
    await heard(page, 'polite', 'Nothing to undo');
    expect(saves).toEqual(['bob', '']);
  });

  test('a failed change shows its reason and no Undo', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page, { failSave: true });
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await expect(toast(page)).toHaveText('The assignee was not saved. Try again.');
    await expect(toast(page).getByRole('button')).toHaveCount(0);
    await heard(page, 'assertive', 'The assignee was not saved. Try again.');
    await page.clock.runFor(10_500);
    await expect(toast(page)).toHaveCount(0);
    await expect(card(page, 'undo-plain').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
    await page.getByRole('heading', { name: 'Board', exact: true }).click();
    await page.keyboard.press('z');
    await expect.poll(() => saves).toEqual(['bob']);
  });
});

test.describe('undo on the requests board, more', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('hovering the toast keeps it past 10 seconds, and leaving it lets it end', async ({ page }) => {
    await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await toast(page).hover();
    await page.clock.runFor(15_000);
    await expect(toast(page)).toHaveCount(1);
    await page.mouse.move(0, 0);
    await page.clock.runFor(10_500);
    await expect(toast(page)).toHaveCount(0);
    await expect(card(page, 'undo-plain').getByRole('button', { name: 'Undo: Assigned to Bob Lee', exact: true })).toBeVisible();
  });

  test('a failed change on the same card keeps the earlier change\'s Undo chip and Z', async ({ page }) => {
    await listen(page);
    const options = { failSave: false };
    const saves = await mockOwners(page, options);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveText(/Assigned to Bob Lee\./);
    options.failSave = true;
    await saveOwner(page, 'alice');
    await expect(toast(page)).toHaveText('The assignee was not saved. Try again.');
    // The earlier change can still be undone, from its chip and from Z.
    const chip = card(page, 'undo-plain').getByRole('button', { name: 'Undo: Assigned to Bob Lee', exact: true });
    await expect(chip).toBeVisible();
    options.failSave = false;
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
    await page.getByRole('heading', { name: 'Board', exact: true }).click();
    await page.keyboard.press('z');
    await expect(unowned(page, 'undo-plain')).toBeVisible();
    expect(saves).toEqual(['bob', 'alice', '']);
    await heard(page, 'polite', 'Undone: Assigned to Bob Lee');
    await expect(chip).toHaveCount(0);
  });

  test('Z does nothing while a confirm is open, and works again once it closes', async ({ page }) => {
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page, 'operator');
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveCount(1);
    await page.getByRole('button', { name: 'More actions', exact: true }).click();
    await page.getByRole('button', { name: 'Close ticket', exact: true }).click();
    const confirm = page.getByRole('dialog', { name: 'Close this ticket?', exact: true });
    await expect(confirm).toBeVisible();
    // Focus is on the confirm's buttons, not in a text field.
    expect(await page.evaluate(() => document.activeElement?.tagName)).toBe('BUTTON');
    await page.keyboard.press('z');
    await expect(confirm).toBeVisible();
    expect(saves).toEqual(['bob']);
    await expect(card(page, 'undo-plain').getByRole('button', { name: 'Assignee: Bob Lee, waiting for them', exact: true })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(confirm).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
    await page.getByRole('heading', { name: 'Board', exact: true }).click();
    await page.keyboard.press('z');
    await expect(unowned(page, 'undo-plain')).toBeVisible();
    expect(saves).toEqual(['bob', '']);
  });
});

for (const [width, height] of [[1440, 900], [390, 844]]) {
  for (const kind of ['short', 'long', 'two-row']) {
    test(`Undo chip keeps the board still for a ${kind} card at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      const ticket = {
        ...rows[0],
        title: kind === 'long' ? 'Check the kitchen cabinet measurements before ordering new doors and handles for the renovation' : rows[0].title,
        labels: kind === 'two-row' ? ['Kitchen'] : [],
      };
      await mockOwners(page, {}, [ticket, rows[1]]);
      await page.clock.install();
      await signIn(page);
      const target = card(page, ticket.id);
      const other = card(page, rows[1].id);
      await expect(unowned(page, ticket.id)).toBeVisible();
      const before = (await target.boundingBox())!.height;
      await setOwner(page, ticket.id, 'bob');
      await expect(toast(page)).toHaveCount(1);
      const sheet = page.getByRole('dialog', { name: 'Ticket review', exact: true });
      await sheet.getByRole('button', { name: 'Close', exact: true }).click();
      await expect(sheet).toHaveCount(0);
      await page.mouse.move(0, 0);
      await expect(toast(page)).toBeInViewport();
      const changed = (await target.boundingBox())!.height;
      const neighbour = (await other.boundingBox())!;
      await page.clock.runFor(10_500);
      const chip = target.getByRole('button', { name: 'Undo: Assigned to Bob Lee', exact: true });
      await expect(chip).toBeVisible();
      expect(Math.abs((await target.boundingBox())!.height - changed)).toBeLessThanOrEqual(2);
      const after = (await other.boundingBox())!;
      expect(Math.abs(after.y - neighbour.y)).toBeLessThanOrEqual(2);
      expect(Math.abs(after.x - neighbour.x)).toBeLessThanOrEqual(2);
      if (kind === 'two-row') expect(Math.abs(changed - before)).toBeLessThanOrEqual(2);
      else expect(changed).toBeGreaterThan(before);
      const row = (await target.locator('.ticket-progress').boundingBox())!;
      const chipBox = (await chip.boundingBox())!;
      expect(Math.abs((chipBox.y + chipBox.height / 2) - (row.y + row.height / 2))).toBeLessThanOrEqual(2);
      expect(overlaps(chipBox, row)).toBe(false);
      expect(overlaps(chipBox, (await target.locator('.ticket-open').boundingBox())!)).toBe(false);
      await chip.click();
      await expect(unowned(page, ticket.id)).toBeVisible();
      await expect(chip).toBeHidden();
      expect(Math.abs((await target.boundingBox())!.height - before)).toBeLessThanOrEqual(2);
    });
  }
}

test('on a desktop board scrolled down, a change made beside the board does not scroll the page to the toast', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 320 });
  await page.route('**/ui/api/v1/notifications?limit=50', route => route.fulfill({ json: { notifications: [{ id: 1, thread_id: 'older', status: 'done', created_at: created }] } }));
  // Earlier requests make the board taller than the screen.
  await mockOwners(page, {}, [...Array.from({ length: 6 }, (_, index): Row => ({ ...rows[1], id: `undo-earlier-${index}`, title: `Earlier work ${index + 1}` })), ...rows]);
  await page.clock.install();
  await signIn(page);
  await card(page, 'undo-plain').locator('.thread-select').click();
  // Opening the review scrolls the selected card into view. Measure only the later owner change.
  await expect(page.locator('[data-current-thread="undo-plain"]')).toBeFocused();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  // Start with the top of the board off screen.
  const board = page.locator('.owner-board');
  await expect.poll(async () => (await board.boundingBox())!.y).toBeLessThan(0);
  const before = (await board.boundingBox())!.y;
  await saveOwner(page, 'bob');
  await expect(toast(page)).toHaveCount(1);
  // The floating toast appears without moving the board.
  expect(Math.abs((await board.boundingBox())!.y - before)).toBeLessThanOrEqual(2);
  await expect(toast(page)).toBeInViewport();
});

test('on a phone, closing the sheet with Escape shows the toast on screen and the card\'s tools inside the card', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  // Earlier requests put the card far down the board, so the board is scrolled when the sheet opens over it.
  const earlier = Array.from({ length: 20 }, (_, index): Row => ({ ...rows[1], id: `undo-earlier-${index}`, title: `Earlier work ${index + 1}` }));
  await mockOwners(page, {}, [...earlier, ...rows]);
  await page.clock.install();
  await signIn(page);
  await setOwner(page, 'undo-plain', 'bob');
  // The result shows in the sheet first; closing the sheet moves it to the page.
  await expect(page.locator('.peek-messages > .action-toast')).toHaveText(/Assigned to Bob Lee\./);
  // The page's message slot, where the toast moves to, sits just above the board, and the board's top is above the screen.
  expect((await page.locator('[data-page="requests"] > .page-content').boundingBox())!.y).toBeLessThan(0);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toHaveCount(0);
  await expect(toast(page)).toBeInViewport();
  // Focus is back on the card from the keyboard, so its tools show; they and the focus ring stay clear of each other.
  const target = card(page, 'undo-plain');
  await expect(target.locator('.thread-select')).toBeFocused();
  const tools = target.locator('.card-tools');
  await expect(tools).toBeVisible();
  const cardBox = (await target.boundingBox())!;
  const toolsBox = (await tools.boundingBox())!;
  expect(toolsBox.x).toBeGreaterThanOrEqual(cardBox.x);
  expect(toolsBox.y).toBeGreaterThanOrEqual(cardBox.y);
  expect(toolsBox.x + toolsBox.width).toBeLessThanOrEqual(cardBox.x + cardBox.width);
  expect(toolsBox.y + toolsBox.height).toBeLessThanOrEqual(cardBox.y + cardBox.height);
  const rings = await target.evaluate((article) => ({
    card: getComputedStyle(article).outlineStyle,
    title: getComputedStyle(article.querySelector('.thread-select')!).outlineStyle,
  }));
  expect(rings).toEqual({ card: 'solid', title: 'none' });
});

// A notebook result kept inline below the page title can be undone: Undo restores the version before it.
const heading = '# Renovation plan\n\n';
const before = 'The kitchen needs new cabinets.';
const after = 'The kitchen needs new cabinets and a new sink.';
const task = 'Add what else the kitchen needs.';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

async function mockNotebook(page: Page) {
  const state = { content: heading + before, actions: [] as string[] };
  const info = () => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(state.content), size: Buffer.byteLength(state.content), updated_at: created });
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info()], truncated: false, skipped: [] } });
    if (path === '/house-plan/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '/house-plan/results/undo-job') {
      return route.fulfill({ json: { kept: false, pages: [{ path: 'pages/plan.md', title: 'Renovation plan', status: 'changed', regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before, after }] }], truncated: false } });
    }
    const action = path.match(/^\/house-plan\/results\/undo-job\/(keep|restore-before)$/)?.[1];
    if (action && route.request().method() === 'POST') {
      state.actions.push(action);
      state.content = heading + (action === 'keep' ? after : before);
      return route.fulfill({ json: {} });
    }
    if (path === '/house-plan/pages/plan.md' && route.request().method() === 'GET') return route.fulfill({ json: { page: info(), content: state.content } });
    return route.fallback();
  });
  await page.route('**/ui/api/v1/threads', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return route.fulfill({ status: 201, json: { thread: { id: 'undo-thread' }, job: { id: 'undo-job', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/undo-job', (route) => route.fulfill({
    json: { id: 'undo-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } },
  }));
  return state;
}

// keepInline hands the page to an agent, waits for its result below the title, and keeps it.
async function keepInline(page: Page) {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expectPageValue(page.locator('#page-text'), before);
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByLabel('Describe the work').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  const review = page.locator('section.review');
  await expect(review.locator('.review-after')).toContainText(after, { timeout: 10_000 });
  await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await expectPageValue(page.locator('#page-text'), after);
  return review;
}

test.describe('undo on a notebook page', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('a kept result can be undone from its toast', async ({ page }) => {
    await listen(page);
    const notebook = await mockNotebook(page);
    await page.clock.install();
    const review = await keepInline(page);
    // The result shows once, in place in the review, with Undo.
    const shown = review.locator('.action-toast');
    await expect(shown).toContainText('Kept. These changes are now in your notes.');
    await expect(page.locator('.action-toast')).toHaveCount(1);
    await shown.getByRole('button', { name: 'Undo', exact: true }).click();
    await expectPageValue(page.locator('#page-text'), before);
    expect(notebook.actions).toEqual(['keep', 'restore-before']);
    await expect(page.locator('.action-toast')).toHaveCount(0);
    await expect(review.locator('[data-message="note"]')).toHaveText('The pages show the versions from before this was kept.');
    await heard(page, 'polite', 'Undone: Kept. These changes are now in your notes');
  });

  test('a kept result can be undone from its line after the toast ends', async ({ page }) => {
    const notebook = await mockNotebook(page);
    await page.clock.install();
    const review = await keepInline(page);
    await expect(review.locator('.action-toast')).toHaveCount(1);
    // The app puts focus on the result's words so they are read; that does not hold the toast open.
    await expect(review.locator('.action-toast [data-outcome]')).toBeFocused();
    await page.clock.runFor(10_500);
    await expect(page.locator('.action-toast')).toHaveCount(0);
    await expect(review.locator('[data-message="note"]')).toHaveText('These changes are in your notes.');
    const chip = review.getByRole('button', { name: /^Undo: Kept/ });
    await expect(chip).toBeVisible();
    await chip.click();
    await expectPageValue(page.locator('#page-text'), before);
    expect(notebook.actions).toEqual(['keep', 'restore-before']);
    await expect(chip).toHaveCount(0);
  });
});
