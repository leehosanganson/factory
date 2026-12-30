import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import type { Page, Request as PageRequest, Route } from '@playwright/test';
import { expect, reopen, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { visitPage } from './navigation.js';

// Everything: one list of requests, notebooks and notebook pages. The session, request, notebook and search routes
// are mocked so each order, filter and honest state is exact.
const hours = (count: number) => new Date(Date.now() - count * 3600_000).toISOString();
const minutes = (count: number) => new Date(Date.now() - count * 60_000).toISOString();
const days = (count: number) => hours(count * 24);
type Notebook = { name: string; title: string };
type NotebookPage = { file: string; title: string; hash: string; size: number; updated_at: string; type?: string };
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
  slate: [{ notebook: 'shop', notebook_title: 'Shop plan', file: 'roof.md', title: 'Roof', type: 'decision', snippet: 'We take slate.' }],
  tiles: [{ notebook: 'home-reno', notebook_title: 'Home renovation', file: 'budget.md', title: 'Kitchen budget', snippet: 'Tiles for the kitchen cost 400.' }],
};
test('asset cards remember the view and preview only visible pages', async ({ page }) => {
  const many = Array.from({ length: 40 }, (_, n) => ({ ...pages.shop[0], file: n + '.md', title: 'Note ' + n }));
  await signIn(page, { pages: { shop: many } });
  const reads: string[] = [];
  await page.route('**/shop/pages/*.md', route => {
    const file = route.request().url().split('/').pop()!;
    reads.push(file);
    return route.fulfill({ json: { page: many.find(item => item.file === file), content: 'Preview of ' + file } });
  });
  await visitPage(page, 'Assets');
  const pagesButton = kindButton(page, 'Notes');
  await expect(pagesButton).toHaveText('Notes');
  await pagesButton.click();
  await expect(pagesButton).toHaveText('Notes');
  await expect(pagesButton.locator('svg')).toHaveCount(0);
  await expect(pagesButton).toBeFocused();
  await expect(rows(page)).toHaveCount(40);
  expect(reads).toHaveLength(0);
  await page.getByRole('button', { name: 'Show cards' }).click();
  await expect(rows(page).first()).toContainText('Preview of');
  expect(reads.length).toBeLessThan(40);
  await rows(page).last().scrollIntoViewIfNeeded();
  await expect(rows(page).last()).toContainText('Preview of');
  await page.reload();
  await page.getByRole('button', { name: 'Show rows' }).click();
  await page.reload();
  await expect(page.getByRole('button', { name: 'Show rows' })).toHaveAttribute('aria-pressed', 'true');
});

const requestTitles = ['Pay the plumber', 'Check the roof quote', 'Order tiles', 'Plan the shop window', 'Fix the login bug'];

type Options = {
  requests?: typeof requests;
  notebooks?: Notebook[];
  pages?: Record<string, NotebookPage[]>;
  list?: 'ok' | 'unavailable' | 'never';
  requestsHold?: Promise<void>;
  // The one notebook whose pages never answer.
  stuck?: string;
  role?: 'operator' | 'submitter';
  person?: string;
  limited?: string[];
  // Requests: every call fails at once, or only the calls after the first page.
  requestsFail?: boolean;
  requestsFailAfterFirst?: boolean;
  // Page search: every call fails, or the answer says more pages may match.
  searchFails?: boolean;
  searchTruncated?: boolean;
  // Each page read waits this long, so reads overlap and can be counted.
  pageDelayMs?: number;
  // Counts the page reads the server has open at once, a read being open until it is answered.
  counter?: { open: number; most: number };
  // The pages of this notebook wait until the promise resolves.
  heldNotebook?: { name: string; release: Promise<void> };
  // Every request listing call, in order, for the paging checks.
  listing?: { scope: string; cursor: string | null }[];
};

async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
}

// answer fulfils a route, and does nothing when the page has already gone away.
function answer(route: Route, options: Parameters<Route['fulfill']>[0] = {}) {
  return route.fulfill(options).catch(() => undefined);
}

// trackNotebookCalls counts the notebook calls that are open at once, and every call started.
function trackNotebookCalls(page: Page) {
  const open = new Set<PageRequest>();
  const calls = { started: [] as string[], most: 0, open };
  const isNotebook = (request: PageRequest) => request.url().includes('/ui/api/v1/folder/notebooks');
  page.on('request', (request) => {
    if (!isNotebook(request)) return;
    calls.started.push(request.url());
    open.add(request);
    calls.most = Math.max(calls.most, open.size);
  });
  const close = (request: PageRequest) => { if (isNotebook(request)) open.delete(request); };
  page.on('requestfinished', close);
  page.on('requestfailed', close);
  return calls;
}

