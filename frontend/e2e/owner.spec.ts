import { openBoardFilters, visitPage } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A request's owner is a label. These specs mock the thread, people, owner and digest responses; the sign-in is the real runtime.
// The mock keeps each request's owner between polls, so a saved owner stays on the card as it would on the server.
const created = '2026-01-01T12:00:00Z';
const self = 'alice';
const people = [
  { id: 'alice', name: 'Alice Ray' },
  { id: 'bob', name: 'Bob Lee' },
  { id: 'carol', name: 'Carol Chen' },
];
type Row = { id: string; title: string; status: string; mine: boolean; created_at: string; updated_at: string; project?: string; owner?: string; owner_name?: string; owner_mine?: boolean };
// Each row carries the timestamps and project the real API sends with it.
const stamp = { created_at: created, updated_at: created, project: 'fixture' };
const noneRow: Row = { ...stamp, id: 'owner-none', title: 'Unassigned work', status: 'done', mine: true };
const selfRow: Row = { ...stamp, id: 'owner-self', title: 'Alice work', status: 'done', mine: true, owner: 'alice', owner_name: 'Alice Ray', owner_mine: true };
const bobRow: Row = { ...stamp, id: 'owner-bob', title: 'Bob work', status: 'done', mine: true, owner: 'bob', owner_name: 'Bob Lee', owner_mine: false };
const teammateRow: Row = { ...stamp, id: 'owner-teammate', title: 'Teammate work', status: 'done', mine: false, owner: 'carol', owner_name: 'Carol Chen', owner_mine: false };
// A teammate's request that the signed-in person owns: the picker shows even though the caller is not the submitter.
const teammateOwnedByMeRow: Row = { ...stamp, id: 'owner-teammate-mine', title: 'Teammate work for me', status: 'done', mine: false, owner: 'alice', owner_name: 'Alice Ray', owner_mine: true };
const mineRows = [noneRow, selfRow, bobRow];

const shotDir = join(process.cwd(), '..', '.local', 'owner-shots');
async function shoot(page: Page, name: string) {
  await mkdir(shotDir, { recursive: true });
  // Park the pointer so no hover state shows, and finish transitions before the capture.
  await page.mouse.move(0, 0);
  await page.screenshot({ path: join(shotDir, name), fullPage: true, animations: 'disabled', caret: 'hide' });
}

async function runtimeFixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// mockOwners answers the board, people and owner routes. Owner saves are recorded in saves; failSave makes them fail.
async function mockOwners(page: Page, options: { mine?: Row[]; project?: Row[]; more?: boolean; failSave?: boolean } = {}) {
  const mine = options.mine ?? mineRows;
  const project = options.project ?? [...mine, teammateRow];
  const live = new Map<string, Partial<Row>>();
  const view = (row: Row): Row => ({ ...row, ...live.get(row.id) });
  const saves: { owner: string; csrf: string }[] = [];
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: mine.map(view), has_more: options.more ?? false, next_cursor: options.more ? 'older' : undefined } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({ json: { threads: project.map(view), has_more: false } }));
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
  for (const row of [...mine, ...project]) {
    await page.route(`**/ui/api/v1/threads/${row.id}`, (route) => route.fulfill({ json: { thread: view(row), jobs: [], read_only: !row.mine } }));
  }
  await page.route('**/ui/api/v1/threads/*/owner', async (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    const body = route.request().postDataJSON() as { owner: string };
    saves.push({ owner: body.owner, csrf: route.request().headers()['x-csrf-token'] ?? '' });
    if (options.failSave) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    const person = people.find((candidate) => candidate.id === body.owner);
    const fields: Partial<Row> = person ? { owner: person.id, owner_name: person.name, owner_mine: person.id === self } : { owner: undefined, owner_name: undefined, owner_mine: false };
    live.set(id, fields);
    return route.fulfill({ json: { id, owner_mine: fields.owner_mine ?? false, ...(person ? { owner: person.id, owner_name: person.name } : {}) } });
  });
  return saves;
}

async function signIn(page: Page) {
  const fixture = await runtimeFixture();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await reopen(page);
}

