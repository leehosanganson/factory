import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The first page after sign-in: an operator whose only projects are notebooks opens on Notebooks, and anyone with
// a code project opens on Requests as before. Session, notebook and request routes are mocked so each state is exact.
type Notebooks = { name: string; title: string }[];
const created = '2026-12-10T09:00:00Z';
const request = { id: 'home-request', title: 'Check the kitchen budget', status: 'done', mine: true, created_at: created, updated_at: created, project: 'home-reno' };
const renovation: Notebooks = [{ name: 'home-reno', title: 'Home renovation' }];

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// signIn opens the given address (the bare address when none) and signs in as an operator whose projects, folders
// and notebooks are given. delayMs holds each notebook list answer back, and fail makes it a 503 as when no Worker
// has synced. The returned count says how many list answers have been sent.
type Options = { repositories: string[]; folders?: string[]; notebooks: Notebooks; hash?: string; delayMs?: number; fail?: boolean };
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
    if (options.delayMs) await new Promise((resolve) => setTimeout(resolve, options.delayMs));
    answered += 1;
    if (options.fail) return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: 'No Worker is connected.' } } }).catch(() => undefined);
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

const requestsHeading = (page: Page) => page.getByRole('heading', { name: 'Requests', exact: true });
const notebooksHeading = (page: Page) => page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 });
const pageLink = (page: Page, name: string) => page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name, exact: true });

test('an operator whose only projects are notebooks opens on Notebooks', async ({ page }) => {
  await signIn(page, { repositories: ['local', 'home-reno'], folders: ['home-reno'], notebooks: renovation });
  await expect(notebooksHeading(page)).toBeVisible();
  await expect(page.getByRole('main').getByRole('link', { name: 'Home renovation' })).toBeVisible();
  await expect(pageLink(page, 'Notebooks')).toHaveAttribute('aria-current', 'page');
  await expect(requestsHeading(page)).toHaveCount(0);
  expect(new URL(page.url()).hash).toBe('#notebooks');
});

for (const [name, options] of [
  ['a GitHub or link project', { repositories: ['local', 'acme/site', 'home-reno'], folders: ['home-reno'], notebooks: renovation }],
  ['a code folder beside a notebook', { repositories: ['local', 'site', 'home-reno'], folders: ['site', 'home-reno'], notebooks: renovation }],
] as const) {
  test(`an operator with ${name} opens on Requests`, async ({ page }) => {
    await signIn(page, { repositories: [...options.repositories], folders: [...options.folders], notebooks: [...options.notebooks] });
    await expect(requestsHeading(page)).toBeVisible();
    await expect(page.locator(`[data-thread-id="${request.id}"]`)).toBeVisible();
    await expect(pageLink(page, 'Requests')).toHaveAttribute('aria-current', 'page');
    expect(new URL(page.url()).hash).toBe('');
  });
}

test('an operator with no projects and no notebooks still opens on Requests with both ways to begin', async ({ page }) => {
  await signIn(page, { repositories: ['local'], notebooks: [] });
  await expect(requestsHeading(page)).toBeVisible();
  await expect(page.getByRole('region', { name: 'Start here' })).toBeVisible();
  expect(new URL(page.url()).hash).toBe('');
});