// mockApi mocks the session, request listing and notebook routes. Routes added later take precedence, so a later call
// replaces the answers of an earlier one.
async function mockApi(page: Page, options: Options = {}) {
  await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [] } }));
  const all = options.requests ?? requests;
  const notebooks = options.notebooks ?? renovation;
  const source = options.pages ?? pages;
  const withSession = async (route: Route) => {
    try {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, role: options.role ?? 'operator', principal_id: options.person ?? 'anson', repositories: ['local', 'home-reno', 'shop', 'site'], folder_projects: ['home-reno', 'shop'], limited_projects: options.limited ?? [] } });
    } catch (error) {
      if (!String(error).includes('disposed')) throw error;
    }
  };
  await page.route('**/ui/session', withSession);
  await page.route('**/ui/login', withSession);
  await page.route('**/ui/api/v1/goals**', (route: Route) => answer(route, { json: { goals: [] } }));
  // Every request listing is answered from the same mock; the operator's pages by before_sequence, a submitter's by cursor.
  await page.route((url: URL) => url.pathname === '/ui/api/v1/threads' && url.searchParams.has('limit'), async (route: Route) => {
    const url = new URL(route.request().url());
    const scope = url.searchParams.get('scope') ?? '';
    const cursor = url.searchParams.get('cursor');
    options.listing?.push({ scope, cursor });
    if (options.requestsHold) await options.requestsHold;
    if (options.requestsFail) return answer(route, { status: 500, json: { error: { code: 'internal', message: 'Requests are down.' } } });
    if (options.role === 'submitter') {
      if (scope === 'project') return answer(route, { json: { threads: [], has_more: false } });
      if (!cursor) return answer(route, { json: { threads: all.slice(0, 2), has_more: true, next_cursor: 'page-2' } });
      return answer(route, { json: { threads: all.slice(2), has_more: false } });
    }
    const before = Number(url.searchParams.get('before_sequence') ?? 0);
    if (options.requestsFailAfterFirst && before > 0) return answer(route, { status: 500, json: { error: { code: 'internal', message: 'Requests are down.' } } });
    const slice = all.slice(before, before + 100);
    const more = options.requestsFailAfterFirst ? true : before + 100 < all.length;
    return answer(route, { json: { threads: slice, has_more: more, next_sequence: before + 100, snapshot_sequence: 7 } });
  });
  await page.route((url: URL) => url.pathname.startsWith('/ui/api/v1/threads/'), (route: Route) => {
    const id = new URL(route.request().url()).pathname.split('/').pop()!;
    const thread = all.find((row) => row.id === id) ?? all[0];
    return answer(route, { json: { thread, jobs: [] } });
  });
  // One handler for every notebook route, so the newest registration does not hide the list or the pages.
  await page.route((url: URL) => url.pathname.startsWith('/ui/api/v1/folder/notebooks'), async (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '/search') {
      if (options.searchFails) return answer(route, { status: 500, json: { error: { code: 'internal', message: 'Search is down.' } } });
      const q = new URL(route.request().url()).searchParams.get('q') ?? '';
      return answer(route, { json: { results: searchAnswers[q] ?? [], truncated: options.searchTruncated ?? false } });
    }
    if (path === '' && route.request().method() === 'GET') {
      if (options.list === 'never') return new Promise<void>(() => {});
      if (options.list === 'unavailable') return answer(route, { status: 503, json: { error: { code: 'notebook_unavailable', message: 'No Worker is connected.' } } });
      return answer(route, { json: { notebooks } });
    }
    const pagesOf = /^\/([^/]+)\/pages$/.exec(path);
    if (pagesOf) {
      const name = decodeURIComponent(pagesOf[1]);
      if (name === options.stuck) return new Promise<void>(() => {});
      if (options.heldNotebook?.name === name) await options.heldNotebook.release;
      const counter = options.counter;
      if (counter) { counter.open += 1; counter.most = Math.max(counter.most, counter.open); }
      if (options.pageDelayMs) await new Promise((done) => setTimeout(done, options.pageDelayMs));
      const listed = source[name] ?? [];
      const reply = answer(route, { json: { pages: listed, truncated: listed.length >= 200, skipped: [] } });
      if (counter) counter.open -= 1;
      return reply;
    }
    return answer(route, { json: { hand_offs: [] } });
  });
}

// signIn signs in and mocks the session, request listing and notebook routes.
async function signIn(page: Page, options: Options = {}) {
  const runtime = await fixture();
  await mockApi(page, options);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // The pointer rests where Sign in was; move it off the list so a resting pointer does not hold the order.
  await page.mouse.move(0, 0);
  await shellUp(page);
}

// shellUp waits until the app shell shows. On a phone the page links sit behind More, so either shows it is up.
async function shellUp(page: Page) {
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Assets', exact: true }).or(page.getByRole('button', { name: 'More', exact: true })).first()).toBeVisible();
}

// reloadWith mocks the notebook routes again and loads the page afresh, so the notebook list is read again.
async function reloadWith(page: Page, options: Options) {
  await mockApi(page, options);
  await page.goto((await fixture()).url);
  await shellUp(page);
}

const rows = (page: Page) => page.getByRole('list', { name: 'Assets', exact: true }).getByRole('listitem');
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
  await expect(page.getByRole('heading', { level: 1, name: 'Assets', exact: true })).toBeVisible();
}

test('the assets alias keeps filters and tells same-named notebooks apart', async ({ page }) => {
  const welcome = { ...pages.shop[0], title: 'Welcome' };
  await signIn(page, { notebooks: renovation.map(book => ({ ...book, title: 'Welcome' })), pages: { shop: [welcome], 'home-reno': [welcome] } });
  await page.goto(page.url().split('#')[0] + '#assets?kind=note');
  await expect(rows(page)).toHaveCount(2);
  await expect(page.locator('.every-project')).toHaveText([/Welcome \(.+\)/, /Welcome \(.+\)/]);
  expect((await page.locator('.every-project').allTextContents()).sort()).toEqual(['Welcome (home-reno)', 'Welcome (shop)']);
});

test('on a desktop every kind of row names its project at the same place', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await signIn(page, { notebooks: renovation.map(book => ({ ...book, title: 'Welcome' })), pages: { shop: pages.shop } });
  await openEverything(page);
  for (const kind of ['request', 'page', 'notebook']) await expect(page.locator(`.every-row[data-kind="${kind}"] .every-project`).first()).toBeVisible();
  const starts = await page.locator('.every-project').evaluateAll(all => all.map(one => Math.round(one.getBoundingClientRect().x)));
  expect(new Set(starts).size).toBe(1);
});