const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
// The owner shows on one line with the due date, and its editor folds away under that line.
const ownerRow = (page: Page) => page.getByRole('dialog', { name: 'Request review', exact: true }).locator('.thread-meta-line, .thread-owner').first();
const showOwnerEditor = async (page: Page) => { await page.getByText('Change owner or due date', { exact: true }).click(); };

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`owner labels on ${name}`, () => {
    test.use({ viewport });

    test('own and teammate cards show the owner, with no placeholder when unassigned', async ({ page }) => {
      await mockOwners(page);
      await signIn(page);
      await expect(card(page, bobRow.id).getByRole('img', { name: 'Bob Lee', exact: true })).toBeVisible();
      await expect(card(page, selfRow.id).getByRole('img', { name: 'Alice Ray (you)', exact: true })).toBeVisible();
      await expect(card(page, noneRow.id).locator('.ticket-owner')).toHaveCount(0);
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      const teammate = card(page, teammateRow.id);
      await expect(teammate).toHaveAccessibleName("Teammate's request");
      await expect(teammate.getByRole('img', { name: 'Carol Chen', exact: true })).toBeVisible();
      await expect(teammate.getByText(/Submitted by|Submitter/)).toHaveCount(0);
      if (name === 'desktop') await shoot(page, 'board-owner-labels-desktop.png');
      if (name === 'phone') await shoot(page, 'board-owner-labels-phone.png');
    });

    test('the owner filter narrows the loaded cards and the note shows only when older requests exist', async ({ page }) => {
      await mockOwners(page, { more: true });
      await signIn(page);
      await openBoardFilters(page);
      const headerHeight = async () => (await page.locator('.page-head').boundingBox())?.height ?? 0;
      const unfiltered = await headerHeight();
      const filter = page.getByLabel('Owner', { exact: true });
      await filter.selectOption('me');
      // The note sits in the message slot, so the header keeps its height with the filter active.
      await expect(page.locator('.page-head').getByText('Filters only the requests loaded so far.')).toHaveCount(0);
      expect(Math.abs((await headerHeight()) - unfiltered)).toBeLessThanOrEqual(1);
      await expect(page.locator('[data-thread-id]')).toHaveCount(1);
      await expect(card(page, selfRow.id)).toBeVisible();
      await expect(page.getByText('Filters only the requests loaded so far.')).toBeVisible();
      if (name === 'desktop') await shoot(page, 'board-owner-filter-me-desktop.png');
      if (name === 'phone') await shoot(page, 'board-owner-filter-me-phone.png');
      await filter.selectOption('none');
      await expect(page.locator('[data-thread-id]')).toHaveCount(1);
      await expect(card(page, noneRow.id)).toBeVisible();
      await filter.selectOption('id:bob');
      await expect(page.locator('[data-thread-id]')).toHaveCount(1);
      await expect(card(page, bobRow.id)).toBeVisible();
      await filter.selectOption('any');
      await expect(page.locator('[data-thread-id]')).toHaveCount(3);
      await expect(page.getByText('Filters only the requests loaded so far.')).toHaveCount(0);
      if (name === 'desktop') await shoot(page, 'board-owner-filter-desktop.png');
      if (name === 'phone') await shoot(page, 'board-owner-filter-phone.png');
    });

    test('the filter note is left out when every request is loaded', async ({ page }) => {
      await mockOwners(page, { more: false });
      await signIn(page);
      await openBoardFilters(page);
      await page.getByLabel('Owner', { exact: true }).selectOption('me');
      await expect(page.locator('[data-thread-id]')).toHaveCount(1);
      await expect(page.getByText('Filters only the requests loaded so far.')).toHaveCount(0);
    });

    test('the owner picker saves a new owner, then clears it, and the card follows', async ({ page }) => {
      const saves = await mockOwners(page);
      await signIn(page);
      await card(page, noneRow.id).locator('.thread-select').click();
      await expect(ownerRow(page)).toContainText('No owner yet');
      await showOwnerEditor(page);
      await expect(page.getByRole('button', { name: 'Save owner', exact: true })).toBeDisabled();
      await page.getByLabel('Change owner', { exact: true }).selectOption('bob');
      await expect(page.getByRole('button', { name: 'Save owner', exact: true })).toBeEnabled();
      await page.getByRole('button', { name: 'Save owner', exact: true }).click();
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Owner saved.' })).toBeVisible();
      await expect(ownerRow(page)).toContainText('Bob Lee');
      await expect(page.getByRole('button', { name: 'Save owner', exact: true })).toBeDisabled();
      // While "Owner saved." shows, the reason to turn Save on stays hidden.
      await expect(page.getByText('Pick a different owner to turn on Save.')).toHaveCount(0);
      await expect(card(page, noneRow.id).getByRole('img', { name: 'Bob Lee', exact: true })).toBeVisible();
      expect(saves).toEqual([{ owner: 'bob', csrf: expect.any(String) }]);
      expect(saves[0].csrf).not.toBe('');

      await page.getByLabel('Change owner', { exact: true }).selectOption('');
      await page.getByRole('button', { name: 'Save owner', exact: true }).click();
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Owner saved.' })).toBeVisible();
      await expect(ownerRow(page)).toContainText('No owner yet');
      await expect(card(page, noneRow.id).locator('.ticket-owner')).toHaveCount(0);
      expect(saves[1].owner).toBe('');
      if (name === 'desktop') await shoot(page, 'request-owner-picker-desktop.png');
      if (name === 'phone') await shoot(page, 'request-owner-picker-phone.png');
    });

    test('a failed owner save says so plainly and keeps the previous owner', async ({ page }) => {
      await mockOwners(page, { failSave: true });
      await signIn(page);
      await card(page, bobRow.id).locator('.thread-select').click();
      await showOwnerEditor(page);
      await page.getByLabel('Change owner', { exact: true }).selectOption('carol');
      await page.getByRole('button', { name: 'Save owner', exact: true }).click();
      await expect(page.locator('[data-message="error"]').filter({ hasText: 'The owner was not saved. Try again.' })).toBeVisible();
      await expect(ownerRow(page)).toContainText('Bob Lee');
      await expect(card(page, bobRow.id).getByRole('img', { name: 'Bob Lee', exact: true })).toBeVisible();
    });

    test('a teammate sees the owner label only, with no picker', async ({ page }) => {
      await mockOwners(page);
      await signIn(page);
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await card(page, teammateRow.id).locator('.thread-select').click();
      await expect(ownerRow(page)).toContainText('Carol Chen');
      await expect(page.getByLabel('Change owner', { exact: true })).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Save owner', exact: true })).toHaveCount(0);
    });

    test('a teammate request owned by the signed-in person shows the picker, and Save owner works', async ({ page }) => {
      const saves = await mockOwners(page, { project: [...mineRows, teammateRow, teammateOwnedByMeRow] });
      await signIn(page);
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await card(page, teammateOwnedByMeRow.id).locator('.thread-select').click();
      await expect(ownerRow(page)).toContainText('Alice Ray (you)');
      await showOwnerEditor(page);
      await page.getByLabel('Change owner', { exact: true }).selectOption('bob');
      await page.getByRole('button', { name: 'Save owner', exact: true }).click();
      await expect(page.locator('[data-message="note"]').filter({ hasText: 'Owner saved.' })).toBeVisible();
      expect(saves).toEqual([{ owner: 'bob', csrf: expect.any(String) }]);
    });

    test('a teammate request not owned by the signed-in person shows the label only', async ({ page }) => {
      await mockOwners(page, { project: [...mineRows, teammateRow, teammateOwnedByMeRow] });
      await signIn(page);
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await card(page, teammateRow.id).locator('.thread-select').click();
      await expect(ownerRow(page)).toContainText('Carol Chen');
      await expect(page.getByLabel('Change owner', { exact: true })).toHaveCount(0);
    });

    test('the owner picker and filter tap targets are at least 44px tall', async ({ page }) => {
      await mockOwners(page);
      await signIn(page);
      await openBoardFilters(page);
      const filterHeight = (await page.getByLabel('Owner', { exact: true }).boundingBox())?.height ?? 0;
      expect(filterHeight).toBeGreaterThanOrEqual(44);
      await card(page, noneRow.id).locator('.thread-select').click();
      await showOwnerEditor(page);
      for (const control of [page.getByLabel('Change owner', { exact: true }), page.getByRole('button', { name: 'Save owner', exact: true })]) {
        expect((await control.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      }
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow).toBeLessThanOrEqual(0);
    });
  });
}