test('a notebook-only operator who picks Requests stays there, also after a reload', async ({ page }) => {
  await signIn(page, { repositories: ['local', 'home-reno'], folders: ['home-reno'], notebooks: renovation });
  await expect(notebooksHeading(page)).toBeVisible();
  await pageLink(page, 'Requests').click();
  await expect(requestsHeading(page)).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Work on your own website' })).toHaveCount(0);
  await reopen(page);
  await expect(requestsHeading(page)).toBeVisible();
  await expect(notebooksHeading(page)).toHaveCount(0);
  expect(new URL(page.url()).hash).toBe('#workbench');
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

const onlyNotebooks = { repositories: ['local', 'home-reno'], folders: ['home-reno'], notebooks: renovation };
const pageLinks = (page: Page) => page.getByRole('navigation', { name: 'Pages' }).getByRole('link');
const usualOrder = ['Everything', 'Requests', 'Inbox', 'Notebooks', 'Goals', 'This week', 'Tasks and schedules', 'Settings'];
const notebookOrder = ['Everything', 'Notebooks', 'Inbox', 'This week', 'Requests', 'Goals', 'Tasks and schedules', 'Settings'];

test('a notebook-only operator sees Notebooks first in the page links, and every page is still there', async ({ page }) => {
  await signIn(page, onlyNotebooks);
  await expect(notebooksHeading(page)).toBeVisible();
  await expect(pageLinks(page)).toHaveText(notebookOrder);
  for (const name of notebookOrder) {
    await pageLink(page, name).click();
    await expect(pageLink(page, name)).toHaveAttribute('aria-current', 'page');
    await expect(page.getByRole('navigation', { name: 'Pages' }).locator('[aria-current="page"]')).toHaveCount(1);
  }
  await expect(pageLinks(page)).toHaveText(notebookOrder);
});

test('an operator with a code project keeps the usual page-link order, with Requests first', async ({ page }) => {
  await signIn(page, { repositories: ['local', 'acme/site', 'home-reno'], folders: ['home-reno'], notebooks: renovation });
  await expect(requestsHeading(page)).toBeVisible();
  await expect(pageLinks(page)).toHaveText(usualOrder);
  await expect(pageLink(page, 'Requests')).toHaveAttribute('href', '#workbench');
});

for (const [hash, heading] of [['#notebooks', notebooksHeading], ['#workbench', requestsHeading]] as const) {
  test(`a notebook-only operator opening ${hash} keeps that page and sees Notebooks first in the page links`, async ({ page }) => {
    await signIn(page, { ...onlyNotebooks, hash });
    await expect(pageLinks(page)).toHaveText(notebookOrder);
    await expect(heading(page)).toBeVisible();
    await page.waitForTimeout(500);
    await expect(heading(page)).toBeVisible();
    expect(new URL(page.url()).hash).toBe(hash);
  });
}

test('the notebook page-link order is the same after a reload on Notebooks and on Requests', async ({ page }) => {
  await signIn(page, onlyNotebooks);
  await expect(notebooksHeading(page)).toBeVisible();
  await expect(pageLinks(page)).toHaveText(notebookOrder);
  await reopen(page);
  await expect(notebooksHeading(page)).toBeVisible();
  await expect(pageLinks(page)).toHaveText(notebookOrder);
  await pageLink(page, 'Requests').click();
  await reopen(page);
  await expect(requestsHeading(page)).toBeVisible();
  await expect(pageLinks(page)).toHaveText(notebookOrder);
  await page.waitForTimeout(500);
  expect(new URL(page.url()).hash).toBe('#workbench');
});

for (const [name, options] of [
  ['a GitHub or link project', { repositories: ['local', 'acme/site', 'home-reno'], folders: ['home-reno'], notebooks: renovation }],
  ['a code folder beside a notebook', { repositories: ['local', 'site', 'home-reno'], folders: ['site', 'home-reno'], notebooks: renovation }],
] as const) {
  test(`an operator with ${name} opening #notebooks keeps the usual page-link order`, async ({ page }) => {
    await signIn(page, { repositories: [...options.repositories], folders: [...options.folders], notebooks: [...options.notebooks], hash: '#notebooks' });
    await expect(notebooksHeading(page)).toBeVisible();
    await page.waitForTimeout(500);
    await expect(pageLinks(page)).toHaveText(usualOrder);
  });
}

for (const hash of ['', '#workbench']) {
  const where = hash || 'the plain address';
  test(`a notebook list slower than the short wait leaves the usual page-link order at ${where}, also once it arrives`, async ({ page }) => {
    const answered = await signIn(page, { ...onlyNotebooks, hash, delayMs: 2500 });
    await expect(requestsHeading(page)).toBeVisible();
    await expect(pageLinks(page)).toHaveText(usualOrder);
    await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
    await page.waitForTimeout(500);
    await expect(pageLinks(page)).toHaveText(usualOrder);
  });

  test(`a notebook list that cannot be read leaves the usual page-link order at ${where}`, async ({ page }) => {
    const answered = await signIn(page, { ...onlyNotebooks, hash, fail: true });
    await expect(requestsHeading(page)).toBeVisible();
    await expect.poll(answered).toBeGreaterThan(0);
    await page.waitForTimeout(2000);
    await expect(pageLinks(page)).toHaveText(usualOrder);
  });

  test(`a click while the notebook list loads at ${where} keeps the usual page-link order`, async ({ page }) => {
    const answered = await signIn(page, { ...onlyNotebooks, hash, delayMs: 1000 });
    await page.locator(`[data-thread-id="${request.id}"]`).click();
    await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', request.id);
    await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
    await page.waitForTimeout(500);
    await expect(pageLinks(page)).toHaveText(usualOrder);
    await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', request.id);
  });
}

test('the Notebooks page says what notebooks are for and links to all requests', async ({ page }) => {
  await signIn(page, onlyNotebooks);
  await expect(notebooksHeading(page)).toBeVisible();
  await expect(page.getByText('Pages you write and hand to Factory to check, research or draft.')).toHaveCount(0);
  await page.getByRole('link', { name: 'See all requests', exact: true }).click();
  await expect(requestsHeading(page)).toBeVisible();
  expect(new URL(page.url()).hash).toBe('#workbench');
});

test('when the notebook list cannot be read, a notebook-only operator stays on Requests', async ({ page }) => {
  const answered = await signIn(page, { ...onlyNotebooks, fail: true });
  await expect(requestsHeading(page)).toBeVisible();
  await expect.poll(answered).toBeGreaterThan(0);
  await page.waitForTimeout(2000);
  await expect(requestsHeading(page)).toBeVisible();
  await expect(notebooksHeading(page)).toHaveCount(0);
  expect(new URL(page.url()).hash).toBe('');
});

test('a notebook list slower than the short wait leaves Requests in place, also once it arrives', async ({ page }) => {
  const answered = await signIn(page, { ...onlyNotebooks, delayMs: 2500 });
  await expect(requestsHeading(page)).toBeVisible();
  await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(requestsHeading(page)).toBeVisible();
  await expect(notebooksHeading(page)).toHaveCount(0);
  expect(new URL(page.url()).hash).toBe('');
});

test('a page opened while the notebook list loads is not replaced by Notebooks', async ({ page }) => {
  const answered = await signIn(page, { ...onlyNotebooks, delayMs: 1000 });
  await expect(requestsHeading(page)).toBeVisible();
  await pageLink(page, 'Goals').click();
  await expect(page.getByRole('heading', { name: 'Goals', exact: true, level: 1 })).toBeVisible();
  await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(notebooksHeading(page)).toHaveCount(0);
  expect(new URL(page.url()).hash).toBe('#goals');
});

test('opening a request while the notebook list loads keeps it open on Requests', async ({ page }) => {
  const answered = await signIn(page, { ...onlyNotebooks, delayMs: 1000 });
  await page.locator(`[data-thread-id="${request.id}"]`).click();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', request.id);
  await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', request.id);
  await expect(notebooksHeading(page)).toHaveCount(0);
});

test('Back after landing on Notebooks does not return to Notebooks again', async ({ page }) => {
  await signIn(page, onlyNotebooks);
  await expect(notebooksHeading(page)).toBeVisible();
  await pageLink(page, 'Requests').click();
  await expect(requestsHeading(page)).toBeVisible();
  await page.goBack();
  await expect(notebooksHeading(page)).toBeVisible();
  expect(new URL(page.url()).hash).toBe('#notebooks');
  // The plain address was replaced, not added to, so one more Back leaves Factory instead of landing again.
  await page.goBack();
  await expect(page).toHaveURL('about:blank');
});

test('an operator with a code folder sees Requests at once, without waiting for the notebook list', async ({ page }) => {
  const answered = await signIn(page, { repositories: ['local', 'site', 'home-reno'], folders: ['site', 'home-reno'], notebooks: renovation, delayMs: 4000 });
  await expect(requestsHeading(page)).toBeVisible({ timeout: 2000 });
  expect(answered()).toBe(0);
  await expect.poll(answered, { timeout: 10_000 }).toBeGreaterThan(0);
  await page.waitForTimeout(500);
  await expect(requestsHeading(page)).toBeVisible();
  expect(new URL(page.url()).hash).toBe('');
});
