import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { mockAISetup } from './ai-setup-mocks.js';
import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';

// A teammate with no requests sees up to three notebooks and three requests of other people under the empty board. The
// notebook, page and request lists are mocked; the sign-in is the real runtime.

const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const pageRow = (file: string, minutes: number) => ({ file, title: file, hash: 'a'.repeat(64), size: 10, updated_at: minutesAgo(minutes) });
const pages: Record<string, ReturnType<typeof pageRow>[]> = {
  budget: [pageRow('plan.md', 60 * 24 * 9)],
  launch: [pageRow('old.md', 60 * 24 * 30), pageRow('new.md', 5)],
  hiring: [pageRow('plan.md', 60 * 3)],
  empty: [],
  offsite: [pageRow('plan.md', 60 * 24 * 2)],
};
const titles: Record<string, string> = { budget: 'Yearly budget', launch: 'Launch plan', hiring: 'Hiring notes', empty: 'Nothing here', offsite: 'Team offsite' };
const theirs = (id: string, title: string, fields: Partial<Row> = {}) => todoRow(id, title, { mine: false, ...fields });
const teamRows = [
  todoRow('mine-1', 'A row that is mine'),
  theirs('t-0', 'A finished request', { status: 'done', completed_at: minutesAgo(30) }),
  theirs('t-1', 'Write the welcome email', { status: 'in_progress', owner: 'bob', owner_name: 'Bob Lee' }),
  theirs('t-2', 'Fix the menu on phones', { status: 'done', agent: 'Claude Code', run_agent: 'Claude Code' } as Partial<Row>),
  theirs('t-3', 'Choose a colour for the banner'),
  theirs('t-4', 'A fourth request'),
];
const section = (page: Page) => page.getByRole('region', { name: 'Your team is working on', exact: true });
const group = (page: Page, name: string) => section(page).getByRole('list', { name, exact: true });

type Team = { notebooks?: string[]; rows?: Row[]; fail?: boolean };
async function mockTeam(page: Page, { notebooks = [], rows = [], fail = false }: Team) {
  const calls: string[] = [];
  await page.route('**/ui/api/v1/folder/notebooks', (route) => {
    calls.push('notebooks');
    return fail ? route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable', message: 'Refused.' } } })
      : route.fulfill({ json: { notebooks: notebooks.map((name) => ({ name, title: titles[name] })) } });
  });
  await page.route('**/ui/api/v1/folder/notebooks/*/pages', (route) => {
    const name = new URL(route.request().url()).pathname.split('/').at(-2)!;
    calls.push(`pages ${name}`);
    return route.fulfill({ json: { pages: pages[name], truncated: false, skipped: [] } });
  });
  await page.route('**/ui/api/v1/threads?scope=project', (route) => {
    calls.push('requests');
    return fail ? route.abort('failed') : route.fulfill({ json: { threads: rows, has_more: false } });
  });
  return calls;
}
const allNotebooks = Object.keys(pages);
const emptyBoard = (page: Page) => page.getByRole('region', { name: 'No requests yet', exact: true });

test('matching titles keep both projects identifiable', async ({ page }, testInfo) => {
  await mockTickets(page, []);
  await mockTeam(page, { notebooks: ['launch', 'hiring'] });
  await page.route('**/ui/api/v1/folder/notebooks', route => route.fulfill({ json: { notebooks: ['launch', 'hiring'].map(name => ({ name, title: 'Welcome' })) } }));
  await signIn(page, testInfo);
  const links = group(page, 'Project notes').getByRole('link');
  await expect(links).toHaveText([/launch · Welcome/, /hiring · Welcome/]);
});

