import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { expect, reopen, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { visitPage } from './navigation.js';

// Everything: one list of requests, notebooks and notebook pages. The session, request, notebook and search routes
// are mocked so each order, filter and honest state is exact.
const hours = (count: number) => new Date(Date.now() - count * 3600_000).toISOString();
const days = (count: number) => hours(count * 24);
type Notebook = { name: string; title: string };
type NotebookPage = { file: string; title: string; hash: string; size: number; updated_at: string };
const renovation: Notebook[] = [{ name: 'home-reno', title: 'Home renovation' }, { name: 'shop', title: 'Shop plan' }];
const request = (id: string, title: string, state: string, project: string, updated: string, fields: Record<string, unknown> = {}) => ({
  id, task: title, title, status: state === 'todo' ? 'todo' : 'in_progress', state, mine: true, project, created_at: updated, updated_at: updated, ...fields,
});
const requests = [
  request('pay', 'Pay the plumber', 'needs_you', 'home-reno', hours(1), { status: 'needs_answer' }),
  request('roof', 'Check the roof quote', 'review', 'site', hours(2)),
  request('tiles', 'Order tiles', 'working', 'home-reno', hours(0.17), { assigned_agent: 'Claude Code' }),
  request('window', 'Plan the shop window', 'todo', 'shop', days(3), { owner: 'bob', owner_name: 'Bob Lee' }),
  request('login', 'Fix the login bug', 'done', 'site', days(5)),
];
const pages: Record<string, NotebookPage[]> = {
  'home-reno': [
    { file: 'plan.md', title: 'Renovation plan', hash: 'a', size: 10, updated_at: hours(3) },
    { file: 'budget.md', title: 'Kitchen budget', hash: 'b', size: 10, updated_at: hours(30) },
  ],
  shop: [{ file: 'windows.md', title: 'Window ideas', hash: 'c', size: 10, updated_at: hours(26) }],
};
const searchAnswers: Record<string, unknown[]> = {
  tiles: [{ notebook: 'home-reno', notebook_title: 'Home renovation', file: 'budget.md', title: 'Kitchen budget', snippet: 'Tiles for the kitchen cost 400.' }],
};
const requestTitles = ['Pay the plumber', 'Check the roof quote', 'Order tiles', 'Plan the shop window', 'Fix the login bug'];

type Options = {
  requests?: typeof requests;
  notebooks?: Notebook[];
  pages?: Record<string, NotebookPage[]>;
  list?: 'ok' | 'unavailable' | 'never';
  requestsHold?: Promise<void>;
  // The one notebook whose pages never answer.
  stuck?: string;
};

async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
}