test.describe('owner digest', () => {
  test.use({ locale: 'en-US', timezoneId: 'UTC', viewport: { width: 1280, height: 900 } });
  const thisWeek = {
    truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14', current_week_start: '2026-12-07', timezone: 'UTC',
    counts: { finished: 1, needs_attention: 1, in_progress: 1, waiting: 0 },
    finished: [{ id: 'digest-bob', status: 'done', created_at: created, finished_at: '2026-12-09T10:00:00Z', title: 'Ship the login page', project: 'fixture', owner: 'bob', owner_name: 'Bob Lee', owner_mine: false }],
    needs_attention: [{ id: 'digest-none', status: 'needs_answer', created_at: created, title: 'Pick a database', needs_answer: true }],
    in_progress: [{ id: 'digest-self', status: 'in_progress', created_at: created, title: 'Refactor billing', owner: 'alice', owner_name: 'Alice Ray', owner_mine: true }],
    waiting: [],
  };

  async function openDigest(page: Page) {
    await page.route('**/ui/api/v1/digest**', (route) => route.fulfill({ json: thisWeek }));
    await signIn(page);
    await visitPage(page, 'This week');
    await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
  }

  test('grouping by owner is off by default and puts "No owner" last', async ({ page }) => {
    await openDigest(page);
    await expect(page.getByLabel('Group by owner')).toHaveAttribute('aria-pressed', 'false');
    await expect(page.locator('.digest-group h2').first()).toHaveText('Finished 1');
    await page.getByLabel('Group by owner').click();
    await expect(page.locator('.digest-group h2')).toHaveText(['Alice Ray 1', 'Bob Lee 1', 'No owner 1']);
    await expect(page.locator('.digest-group').filter({ hasText: 'Bob Lee' }).getByText('Ship the login page')).toBeVisible();
    await shoot(page, 'digest-grouped-owner-desktop.png');
  });


  test('copy as text names the owner of each assigned request and leaves unassigned ones without one', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await openDigest(page);
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Copied' })).toBeVisible();
    const text = await page.evaluate(() => navigator.clipboard.readText());
    expect(text).toContain('Ship the login page · project fixture');
    expect(text).toContain('Owner: Bob Lee');
    expect(text).toContain('Owner: Alice Ray');
    expect(text.match(/Owner:/g)).toHaveLength(2);
  });

  test('grouped digest fits a phone without horizontal scroll', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openDigest(page);
    // On a phone, grouping sits behind the More menu, which closes once a choice is made.
    const more = page.getByRole('button', { name: 'More week actions', exact: true });
    await more.click();
    await page.getByRole('button', { name: 'Group by owner', exact: true }).click();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    await more.click();
    await expect(page.getByRole('button', { name: 'Group by owner', exact: true })).toHaveAttribute('aria-pressed', 'true');
    expect((await page.getByRole('button', { name: 'Group by owner', exact: true }).boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    await page.keyboard.press('Escape');
    await shoot(page, 'digest-grouped-owner-phone.png');
  });
});

for (const [theme, scheme] of [['light', 'light'], ['dark', 'dark']] as const) {
  test.describe(`owner labels in the ${theme} theme`, () => {
    test.use({ viewport: { width: 1280, height: 900 }, colorScheme: scheme });

    test(`the whole project board shows owner lines in the ${theme} theme`, async ({ page }) => {
      await mockOwners(page);
      await signIn(page);
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await expect(card(page, bobRow.id).getByRole('img', { name: 'Bob Lee', exact: true })).toBeVisible();
      await expect(card(page, teammateRow.id).getByRole('img', { name: 'Carol Chen', exact: true })).toBeVisible();
      await shoot(page, `board-owner-labels-${theme}.png`);
    });
  });
}

test.describe('owner picker in the dark theme on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, colorScheme: 'dark' });

  test('the request picker shows the owner controls in the dark theme', async ({ page }) => {
    await mockOwners(page);
    await signIn(page);
    await card(page, noneRow.id).locator('.thread-select').click();
    await expect(ownerRow(page)).toContainText('No owner yet');
    await showOwnerEditor(page);
    await shoot(page, 'request-owner-picker-dark-phone.png');
  });
});