test('a new teammate sees the latest notebooks and requests of the team, and each link opens its own page', async ({ page }, testInfo) => {
  await mockTickets(page, []);
  await page.route('**/ui/api/v1/threads/t-1', (route) => route.fulfill({ json: { thread: teamRows.find((row) => row.id === 't-1'), read_only: true, jobs: [] } }));
  await mockTeam(page, { notebooks: allNotebooks, rows: teamRows });
  await signIn(page, testInfo);
  await expect(emptyBoard(page).getByRole('button', { name: 'New request' })).toBeVisible();
  // Newest change first, by the newest page in each notebook.
  await expect(group(page, 'Project notes').getByRole('link')).toHaveText(['Launch plan, 5m ago', 'Hiring notes, 3h ago', 'Team offsite, 2d ago']);
  await expect(group(page, 'Latest requests').getByRole('link')).toHaveText(['Write the welcome email, Working, BLBob Lee', 'Fix the menu on phones, Ready to review, CCClaude Code', 'Choose a colour for the banner, Todo']);
  await expect(group(page, 'Latest requests').getByRole('img')).toHaveCount(2);
  await expect(group(page, 'Latest requests').getByText('Bob Lee')).toBeVisible();
  await expect(group(page, 'Latest requests').getByText('Claude Code')).toBeVisible();
  await expect(group(page, 'Latest requests').getByRole('link').first().getByRole('img', { name: 'Bob Lee' })).toBeVisible();
  await expect(section(page).getByRole('button')).toHaveCount(0);

  await group(page, 'Latest requests').getByRole('link').first().press('Enter');
  await expect(page).toHaveURL(/#request\/t-1$/);
  await expect(page.getByRole('dialog').getByRole('heading', { name: 'Write the welcome email' })).toBeVisible();
  await page.goBack();
  await group(page, 'Project notes').getByRole('link').first().click();
  await expect(page).toHaveURL(/#notebook\/launch$/);
  await expect(page.getByRole('link', { name: 'new.md' })).toBeVisible();
});

test('one empty group is left out, and the lists are read once', async ({ page }, testInfo) => {
  let boardReads = 0;
  await mockTickets(page, []);
  await page.route('**/ui/api/v1/threads?limit=50', (route) => { boardReads++; return route.fallback(); });
  const calls = await mockTeam(page, { notebooks: ['hiring'], rows: [teamRows[0]] });
  await signIn(page, testInfo);
  await expect(section(page).getByRole('heading')).toHaveText(['Your team is working on', 'Project notes']);
  calls.length = 0;
  const before = boardReads;
  await expect.poll(() => boardReads, { timeout: 20_000 }).toBeGreaterThan(before + 1);
  expect(calls).toEqual([]);
  await expect(section(page)).toBeVisible();
});

for (const [name, team] of [['nothing to show', {}], ['lists that fail', { fail: true }]] as [string, Team][]) {
  test(`${name} leaves the empty board as it was`, async ({ page }, testInfo) => {
    await mockTickets(page, []);
    const calls = await mockTeam(page, team);
    await signIn(page, testInfo);
    await expect(emptyBoard(page)).toBeVisible();
    await expect.poll(() => calls).toEqual(expect.arrayContaining(['notebooks', 'requests']));
    await page.waitForLoadState('networkidle');
    await expect(section(page)).toHaveCount(0);
    await expect(page.locator('[data-message="error"]')).toHaveCount(0);
  });
}

test('the section goes away once the teammate has a request, and is not shown under Everyone', async ({ page }, testInfo) => {
  const state = await mockTickets(page, []);
  await mockTeam(page, { notebooks: ['hiring'], rows: teamRows });
  await signIn(page, testInfo);
  await expect(section(page)).toBeVisible();
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  await expect(section(page)).toHaveCount(0);
  await page.getByRole('button', { name: 'Mine', exact: true }).click();
  await expect(section(page)).toBeVisible();
  state.rows = [todoRow('own-1', 'My first request')];
  await expect(page.locator('[data-thread-id="own-1"]')).toBeVisible({ timeout: 15_000 });
  await expect(section(page)).toHaveCount(0);
});

test('an operator keeps the first steps and does not get the section', async ({ page }, testInfo) => {
  const { url, token } = JSON.parse(await readFile(dashboardRuntimeFile(testInfo), 'utf8')) as Runtime;
  await mockAISetup(page, { ready: true, repositories: ['local'] });
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [], has_more: false } }));
  const calls = await mockTeam(page, { rows: teamRows });
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Get started', exact: true })).toBeVisible();
  await page.waitForLoadState('networkidle');
  await expect(section(page)).toHaveCount(0);
  expect(calls).not.toContain('requests');
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`the section passes axe on a phone in ${colorScheme} mode, with 44px rows`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    await mockTickets(page, []);
    await mockTeam(page, { notebooks: allNotebooks, rows: teamRows });
    await signIn(page, testInfo);
    await expect(section(page).getByRole('link')).toHaveCount(6);
    for (const link of await section(page).getByRole('link').all()) expect((await link.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'best-practice']).include('.team-work').analyze()).violations).toEqual([]);
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  });
}
