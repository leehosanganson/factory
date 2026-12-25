import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The first page after sign-in is the Board, and a link to a page keeps that page. Session, notebook and request routes are mocked so each state is exact.
type Notebooks = { name: string; title: string }[];
const created = '2026-12-10T09:00:00Z';
const request = { id: 'home-request', title: 'Check the kitchen budget', status: 'done', mine: true, created_at: created, updated_at: created, project: 'home-reno' };
const renovation: Notebooks = [{ name: 'home-reno', title: 'Home renovation' }];
const onlyNotebooks = { repositories: ['local', 'home-reno'], folders: ['home-reno'], notebooks: renovation };

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// signIn opens the given address (the bare address when none) and signs in as an operator whose projects, folders
// and notebooks are given. The returned count says how many notebook list answers have been sent.
type Options = { repositories: string[]; folders?: string[]; notebooks: Notebooks; hash?: string };
async function signIn(page: Page, options: Options): Promise<() => number> {
  let answered = 0;
  const runtime = await fixture();
  // A session request the page drops while it navigates is disposed before it is read; there is nothing to answer then.
  const withSession = async (route: Route) => {
    try {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, role: 'operator', repositories: options.repositories, folder_projects: options.folders ?? [] } });
    } catch (error) {
      if (!String(error).includes('disposed')) throw error;
    }
  };
  await page.route('**/ui/session', withSession);
  await page.route('**/ui/login', withSession);
  await page.route('**/ui/api/v1/goals**', (route: Route) => route.fulfill({ json: { goals: [] } }));
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [request], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${request.id}`, (route: Route) => route.fulfill({ json: { thread: request, jobs: [] } }));
  const answerList = async (route: Route) => {
    answered += 1;
    return route.fulfill({ json: { notebooks: options.notebooks } }).catch(() => undefined);
  };
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '' && route.request().method() === 'GET') return answerList(route);
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  await page.goto(options.hash ? new URL(`/ui/${options.hash}`, runtime.url).href : runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  return () => answered;
}

const requestsHeading = (page: Page) => page.getByRole('heading', { name: 'Board', exact: true });
const notebooksHeading = (page: Page) => page.getByRole('heading', { name: 'Assets', exact: true, level: 1 });
const pageLink = (page: Page, name: string) => page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name, exact: true });

test('Factory opens on the Board, also when every project holds only notes', async ({ page }) => {
  const answered = await signIn(page, onlyNotebooks);
  await expect(requestsHeading(page)).toBeVisible();
  await expect.poll(answered).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(requestsHeading(page)).toBeVisible();
  await expect(pageLink(page, 'Board')).toHaveAttribute('aria-current', 'page');
  expect(new URL(page.url()).hash).toBe('');
});

test('a link to the Requests board still opens it for a notebook-only operator, and a request there opens', async ({ page }) => {
  await signIn(page, { repositories: ['local', 'home-reno'], folders: ['home-reno'], notebooks: renovation, hash: '#threads-title' });
  await expect(requestsHeading(page)).toBeVisible();
  await page.locator(`[data-thread-id="${request.id}"]`).click();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', request.id);
  await expect(page.locator('.thread-result h2')).toContainText(request.title);
  expect(new URL(page.url()).hash).toBe(`#request/${request.id}`);
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page).toHaveURL(/#threads-title$/);
});

test('a link to Notebooks still opens Notebooks for an operator with a code project', async ({ page }) => {
  await signIn(page, { repositories: ['local', 'acme/site'], notebooks: renovation, hash: '#notebooks' });
  await expect(notebooksHeading(page)).toBeVisible();
});

const pageLinks = (page: Page) => page.getByRole('navigation', { name: 'Pages' }).getByRole('link');
const usualOrder = ['Inbox', 'Board', 'Assets', 'Calendar', 'Goals', 'Schedules'];

for (const [hash, heading] of [['#everything?kind=notebook', notebooksHeading], ['#workbench', requestsHeading]] as const) {
  test(`a notebook-only operator opening ${hash} keeps that page and the usual page links`, async ({ page }) => {
    await signIn(page, { ...onlyNotebooks, hash });
    await expect(heading(page)).toBeVisible();
    await page.waitForTimeout(500);
    await expect(heading(page)).toBeVisible();
    await expect(pageLinks(page)).toHaveText(usualOrder);
    expect(new URL(page.url()).hash).toBe(hash);
  });
}