test('desktop makes room for longer project names', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await signIn(page, { notebooks: [{ name: 'shop', title: 'Shop plan and retail operations' }] });
  await openEverything(page);
  const name = rows(page).filter({ hasText: 'Window ideas' }).locator('.every-project-name');
  await expect(name).toHaveText('Shop plan and retail operations');
  expect(await name.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

test('cards show their identity before text, read two at once and use search snippets', async ({ page }) => {
  const many = Array.from({ length: 20 }, (_, n) => ({ ...pages.shop[0], file: n + '.md', title: 'Plan ' + n, updated_at: minutes(n) }));
  await signIn(page, { pages: { shop: many, 'home-reno': pages['home-reno'] } });
  const reads: string[] = [];
  await page.route('**/pages/*.md', route => { reads.push(route.request().url().split('/').pop()!); });
  await openEverything(page, '?kind=note');
  await expect(rows(page)).toHaveCount(22);
  await page.getByRole('button', { name: 'Show cards' }).click();
  await expect(rows(page).first().getByRole('img', { name: 'Note' })).toBeVisible();
  await expect(rows(page).first().getByRole('link')).toHaveText('Plan 0');
  await expect.poll(() => reads).toEqual(['0.md', '1.md']);
  await search(page).fill('tiles');
  await expect(rows(page)).toContainText(['Tiles for the kitchen cost 400.']);
});

test('a late list error leaves the first link in place and ends the loading announcement', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>(done => { release = done; });
  await signIn(page, { requestsHold: held, requestsFail: true });
  await openEverything(page);
  await expect(page.locator('[data-announcer="polite"]')).toHaveText('Loading assets.');
  const top = (await rows(page).first().boundingBox())!.y;
  release();
  await expect(page.locator('.every-error')).toBeVisible();
  await expect(page.locator('[data-announcer="polite"]')).toHaveText('3 assets.');
  expect((await rows(page).first().boundingBox())!.y).toBe(top);
});

test('Assets lists needs-you requests come first, then ready to review, then the newest', async ({ page }) => {
  await signIn(page);
  await visitPage(page, 'Assets');
  await expect(rows(page)).toHaveCount(8);
  await expect.poll(() => titles(page)).toEqual([
    'Pay the plumber', 'Check the roof quote', 'Order tiles', 'Renovation plan',
    'Window ideas', 'Kitchen budget', 'Plan the shop window', 'Fix the login bug',
  ]);
  await expect(rows(page).first().getByRole('img', { name: 'Ticket: Needs you', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).getByRole('img', { name: 'Ticket: Ready to review', exact: true })).toBeVisible();
  await expect(rows(page).nth(4).getByRole('img', { name: 'Note', exact: true })).toBeVisible();
  expect(new URL(page.url()).hash).toBe('#everything');
});

test('a page shows its type, also when only the search found it', async ({ page }) => {
  await signIn(page, {
    pages: { ...pages, 'home-reno': pages['home-reno'].map((item, i) => ({ ...item, type: i ? 'research' : 'decision' })) },
  });
  await openEverything(page);
  await expect(rows(page).filter({ hasText: 'Renovation plan' }).getByRole('img', { name: 'Decision', exact: true })).toBeVisible();
  await expect(rows(page).filter({ hasText: 'Kitchen budget' }).getByRole('img', { name: 'Research', exact: true })).toBeVisible();
  await expect(rows(page).filter({ hasText: 'Window ideas' }).getByRole('img', { name: 'Note', exact: true })).toBeVisible();
  await search(page).fill('slate');
  await expect(rows(page).filter({ hasText: 'Roof' }).getByRole('img', { name: 'Decision', exact: true })).toBeVisible();
});

test('All keeps empty notebooks and search can still find a populated notebook', async ({ page }) => {
  await signIn(page, { pages: { shop: pages.shop } });
  await openEverything(page);
  await expect(page.locator('.every-row[data-kind="page"] .every-project')).toHaveText('Shop plan');
  await expect(page.locator('[data-kind="notebook"] .every-link')).toHaveText('Home renovation');
  await search(page).fill('shop plan');
  await expect(page.locator('[data-kind="notebook"] .every-link')).toHaveText('Shop plan');
});

test('legacy page links select all three types and notebook cards preview them on both surfaces', async ({ page }) => {
  await signIn(page, { pages: { ...pages, shop: ['decision', 'research'].map(type => ({ ...pages.shop[0], type, title: type, file: type + '.md' })) } });
  await openEverything(page, '?kind=page');
  for (const label of ['Notes', 'Decisions', 'Research']) await expect(kindButton(page, label)).toHaveAttribute('aria-pressed', 'true');
  await expect(rows(page)).toHaveCount(4);
  await kindButton(page, 'Decisions').click();
  await expect(page.locator('.every-link')).toHaveText(['decision']);
  await kindButton(page, 'Research').click();
  await expect(page.locator('.every-link')).toHaveText(['research']);
  await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
  await openEverything(page, '?kind=notebook');
  await page.getByRole('button', { name: 'Show cards' }).click();
  const lines = page.locator('.asset-card').filter({ hasText: 'Shop plan' }).locator('.book-contents > div');
  await expect(lines).toHaveText(['decision', 'research']);
  await expect(lines.first().getByRole('img', { name: 'Decision' })).toBeVisible();
});

test('every row names its project, and a row opens the thing it shows', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(rows(page).first().locator('.every-project')).toHaveText('Home renovation');
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
  await rows(page).first().getByRole('link', { name: 'Pay the plumber', exact: true }).click();
  await expect(page).toHaveURL(/#request\/pay$/);
  await openEverything(page);
  await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
  await openEverything(page, '?kind=notebook');
  await rows(page).first().getByRole('link', { name: 'Home renovation', exact: true }).click();
  await expect(page).toHaveURL(/#notebook\/home-reno$/);
});

test('the kind filter, the project filter and the title search each work alone and together', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await kindButton(page, 'Tickets').click();
  await expect(page).toHaveURL(/#everything\?kind=request$/);
  await expect(kindButton(page, 'Tickets')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => titles(page)).toEqual(['Pay the plumber', 'Check the roof quote', 'Order tiles', 'Plan the shop window', 'Fix the login bug']);

  await kindButton(page, 'All').click();
  await pickProject(page, 'Home renovation');
  await expect(page).toHaveURL(/#everything\?project=home-reno$/);
  await expect.poll(() => titles(page)).toEqual(['Pay the plumber', 'Order tiles', 'Renovation plan', 'Kitchen budget']);

  await kindButton(page, 'Notes').click();
  await expect(page).toHaveURL(/#everything\?project=home-reno&kind=note$/);
  await expect.poll(() => titles(page)).toEqual(['Renovation plan', 'Kitchen budget']);

  await kindButton(page, 'All').click();
  await pickProject(page, 'All projects');
  await search(page).fill('kitchen');
  await expect(page).toHaveURL(/#everything\?q=kitchen$/, { timeout: 5000 });
  await expect.poll(() => titles(page)).toEqual(['Kitchen budget']);
});

test('a scoped search marks a literal title match without repeating the folder', async ({ page }) => {
  await signIn(page);
  await openEverything(page, '?project=home-reno&q=PLAN');
  await expect(page.locator('.every-link mark')).toHaveText('plan');
  await expect(page.getByRole('link', { name: 'Renovation plan', exact: true })).toBeVisible();
  await expect(page.locator('.every-project')).toHaveCount(0);
});

test('page text is searched too, so a page that matches its text shows', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await search(page).fill('tiles');
  await expect(page).toHaveURL(/#everything\?q=tiles$/, { timeout: 5000 });
  await expect(page.locator('.loading-rows')).toHaveCount(0);
  await expect.poll(() => titles(page)).toEqual(['Order tiles', 'Kitchen budget']);
});

test('search, project and kind live in the address, so Back and a reload show the same view', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
  await openEverything(page, '?kind=notebook');
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
  await expect.poll(() => titles(page)).toEqual(['Home renovation', 'Shop plan']);
  await page.goBack();
  await expect(page).toHaveURL(/#everything$/);
  await expect(kindButton(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  await page.goForward();
  await expect(kindButton(page, 'Notes by project')).toHaveAttribute('aria-pressed', 'true');
  await reopen(page);
  await expect(kindButton(page, 'Notes by project')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => titles(page)).toEqual(['Home renovation', 'Shop plan']);
});

test('Back after searching goes to the page before the search, not through each letter', async ({ page }) => {
  await signIn(page);
  await visitPage(page, 'Board');
  await visitPage(page, 'Assets');
  await search(page).pressSequentially('kitchen', { delay: 40 });
  await expect(page).toHaveURL(/#everything\?q=kitchen$/, { timeout: 5000 });
  await page.goBack();
  await expect(page).not.toHaveURL(/everything/);
  await expect(page).not.toHaveURL(/q=/);
});
test('an empty list says nothing yet, and offers New ticket', async ({ page }) => {
  await signIn(page, { requests: [], notebooks: [], pages: {} });
  await openEverything(page);
  await expect(page.getByText('Nothing yet.', { exact: true })).toBeVisible();
  await expect(page.getByText('Nothing found.', { exact: true })).toHaveCount(0);
  await expect(page.locator('.every-empty').getByRole('button')).toHaveCount(1);
  await page.locator('.every-empty').getByRole('button', { name: 'New ticket', exact: true }).click();
  await expect(page.getByRole('dialog').first()).toBeVisible();
});

test('the notebook filter with no notebook offers New notebook, which opens the form', async ({ page }) => {
  await signIn(page, { notebooks: [], pages: {} });
  await openEverything(page, '?kind=notebook');
  await expect(page.getByText('Nothing yet.', { exact: true })).toBeVisible();
  await page.locator('.every-empty').getByRole('button', { name: 'Start notes', exact: true }).click();
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
  await expect(page.getByRole('heading', { name: 'Start notes', exact: true })).toBeVisible();
});

test('a search with no match says nothing was found, and Clear empties the search, kind and project', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await search(page).fill('zzzz');
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible({ timeout: 5000 });
  await expect(page.locator('.every-empty').getByRole('button')).toHaveCount(1);
  await page.locator('.every-empty').getByRole('button', { name: 'Clear', exact: true }).click();
  await expect(page).toHaveURL(/#everything$/);
  await expect(search(page)).toHaveValue('');
  await expect.poll(() => titles(page)).toEqual(['Pay the plumber', 'Check the roof quote', 'Order tiles', 'Renovation plan', 'Window ideas', 'Kitchen budget', 'Plan the shop window', 'Fix the login bug']);
  // Clear is a history entry, so Back returns to the search.
  await page.goBack();
  await expect(page).toHaveURL(/q=zzzz$/);
  await expect(search(page)).toHaveValue('zzzz');
});

test('requests show while the notebooks never answer, loading rows stand under them, and then the list says it could not be read', async ({ page }) => {
  test.setTimeout(60000);
  await signIn(page, { list: 'never' });
  await openEverything(page);
  await expect(rows(page).first()).toBeVisible();
  await expect.poll(() => titles(page)).toEqual(requestTitles);
  await expect(page.locator('.every-list + .loading-rows')).toBeVisible();
  await expect(page.getByText('Notes could not be read.', { exact: true })).toBeVisible({ timeout: 25000 });
  await expect.poll(() => titles(page)).toEqual(requestTitles);
});

test('thirty notebooks load a few at a time, and the one that never answers does not hold up the rest', async ({ page }) => {
  test.setTimeout(120000);
  const bigNotebooks = Array.from({ length: 30 }, (_, index) => ({ name: `book-${index}`, title: `Book ${index}` }));
  const big = Object.fromEntries(bigNotebooks.map((notebook) => [notebook.name, Array.from({ length: 3 }, (__, number) => ({ file: `page-${number}.md`, title: `${notebook.title} page ${number}`, hash: 'x', size: 1, updated_at: hours(number + 1) }))]));
  // Every read answers after a short wait. The server never has more than three reads open at once.
  const counter = { open: 0, most: 0 };
  await signIn(page, { notebooks: bigNotebooks, pages: big, pageDelayMs: 300, counter });
  await openEverything(page, '?kind=page');
  await expect.poll(async () => (await titles(page)).length).toBe(90);
  expect(counter.most).toBe(3);
  // One notebook never answers; the other 29 still show, and it is named as unread.
  await reloadWith(page, { notebooks: bigNotebooks, pages: big, stuck: 'book-7' });
  await openEverything(page, '?kind=notebook');
  await expect.poll(async () => (await titles(page)).length).toBe(30);
  await openEverything(page, '?project=book-29&kind=page');
  await expect(page.getByText('Book 29 page 0', { exact: true })).toBeVisible();
  await expect(page.getByText('Pages of Book 7 could not be read.', { exact: true })).toBeVisible({ timeout: 40000 });
  await openEverything(page, '?project=book-7&kind=page');
  await expect(page.getByText('Nothing found in what loaded.', { exact: true })).toBeVisible({ timeout: 40000 });
});
test('leaving the page stops reading notebooks, so no call starts after it is left', async ({ page }) => {
  test.setTimeout(60000);
  const bigNotebooks = Array.from({ length: 30 }, (_, index) => ({ name: `book-${index}`, title: `Book ${index}` }));
  const big = Object.fromEntries(bigNotebooks.map((notebook) => [notebook.name, [{ file: 'one.md', title: `${notebook.title} one`, hash: 'x', size: 1, updated_at: hours(1) }]]));
  await signIn(page, { notebooks: bigNotebooks, pages: big, pageDelayMs: 1000 });
  const calls = trackNotebookCalls(page);
  await openEverything(page, '?kind=page');
  await expect.poll(() => calls.started.length).toBeGreaterThanOrEqual(3);
  await page.evaluate(() => { window.location.hash = '#requests'; });
  // Calls already sent may finish; none may start after the page is left.
  await page.waitForTimeout(500);
  const leftAt = calls.started.length;
  await page.waitForTimeout(3000);
  expect(calls.started.length).toBe(leftAt);
  expect(leftAt).toBeLessThan(31);
});

for (const width of [1280, 390]) test(`a row opens when the list finishes loading between press and release, at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { requestsHold: held });
  await openEverything(page, '?kind=notebook');
  const row = rows(page).getByRole('link', { name: 'Shop plan', exact: true });
  await expect(page.locator('.loading-rows')).toBeVisible();
  const { x, y, height } = (await row.boundingBox())!;
  await page.mouse.move(x + 8, y + height - 3);
  await page.mouse.down();
  release();
  await expect(page.locator('.loading-rows')).toHaveCount(0);
  expect((await row.boundingBox())!.y).toBe(y);
  await page.mouse.up();
  await expect(page).toHaveURL(/#notebook\/shop$/);
});

test('a request list that has not answered shows loading rows, not an empty list', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { list: 'never', requestsHold: held });
  await openEverything(page);
  await expect(page.locator('.loading-rows')).toBeVisible();
  await expect(page.locator('[data-announcer="polite"]')).toHaveText('Loading assets.');
  await expect(page.getByText('Nothing yet.', { exact: true })).toHaveCount(0);
  release();
  await expect(rows(page).first()).toBeVisible();
});

test('requests that fail say so, with a retry, and notebooks still show', async ({ page }) => {
  await signIn(page, { requestsFail: true });
  await openEverything(page);
  await expect(page.getByText('Tickets could not be loaded.', { exact: true })).toBeVisible();
  await expect(page.locator('.every-notes').getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
  await expect.poll(() => titles(page)).toEqual(['Renovation plan', 'Window ideas', 'Kitchen budget']);
});

test('requests partly read say the list is not complete, and keep what was read', async ({ page }) => {
  await signIn(page, { requestsFailAfterFirst: true });
  await openEverything(page);
  await expect(page.getByText('Some tickets could not be loaded. This list is not complete.', { exact: true })).toBeVisible({ timeout: 10000 });
  await expect.poll(() => titles(page)).toContain('Pay the plumber');
});

test('a page search that fails says so, with a retry', async ({ page }) => {
  await signIn(page, { searchFails: true });
  await openEverything(page);
  await search(page).fill('tiles');
  await expect(page.getByText('Page text could not be searched.', { exact: true })).toBeVisible({ timeout: 5000 });
  await expect(page.locator('.every-notes').getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
});

test('a page search cut short says more pages may match', async ({ page }) => {
  await signIn(page, { searchTruncated: true });
  await openEverything(page);
  await search(page).fill('tiles');
  await expect(page.getByText('More pages may match. Try a longer search.', { exact: true })).toBeVisible({ timeout: 5000 });
});

test('a submitter reads requests by cursor, and reads shared projects with their own scope', async ({ page }) => {
  const listing: { scope: string; cursor: string | null }[] = [];
  await signIn(page, { role: 'submitter', listing });
  await openEverything(page);
  await expect(rows(page)).toHaveCount(8);
  await expect.poll(() => titles(page)).toContain('Fix the login bug');
  expect(listing).toEqual(expect.arrayContaining([
    { scope: '', cursor: null },
    { scope: '', cursor: 'page-2' },
    { scope: 'project', cursor: null },
  ]));
});

test('an address with a project not in the list shows that project as the filter, never All projects', async ({ page }) => {
  await signIn(page);
  await openEverything(page, '?project=ghost-project');
  await expect(projectTrigger(page)).toContainText('ghost-project');
  await expect(page.locator('.every-project-field')).toHaveClass(/filtered/);
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible({ timeout: 5000 });
  await expect(page.getByRole('button', { name: 'Project', exact: true })).toBeVisible();
});

test('the mark stays on the searched letters in any language', async ({ page }) => {
  const names = ['İstanbul plan', 'İ 😀 plan', 'a.b (plan)* c', '<b>plan</b>'];
  await signIn(page, { requests: names.map((title, i) => request(`t${i}`, title, 'todo', 'home-reno', hours(i + 1))) as typeof requests, notebooks: [], pages: {} });
  await openEverything(page, '?q=plan');
  await expect(page.locator('.every-link')).toHaveText(names);
  await expect(page.locator('.every-link mark')).toHaveText(['plan', 'plan', 'plan', 'plan']);
  for (const [term, marked] of [['😀', '😀'], ['(plan)*', '(plan)*'], ['<B>', '<b>'], ['istan', undefined]] as const) {
    await search(page).fill(term);
    await expect(page.locator('.every-link')).toHaveCount(marked ? 1 : 0);
    if (marked) await expect(page.locator('.every-link mark')).toHaveText(marked);
  }
});

test('odd and hostile addresses show what they can and never run markup', async ({ page }) => {
  let dialogs = 0;
  page.on('dialog', (dialog) => { dialogs += 1; void dialog.dismiss(); });
  await signIn(page);
  const hostileProject = '<img src=x onerror="window.__ran=1">';
  await openEverything(page, `?kind=bogus&project=${encodeURIComponent(hostileProject)}&q=${encodeURIComponent('<b>tiles</b>')}`);
  await expect(kindButton(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  await expect(projectTrigger(page)).toContainText(hostileProject);
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible({ timeout: 5000 });
  expect(await page.evaluate(() => (window as unknown as { __ran?: number }).__ran)).toBeUndefined();
  expect(await page.locator('img[src="x"]').count()).toBe(0);
  expect(dialogs).toBe(0);
});

test('a search longer than 200 characters is refused, not sent, and says so', async ({ page }) => {
  const sent: string[] = [];
  await signIn(page);
  page.on('request', (request) => { if (request.url().includes('/folder/notebooks/search')) sent.push(request.url()); });
  await openEverything(page, `?q=${'a'.repeat(5000)}`);
  await expect(page.getByText('Use up to 200 characters to search pages.', { exact: true })).toBeVisible();
  await expect(page.getByText('Nothing found.', { exact: true })).toBeVisible();
  await page.waitForTimeout(400);
  expect(sent).toHaveLength(0);
});

test('a signed-out person and another person signing in see none of the first person\'s rows', async ({ page }) => {
  await signIn(page, { person: 'anson' });
  await openEverything(page);
  await expect(page.getByRole('link', { name: 'Pay the plumber', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  const bea = [request('bea-1', 'Bea task', 'todo', 'site', hours(1))];
  await signIn(page, { person: 'bea', requests: bea, notebooks: [], pages: {} });
  await openEverything(page);
  await expect.poll(() => titles(page)).toEqual(['Bea task']);
  await expect(page.getByRole('link', { name: 'Pay the plumber', exact: true })).toHaveCount(0);
});

test('each row has one mark: the status for a request, the kind for a notebook or page, and the requests above the rest are set apart', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(rows(page)).toHaveCount(8);
  for (const row of await rows(page).all()) await expect(row.locator('.every-mark')).toHaveCount(1);
  await expect(rows(page).first().getByRole('img', { name: 'Ticket: Needs you', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).getByRole('img', { name: 'Ticket: Ready to review', exact: true })).toBeVisible();
  await expect(rows(page).nth(4).getByRole('img', { name: 'Note', exact: true })).toBeVisible();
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
  await expect(page.locator('.every-row[data-kind="page"]', { hasText: 'Renovation plan' }).locator('.every-project')).toHaveText('Home renovation');
});

test('a limited project shows its lock beside its name on a row', async ({ page }) => {
  await signIn(page, { limited: ['site'] });
  await openEverything(page);
  const roof = page.locator('.every-row', { hasText: 'Check the roof quote' });
  await expect(roof.locator('.every-project .project-lock')).toBeVisible();
  await expect(page.locator('.every-row', { hasText: 'Pay the plumber' }).locator('.project-lock')).toHaveCount(0);
});

test('the time ends on the same edge as the row rule, and a ten-minute time reads as minutes', async ({ page }) => {
  await signIn(page, { requests: [request('ten', 'Ten minutes', 'working', 'site', minutes(10))] });
  await openEverything(page);
  const row = page.locator('.every-row', { hasText: 'Ten minutes' });
  await expect(row.locator('.every-time')).toHaveText(/^\d+m$/);
  const edges = await row.evaluate((item) => {
    const time = item.querySelector('.every-time')!.getBoundingClientRect();
    const line = item.getBoundingClientRect();
    return { time: time.right, line: line.right };
  });
  expect(Math.abs(edges.time - edges.line)).toBeLessThan(1);
});

for (const width of [1280, 390]) test(`an old row says its day or its month, clear of the face, at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await page.clock.setFixedTime(new Date('2026-07-15T12:00:00Z'));
  await signIn(page, { requests: [
    request('now', 'This year', 'working', 'site', '2026-02-28T12:00:00Z', { assigned_agent: 'Claude Code' }),
    request('before', 'Last year', 'todo', 'site', '2025-09-28T12:00:00Z', { owner: 'bob', owner_name: 'Bob Lee' }),
  ] });
  await openEverything(page);
  for (const [title, words] of [['This year', 'Feb 28'], ['Last year', 'Sep 2025']]) {
    const row = page.locator('.every-row', { hasText: title });
    await expect(row.locator('.every-time')).toHaveText(words);
    await expect(row.locator('.every-time')).toHaveAttribute('title', title === 'This year' ? /2026/ : /2025/);
    const { face, text, end, line } = await row.evaluate(item => {
      const range = document.createRange();
      range.selectNodeContents(item.querySelector('.every-time')!);
      const { left, right } = range.getBoundingClientRect();
      return { face: item.querySelector('.every-face > *')!.getBoundingClientRect().right, text: left, end: right, line: item.getBoundingClientRect().right };
    });
    expect(text, title).toBeGreaterThanOrEqual(face);
    expect(end, title).toBeLessThanOrEqual(line + 1);
  }
  await expectNoHorizontalScroll(page);
});

test('a notebook row whose title equals its project shows no project text', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
  await openEverything(page, '?kind=notebook');
  await expect(page.locator('.every-row[data-kind="notebook"]', { hasText: 'Shop plan' }).locator('.every-project')).toHaveCount(0);
});

test('phone rows are one height, the title stays on one line with an ellipsis, and the project sits under it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await visitPage(page, 'Assets');
  await expect(rows(page)).toHaveCount(8);
  const heights = await rows(page).evaluateAll((items) => items.map((item) => Math.round(item.getBoundingClientRect().height)));
  expect(new Set(heights).size).toBe(1);
  expect(heights[0]).toBeGreaterThanOrEqual(54);
  expect(heights[0]).toBeLessThanOrEqual(58);
  const overflow = await page.locator('.every-link').first().evaluate((link) => getComputedStyle(link).textOverflow);
  expect(overflow).toBe('ellipsis');
  await expect(page.getByRole('link', { name: 'Plan the shop window', exact: true })).toBeVisible();
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
});

test('phone rows centre their text: a title with a project sits in the middle, and a title alone is centred too', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await visitPage(page, 'Assets');
  await expect(rows(page)).toHaveCount(8);
  const withProject = await rows(page).filter({ hasText: 'Pay the plumber' }).first().evaluate((row) => {
    const box = row.getBoundingClientRect();
    const link = row.querySelector('.every-link')!.getBoundingClientRect();
    const project = row.querySelector('.every-project')!.getBoundingClientRect();
    return { above: link.top - box.top, below: box.bottom - project.bottom };
  });
  // The title's space above and the project's space below are the same, so the pair sits in the middle of the row.
  expect(Math.abs(withProject.above - withProject.below)).toBeLessThan(2);
  await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
  await openEverything(page, '?kind=notebook');
  const alone = await page.locator('.every-row[data-kind="notebook"]').first().evaluate((row) => {
    const box = row.getBoundingClientRect();
    const link = row.querySelector('.every-link')!.getBoundingClientRect();
    return { above: link.top - box.top, below: box.bottom - link.bottom };
  });
  expect(Math.abs(alone.above - alone.below)).toBeLessThan(2);
});

for (const width of [1280, 390]) {
  test(`every time ends at the same edge, and a limited notebook has its lock beside its title at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await signIn(page, { limited: ['home-reno'] });
    await openEverything(page);
    await expect(rows(page)).toHaveCount(8);
    const edges = await page.locator('.every-time').evaluateAll((items) => items.map((item) => Math.round(item.getBoundingClientRect().right)));
    expect(edges).toHaveLength(8);
    expect(Math.max(...edges) - Math.min(...edges)).toBeLessThanOrEqual(1);
    await expect(kindButton(page, 'Notes by project')).toHaveCount(0);
    await openEverything(page, '?kind=notebook');
    const beside = await page.locator('.every-row[data-kind="notebook"]', { hasText: 'Home renovation' }).evaluate((row) => {
      const link = row.querySelector('.every-link')!.getBoundingClientRect();
      const lock = row.querySelector('.project-lock')!.getBoundingClientRect();
      return { gap: lock.left - link.right, rise: Math.abs((lock.top + lock.bottom) / 2 - (link.top + link.bottom) / 2) };
    });
    expect(beside.gap).toBeGreaterThanOrEqual(0);
    expect(beside.gap).toBeLessThan(10);
    expect(beside.rise).toBeLessThan(4);
  });
}

test('the notebook error sits between the filters and the list, with the warning mark', async ({ page }) => {
  await signIn(page, { list: 'unavailable' });
  await openEverything(page);
  const error = page.locator('.every-error');
  await expect(error).toContainText('Notes could not be read.', { timeout: 20000 });
  await expect(error.locator('svg')).toHaveCount(1);
  const below = await page.evaluate(() => {
    const tools = document.querySelector('.every-tools')!.getBoundingClientRect();
    const note = document.querySelector('.every-error')!.getBoundingClientRect();
    const list = document.querySelector('.every-notes')!.compareDocumentPosition(document.querySelector('.every-tools')!);
    return { noteBelowTools: note.top >= tools.bottom - 1, notesAfterTools: (list & Node.DOCUMENT_POSITION_PRECEDING) !== 0 };
  });
  expect(below).toEqual({ noteBelowTools: true, notesAfterTools: true });
});

test('a list being read keeps its order while the pointer is over it, and sorts when the pointer leaves', async ({ page }) => {
  test.setTimeout(60000);
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { requestsHold: held });
  await openEverything(page);
  await expect.poll(() => titles(page)).toContain('Renovation plan');
  await rows(page).first().hover();
  const first = (await titles(page))[0];
  release();
  await expect(page.getByRole('link', { name: 'Pay the plumber', exact: true })).toBeVisible();
  expect((await titles(page))[0]).toBe(first);
  await page.mouse.move(0, 0);
  await expect.poll(async () => (await titles(page))[0]).toBe('Pay the plumber');
});

test('focus in the list holds its order, and the order sorts once focus leaves', async ({ page }) => {
  test.setTimeout(60000);
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { requestsHold: held });
  await openEverything(page);
  await expect.poll(() => titles(page)).toContain('Renovation plan');
  await rows(page).first().getByRole('link').focus();
  const first = (await titles(page))[0];
  release();
  await expect(page.getByRole('link', { name: 'Pay the plumber', exact: true })).toBeVisible();
  expect((await titles(page))[0]).toBe(first);
  await search(page).focus();
  await expect.poll(async () => (await titles(page))[0]).toBe('Pay the plumber');
});

test('a list that empties under the pointer sorts what arrives after it comes back', async ({ page }) => {
  test.setTimeout(60000);
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await signIn(page, { requestsHold: held });
  await openEverything(page);
  await expect.poll(() => titles(page)).toContain('Renovation plan');
  await rows(page).first().hover();
  await search(page).fill('zzzz');
  await expect(rows(page)).toHaveCount(0);
  await page.mouse.move(0, 0);
  await search(page).fill('');
  await expect.poll(() => titles(page)).toContain('Renovation plan');
  release();
  await expect.poll(async () => (await titles(page))[0]).toBe('Pay the plumber');
});

test('a phone shows the project under each title and does not scroll sideways', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await visitPage(page, 'Assets');
  await expect(rows(page)).toHaveCount(8);
  await expect(rows(page).nth(1).locator('.every-project')).toHaveText('site');
  await expectNoHorizontalScroll(page);
  await expect(kindButton(page, 'Tickets')).toHaveText('Tickets');
  const found = await new AxeBuilder({ page }).include('.everything-page').withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(found.violations.map(({ id, nodes }) => ({ id, nodes: nodes.map(({ target, failureSummary }) => ({ target, failureSummary })) }))).toEqual([]);
});

test('the project menu has an accessible name that includes Project', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(page.getByRole('button', { name: 'Project', exact: true })).toBeVisible();
});

test('cards and rows share keyboard navigation and preserve the active kind', async ({ page }) => {
  await signIn(page);
  await openEverything(page);
  await expect(rows(page)).toHaveCount(8);
  const links = page.locator('.every-link');
  await links.first().focus();
  await page.keyboard.press('ArrowDown');
  await expect(links.nth(1)).toBeFocused();
  await kindButton(page, 'Tickets').click();
  const cards = page.getByRole('button', { name: 'Show cards' });
  await cards.click();
  await expect(cards).toHaveAttribute('aria-pressed', 'true');
  await expect(kindButton(page, 'Tickets')).toHaveAttribute('aria-pressed', 'true');
  await links.first().focus();
  await page.keyboard.press('ArrowRight');
  await expect(links.nth(1)).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(links.first()).toBeFocused();
});

test('on a phone every kind stays in view and the selected kind stays active', async ({ page }) => {
  await signIn(page);
  await openEverything(page, '?kind=app');
  await expect(kindButton(page, 'Apps')).toHaveText('Apps');
  await page.setViewportSize({ width: 390, height: 840 });
  const apps = kindButton(page, 'Apps');
  await expect(apps).toBeInViewport({ ratio: 1 });
  await expect(apps).toHaveText('Apps');
  await expect(apps).toHaveAttribute('aria-pressed', 'true');
  for (const button of await page.locator('.every-kinds button').all()) await expect(button).toBeInViewport({ ratio: 1 });
  await kindButton(page, 'All').click();
  await expect(kindButton(page, 'All')).toBeInViewport({ ratio: 1 });
  await expectNoHorizontalScroll(page);
});

test('asset filters show pictures, linked code and active schedules from their own sources', async ({ page }) => {
  await signIn(page);
  await page.route('**/ui/api/v1/git/projects', route => route.fulfill({ json: { projects: [{ alias: 'site', url: 'https://example.org/team/site', added_at: hours(3) }] } }));
  await page.route('**/ui/api/v1/folder/notebooks/shop/pages', route => route.fulfill({ json: { pages: [], pictures: [{ file: 'shop front.jpg', size: 122 }] } }));
  await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [{ id: 'one', status: 'active' }, { id: 'two', status: 'removed' }] } }));
  await page.route('**/ui/api/v1/schedules/one', route => route.fulfill({ json: { id: 'one', repository: 'site', task: 'Check front page', cron: '0 8 * * *' } }));
  await openEverything(page);
  await kindButton(page, 'Schedules').click();
  await expect(page.locator('.every-link')).toHaveCount(1);
  await expect(page.locator('.every-link')).toHaveText('Check front page');
  await expect(page.locator('.every-link')).toHaveAttribute('href', '#operations/one');
  await page.getByRole('button', { name: 'Show cards' }).click();
  await expect(page.locator('.asset-sample')).toHaveText(/^Every day at /);
  await page.getByRole('button', { name: 'Show rows' }).click();
  await kindButton(page, 'Files').click();
  await expect(page.locator('.every-link')).toHaveCount(1);
  await expect(page.locator('.every-link')).toHaveAttribute('href', '#everything?notebook=shop&picture=shop%20front.jpg');
  await kindButton(page, 'Code').click();
  const site = rows(page).filter({ hasText: 'site' });
  await expect(site).toBeVisible();
  // The time the link was added is not the time of a commit.
  await expect(site.locator('.every-time')).toHaveCount(0);
  await page.getByRole('button', { name: 'Show cards' }).click();
  await expect(page.locator('.asset-card', { hasText: 'site' })).toContainText('example.org');
  await kindButton(page, 'Apps').click();
  await page.locator('.every-empty').getByRole('button', { name: 'Clear' }).click();
  await expect(kindButton(page, 'All')).toHaveAttribute('aria-pressed', 'true');
});

test('code times reorder Assets and refresh on the open project without guessing', async ({ page }) => {
  await page.clock.install();
  const site = minutes(3);
  let shop: string | undefined;
  await page.route('**/ui/api/v1/project-groups', route => route.fulfill({ json: { projects: [], code: [
    { folder: 'site', updated_at: site }, { folder: 'shop', updated_at: shop, updated_by: shop && 'Lin' },
  ] } }));
  await signIn(page, { notebooks: [renovation[0]] });
  await openEverything(page, '?kind=code');
  await expect(page.locator('.every-link')).toHaveText(['site', 'shop']);
  await expect(rows(page).first().locator('time')).toHaveText('3m');
  await expect(rows(page).last().locator('time')).toHaveCount(0);
  shop = minutes(1);
  await page.clock.fastForward(31_000);
  await expect(page.locator('.every-link')).toHaveText(['shop', 'site']);
  await expect(rows(page).first().locator('time')).toHaveAttribute('title', / by Lin$/);
  await page.locator('.every-link').first().click();
  await expect(page.locator('.project-page .updated-line button')).toContainText('by Lin');
  const line = page.locator('.project-page .updated-line time');
  await expect(line).toHaveText('Updated 1 min ago');
  await page.clock.fastForward(60_000);
  await expect(line).toHaveText('Updated 2 min ago');
  shop = hours(2);
  await page.clock.fastForward(31_000);
  await expect(line).toHaveAttribute('datetime', shop);
  shop = undefined;
  await page.clock.fastForward(31_000);
  await expect(line).toHaveCount(0);
});