// signIn signs in as an operator and mocks the session, request listing and notebook routes.
async function signIn(page: Page, options: Options = {}) {
  const runtime = await fixture();
  const all = options.requests ?? requests;
  const notebooks = options.notebooks ?? renovation;
  const source = options.pages ?? pages;
  const withSession = async (route: Route) => {
    try {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, role: 'operator', repositories: ['local', 'home-reno', 'shop', 'site'], folder_projects: ['home-reno', 'shop'] } });
    } catch (error) {
      if (!String(error).includes('disposed')) throw error;
    }
  };
  await page.route('**/ui/session', withSession);
  await page.route('**/ui/login', withSession);
  await page.route('**/ui/api/v1/goals**', (route: Route) => route.fulfill({ json: { goals: [] } }));
  // Every request listing is answered from the same mock; the operator's pages by before_sequence.
  await page.route((url: URL) => url.pathname === '/ui/api/v1/threads' && url.searchParams.has('limit'), async (route: Route) => {
    if (options.requestsHold) await options.requestsHold;
    const url = new URL(route.request().url());
    const before = Number(url.searchParams.get('before_sequence') ?? 0);
    const slice = all.slice(before, before + 100);
    return route.fulfill({ json: { threads: slice, has_more: before + 100 < all.length, next_sequence: before + 100, snapshot_sequence: 7 } });
  });
  await page.route((url: URL) => url.pathname.startsWith('/ui/api/v1/threads/'), (route: Route) => {
    const id = new URL(route.request().url()).pathname.split('/').pop()!;
    const thread = all.find((row) => row.id === id) ?? all[0];
    return route.fulfill({ json: { thread, jobs: [] } });
  });
  // One handler for every notebook route, so the newest registration does not hide the list or the pages.
  await page.route((url: URL) => url.pathname.startsWith('/ui/api/v1/folder/notebooks'), async (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '/search') {
      const q = new URL(route.request().url()).searchParams.get('q') ?? '';
      return route.fulfill({ json: { results: searchAnswers[q] ?? [], truncated: false } });
    }
    if (path === '' && route.request().method() === 'GET') {
      if (options.list === 'never') return new Promise<void>(() => {});
      if (options.list === 'unavailable') return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: 'No Worker is connected.' } } });
      return route.fulfill({ json: { notebooks } });
    }
    const pagesOf = /^\/([^/]+)\/pages$/.exec(path);
    if (pagesOf) {
      const name = decodeURIComponent(pagesOf[1]);
      if (name === options.stuck) return new Promise<void>(() => {});
      const listed = source[name] ?? [];
      return route.fulfill({ json: { pages: listed, truncated: listed.length >= 200, skipped: [] } });
    }
    return route.fulfill({ json: { hand_offs: [] } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // The pointer rests where Sign in was; move it off the list so a resting pointer does not hold the order.
  await page.mouse.move(0, 0);
  // On a phone the page links sit behind More, so either the bar or the sidebar shows that the shell is up.
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Everything', exact: true }).or(page.getByRole('button', { name: 'More', exact: true })).first()).toBeVisible();
}

const rows = (page: Page) => page.getByRole('list', { name: 'Everything', exact: true }).getByRole('listitem');
const titles = async (page: Page) => page.locator('.every-link').allTextContents();
const search = (page: Page) => page.getByRole('searchbox', { name: 'Search', exact: true });
const kindButton = (page: Page, name: string) => page.getByRole('group', { name: 'Kind', exact: true }).getByRole('button', { name, exact: true });
const projectTrigger = (page: Page) => page.locator('.every-project-field .select-trigger');
async function pickProject(page: Page, label: string) {
  await projectTrigger(page).click();
  await page.getByRole('listbox', { name: 'Project', exact: true }).getByRole('option', { name: label, exact: true }).click();
}

async function openEverything(page: Page, hash = '') {
  await page.goto(page.url().split('#')[0] + '#everything' + hash);
  await expect(page.getByRole('heading', { level: 1, name: 'Everything', exact: true })).toBeVisible();
}

test('Everything is the first page, and needs-you requests come first, then ready to review, then the newest', async ({ page }) => {
  await signIn(page);
  await visitPage(page, 'Everything');
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link').first()).toHaveText('Everything');
  await expect(rows(page)).toHaveCount(10);
  await expect.poll(() => titles(page)).toEqual([
    'Pay the plumber', 'Check the roof quote', 'Order tiles', 'Home renovation', 'Renovation plan',
    'Shop plan', 'Window ideas', 'Kitchen budget', 'Plan the shop window', 'Fix the login bug',
  ]);
  await expect(rows(page).first().getByRole('img', { name: 'Request: Needs you', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).getByRole('img', { name: 'Request: Ready to review', exact: true })).toBeVisible();
  await expect(rows(page).nth(3).getByRole('img', { name: 'Notebook', exact: true })).toBeVisible();
  await expect(rows(page).nth(4).getByRole('img', { name: 'Page', exact: true })).toBeVisible();
  expect(new URL(page.url()).hash).toBe('#everything');
});

test('every row names its project, and a row opens the thing it shows', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(rows(page).first().locator('.every-project')).toHaveText('Home renovation');
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
  await rows(page).first().getByRole('link', { name: 'Pay the plumber', exact: true }).click();
  await expect(page).toHaveURL(/#request\/pay$/);
  await openEverything(page);
  await rows(page).nth(3).getByRole('link', { name: 'Home renovation', exact: true }).click();
  await expect(page).toHaveURL(/#notebook\/home-reno$/);
});

test('the kind filter, the project filter and the title search each work alone and together', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await kindButton(page, 'Requests').click();
  await expect(page).toHaveURL(/#everything\?kind=request$/);
  await expect(kindButton(page, 'Requests')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => titles(page)).toEqual(['Pay the plumber', 'Check the roof quote', 'Order tiles', 'Plan the shop window', 'Fix the login bug']);

  await kindButton(page, 'All').click();
  await pickProject(page, 'Home renovation');
  await expect(page).toHaveURL(/#everything\?project=home-reno$/);
  await expect.poll(() => titles(page)).toEqual(['Pay the plumber', 'Order tiles', 'Home renovation', 'Renovation plan', 'Kitchen budget']);

  await kindButton(page, 'Pages').click();
  await expect(page).toHaveURL(/#everything\?project=home-reno&kind=page$/);
  await expect.poll(() => titles(page)).toEqual(['Renovation plan', 'Kitchen budget']);

  await kindButton(page, 'All').click();
  await pickProject(page, 'All projects');
  await search(page).fill('kitchen');
  await expect(page).toHaveURL(/#everything\?q=kitchen$/, { timeout: 5000 });
  await expect.poll(() => titles(page)).toEqual(['Kitchen budget']);
});

test('page text is searched too, so a page that matches its text shows', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await search(page).fill('tiles');
  await expect(page).toHaveURL(/#everything\?q=tiles$/, { timeout: 5000 });
  await expect(page.getByText('Searching page text…', { exact: true })).toHaveCount(0);
  await expect.poll(() => titles(page)).toEqual(['Order tiles', 'Kitchen budget']);
});

test('search, project and kind live in the address, so Back and a reload show the same view', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await kindButton(page, 'Notebooks').click();
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
  await expect.poll(() => titles(page)).toEqual(['Home renovation', 'Shop plan']);
  await page.goBack();
  await expect(page).toHaveURL(/#everything$/);
  await expect(kindButton(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  await page.goForward();
  await expect(kindButton(page, 'Notebooks')).toHaveAttribute('aria-pressed', 'true');
  await reopen(page);
  await expect(kindButton(page, 'Notebooks')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => titles(page)).toEqual(['Home renovation', 'Shop plan']);
});

test('an empty list says nothing yet, and not nothing found', async ({ page }) => {
  await signIn(page, { requests: [], notebooks: [], pages: {} });
  await openEverything(page);
  await expect(page.getByText('Nothing yet.', { exact: true })).toBeVisible();
  await expect(page.getByText('Nothing found.', { exact: true })).toHaveCount(0);
});

test('a search with no match says nothing was found', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await search(page).fill('zzzz');
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible({ timeout: 5000 });
});

test('requests show while the notebooks never answer, the note says loading, and then the list says it could not be read', async ({ page }) => {
  test.setTimeout(60000);
  await signIn(page, { list: 'never' });
  await openEverything(page);
  await expect(rows(page).first()).toBeVisible();
  await expect.poll(() => titles(page)).toEqual(requestTitles);
  await expect(page.getByText('Loading notebooks…', { exact: true })).toBeVisible();
  await expect(page.getByText('Notebooks could not be read.', { exact: true })).toBeVisible({ timeout: 25000 });
  await expect.poll(() => titles(page)).toEqual(requestTitles);
});

test('thirty notebooks load a few at a time, and the one that never answers does not hold up the rest', async ({ page }) => {
  test.setTimeout(90000);
  const bigNotebooks = Array.from({ length: 30 }, (_, index) => ({ name: `book-${index}`, title: `Book ${index}` }));
  const big = Object.fromEntries(bigNotebooks.map((notebook) => [notebook.name, Array.from({ length: 3 }, (__, number) => ({ file: `page-${number}.md`, title: `${notebook.title} page ${number}`, hash: 'x', size: 1, updated_at: hours(number + 1) }))]));
  await signIn(page, { notebooks: bigNotebooks, pages: big, stuck: 'book-7' });
  await openEverything(page, '?kind=notebook');
  expect(await titles(page)).toHaveLength(30);
  await openEverything(page, '?project=book-29&kind=page');
  await expect(page.getByText('Book 29 page 0', { exact: true })).toBeVisible();
  await expect(page.getByText('Pages of Book 7 could not be read.', { exact: true })).toBeVisible({ timeout: 40000 });
  await openEverything(page, '?project=book-7&kind=page');
  await expect(page.getByText('Nothing found in what loaded.', { exact: true })).toBeVisible({ timeout: 40000 });
});

test('a request list that has not answered shows loading rows, not an empty list', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { list: 'never', requestsHold: held });
  await openEverything(page);
  await expect(page.locator('.loading-rows')).toBeVisible();
  await expect(page.getByText('Nothing yet.', { exact: true })).toHaveCount(0);
  release();
  await expect(rows(page).first()).toBeVisible();
});

test('notebooks that cannot be read say so, and the requests still show', async ({ page }) => {
  await signIn(page, { list: 'unavailable' });
  await openEverything(page);
  await expect(page.getByText('Notebooks could not be read.', { exact: true })).toBeVisible({ timeout: 20000 });
  await expect(page.getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
  await expect.poll(() => titles(page)).toEqual(requestTitles);
});

test('a long list shows a page at a time and counts what is left, with 1,000 requests and 30 notebooks of 200 pages', async ({ page }) => {
  const many = Array.from({ length: 1000 }, (_, index) => request(`r${index}`, `Request ${String(index).padStart(4, '0')}`, 'working', 'home-reno', hours(index + 1)));
  const bigNotebooks = Array.from({ length: 30 }, (_, index) => ({ name: `book-${index}`, title: `Book ${index}` }));
  const big = Object.fromEntries(bigNotebooks.map((notebook) => [notebook.name, Array.from({ length: 200 }, (__, number) => ({ file: `page-${number}.md`, title: `${notebook.title} page ${number}`, hash: 'x', size: 1, updated_at: hours(number + 1) }))]));
  await signIn(page, { requests: many, notebooks: bigNotebooks, pages: big });
  await openEverything(page);
  await kindButton(page, 'Requests').click();
  await expect(page.getByText('Showing 100 of 1000', { exact: true })).toBeVisible({ timeout: 15000 });
  await page.getByRole('button', { name: 'Show more', exact: true }).click();
  await expect(page.getByText('Showing 200 of 1000', { exact: true })).toBeVisible();
  await kindButton(page, 'All').click();
  await expect(page.getByText('Showing 100 of 7030', { exact: true })).toBeVisible({ timeout: 15000 });
});

test('a phone shows the project under each title and does not scroll sideways', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await visitPage(page, 'Everything');
  await expect(rows(page)).toHaveCount(10);
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
  await expectNoHorizontalScroll(page);
  const found = await new AxeBuilder({ page }).include('.everything-page').withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(found.violations.map((violation) => violation.id)).toEqual([]);
});

test('each row has one mark: the status for a request, the kind for a notebook or page, and the requests above the rest are set apart', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(rows(page)).toHaveCount(10);
  for (const row of await rows(page).all()) await expect(row.locator('.every-mark')).toHaveCount(1);
  await expect(rows(page).first().getByRole('img', { name: 'Request: Needs you', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).getByRole('img', { name: 'Request: Ready to review', exact: true })).toBeVisible();
  await expect(rows(page).nth(3).getByRole('img', { name: 'Notebook', exact: true })).toBeVisible();
  await expect(rows(page).nth(4).getByRole('img', { name: 'Page', exact: true })).toBeVisible();
  await expect(rows(page).nth(5).getByRole('img', { name: 'Notebook', exact: true })).toBeVisible();
  await expect(page.locator('.every-spacer')).toHaveCount(0);
  await expect(rows(page).nth(2)).toHaveClass(/every-gap/);
  await expect(rows(page).nth(1)).not.toHaveClass(/every-gap/);
});

test('a request row shows its assignee as a face, and a request with no assignee shows none', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  const agentRow = page.locator('.every-row', { hasText: 'Order tiles' });
  await expect(agentRow.getByRole('img', { name: 'Claude Code', exact: true })).toHaveAttribute('data-kind', 'agent');
  const personRow = page.locator('.every-row', { hasText: 'Plan the shop window' });
  await expect(personRow.getByRole('img', { name: 'Bob Lee', exact: true })).toHaveAttribute('data-kind', 'person');
  await expect(page.locator('.every-row', { hasText: 'Pay the plumber' }).locator('.every-face')).toBeEmpty();
});

test('a notebook does not repeat its name as the project, and a page names its notebook', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(page.locator('.every-row[data-kind="notebook"]', { hasText: 'Home renovation' }).locator('.every-project')).toBeEmpty();
  await expect(page.locator('.every-row[data-kind="page"]', { hasText: 'Renovation plan' }).locator('.every-project')).toHaveText('Home renovation');
});

test('phone rows are one height, the title stays on one line with an ellipsis, and the project sits under it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await visitPage(page, 'Everything');
  await expect(rows(page)).toHaveCount(10);
  const heights = await rows(page).evaluateAll((items) => items.map((item) => Math.round(item.getBoundingClientRect().height)));
  expect(new Set(heights).size).toBe(1);
  expect(heights[0]).toBeGreaterThanOrEqual(54);
  expect(heights[0]).toBeLessThanOrEqual(58);
  const overflow = await page.locator('.every-link').first().evaluate((link) => getComputedStyle(link).textOverflow);
  expect(overflow).toBe('ellipsis');
  await expect(page.getByRole('link', { name: 'Plan the shop window', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
});

test('a list being read keeps its order while the pointer is over it, and sorts when the pointer leaves', async ({ page }) => {
  test.setTimeout(60000);
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { requestsHold: held });
  await openEverything(page);
  await expect.poll(() => titles(page)).toContain('Home renovation');
  await rows(page).first().hover();
  const first = (await titles(page))[0];
  release();
  await expect(page.getByRole('link', { name: 'Pay the plumber', exact: true })).toBeVisible();
  expect((await titles(page))[0]).toBe(first);
  await page.mouse.move(0, 0);
  await expect.poll(async () => (await titles(page))[0]).toBe('Pay the plumber');
});
