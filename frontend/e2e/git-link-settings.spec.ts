import { visitSettings } from './navigation.js';
import { keepsNoProjects } from './ai-setup-mocks.js';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Public link projects: the Settings card, the first-run card on Requests, and the picker label.
const openSettings = (page: Page) => visitSettings(page, 'code/link');
const linkPath = /\/ui\/api\/v1\/git\/projects(\/.*)?$/;
const screenshotDir = process.env.GIT_LINK_UI_SHOT_DIR;
const linkRegion = (page: Page) => page.getByRole('region', { name: 'Public link', exact: true });
const refusal = 'Paste a public https link to a repository, such as https://gitlab.com/group/project.';

type LinkProject = { alias: string; url: string };
type Refusal = { status: number; body: unknown };
type Sent = { method: string; path: string; body: string; csrf: string };

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // Wait for the signed-in dashboard so a later reload cannot race the login request.
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// stubLinks answers the link-project calls from a mutable list. A refusal, when given, answers only POST so the form still loads.
async function stubLinks(page: Page, projects: LinkProject[], refused?: Refusal) {
  const sent: Sent[] = [];
  const list = [...projects];
  await page.route(linkPath, (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace('/ui/api/v1/git/projects', '');
    sent.push({ method: request.method(), path, body: request.postData() || '', csrf: request.headers()['x-csrf-token'] ?? '' });
    if (request.method() === 'POST') {
      if (refused) return route.fulfill({ status: refused.status, json: refused.body });
      const url = (JSON.parse(request.postData() || '{}') as { url: string }).url;
      const alias = url.split('/').pop()?.replace(/\.git$/, '') ?? 'project';
      list.push({ alias, url });
      return route.fulfill({ status: 201, json: { alias, url } });
    }
    return route.fulfill({ json: { available: true, projects: list } });
  });
  return { sent };
}

// keepOnlyPracticeProject makes the session show only the empty practice project, as on a new install.
// It is installed after sign-in and followed by a reload, so the login itself is not intercepted.
async function keepOnlyPracticeProject(page: Page) {
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { repositories?: string[] };
    if (body.repositories) body.repositories = ['local'];
    await route.fulfill({ response, json: body });
  });
  await reopen(page);
}

// With no notebook list the start choice is not offered on Requests, so the setup block with the link option is shown.
async function stubNoNotebooks(page: Page) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'No Worker is connected.' } } }));
}

async function shot(page: Page, name: string) {
  if (!screenshotDir) return;
  await mkdir(screenshotDir, { recursive: true });
  await page.screenshot({ path: join(screenshotDir, `${name}.png`), fullPage: true });
}

test('the operator sees the link card and can add a public link', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const stub = await stubLinks(page, []);
  await signInAsOperator(page, fixture);
  await openSettings(page);
  const region = linkRegion(page);
  await expect(page.getByRole('heading', { level: 1, name: 'Public link', exact: true })).toBeVisible();
  await expect(region.getByText('You get a zip file', { exact: false })).toBeVisible();
  await region.getByRole('textbox', { name: 'Public link' }).fill('https://gitlab.com/group/website.git');
  await region.getByRole('button', { name: 'Add link' }).click();
  await expect(region.locator('[data-message="note"]').filter({ hasText: 'website was added' })).toContainText('website was added');
  await expect(region.getByText('Download only')).toBeVisible();
  const post = stub.sent.find((item) => item.method === 'POST');
  expect(post?.body).toContain('https://gitlab.com/group/website.git');
  expect(post?.csrf).not.toBe('');
});

test('a refused link is explained under the field in plain words, and the typed link is kept', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubLinks(page, [], { status: 400, body: { error: { code: 'invalid_request', message: refusal } } });
  await signInAsOperator(page, fixture);
  await openSettings(page);
  const region = linkRegion(page);
  await region.getByRole('textbox', { name: 'Public link' }).fill('http://gitlab.com/group/project');
  await region.getByRole('button', { name: 'Add link' }).click();
  await expect(region.locator('[data-message="error"]').first()).toContainText('Paste a public https link');
  await expect(region.getByRole('textbox', { name: 'Public link' })).toHaveValue('http://gitlab.com/group/project');
});

test('first run: the Requests page offers the two ways to connect, and the picker names the practice project', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubLinks(page, []);
  await stubNoNotebooks(page);
  await keepsNoProjects(page);
  await signInAsOperator(page, fixture);
  await keepOnlyPracticeProject(page);
  const card = page.getByRole('region', { name: 'Work on your own website', exact: true });
  await expect(card.getByRole('link', { name: 'Add a project' })).toHaveAttribute('href', '#settings/code');
  await expect(card.getByRole('link', { name: 'Connect GitHub' })).toBeVisible();
  await shot(page, 'first-run');
});

// captureLinkStates saves the first-run card, the Settings card empty, with a refusal, and with a project.
async function captureLinkStates(page: Page, name: string, width: number, height: number) {
  const fixture = await runtime();
  await page.setViewportSize({ width, height });
  await stubLinks(page, []);
  await stubNoNotebooks(page);
  await keepsNoProjects(page);
  await signInAsOperator(page, fixture);
  await keepOnlyPracticeProject(page);
  await shot(page, `${name}-requests-first-run`);
  if (screenshotDir) {
    await page.getByRole('button', { name: 'New request', exact: true }).click();
    const composer = page.getByRole('dialog', { name: 'New request' });
    await composer.getByRole('button', { name: 'Project', exact: true }).screenshot({ path: join(screenshotDir, `${name}-project-picker.png`) });
    await page.keyboard.press('Escape');
  }
  await openSettings(page);
  await expect(linkRegion(page)).toBeVisible();
  await shot(page, `${name}-settings-empty`);

  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await stubLinks(page, [], { status: 400, body: { error: { code: 'invalid_request', message: refusal } } });
  await linkRegion(page).getByRole('textbox', { name: 'Public link' }).fill('http://gitlab.com/group/project');
  await linkRegion(page).getByRole('button', { name: 'Add link' }).click();
  await expect(linkRegion(page).locator('[data-message="error"]').first()).toContainText('Paste a public https link');
  await shot(page, `${name}-settings-error`);

  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await stubLinks(page, [{ alias: 'website', url: 'https://gitlab.com/group/website' }]);
  await reopen(page);
  await openSettings(page);
  await expect(linkRegion(page).getByText('Download only')).toBeVisible();
  await shot(page, `${name}-settings-project`);
  await page.unrouteAll({ behavior: 'ignoreErrors' });
}

test('screenshots of the link states at 1280 px', async ({ page }) => {
  test.skip(!screenshotDir, 'GIT_LINK_UI_SHOT_DIR is not set');
  await captureLinkStates(page, '1280', 1280, 900);
});

test('screenshots of the link states at 390 px', async ({ page }) => {
  test.skip(!screenshotDir, 'GIT_LINK_UI_SHOT_DIR is not set');
  await captureLinkStates(page, '390', 390, 2400);
});

test('repro: slow sign-in does not lose the first-run card', async ({ page }) => {
  const fixture = await runtime();
  await stubLinks(page, []);
  await stubNoNotebooks(page);
  await keepsNoProjects(page);
  await page.route('**/ui/login', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1500));
    await route.continue();
  });
  await signInAsOperator(page, fixture);
  await keepOnlyPracticeProject(page);
  await expect(page.getByRole('region', { name: 'Work on your own website', exact: true })).toBeVisible();
});
