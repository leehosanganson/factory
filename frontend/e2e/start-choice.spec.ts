import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { visitPage } from './navigation.js';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The Requests page's start choice for an operator with no projects, the setup block that stands in when no choice
// is offered, and the privacy mark on notebook screens. Session and notebook routes are mocked so each state is exact.
// Screenshots are crops of the top of the page, saved to START_SHOT_DIR, or to .local/review/feat-notebooks-front-door.
const shotDir = process.env.START_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'review', 'feat-notebooks-front-door');
const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];
const privacyWords = 'Pages are plain files on your Factory server. Work you give an agent, and the notebook text, go to the AI service on the Agents page.';
const privacyMark = (page: Page) => page.getByRole('link', { name: privacyWords, exact: true });
const setupTitle = { name: 'Work on your own website', exact: true };
const choiceTitle = { name: 'Start here' };
const getStarted = { name: 'Get started', exact: true };

type Notebooks = { name: string; title: string }[];

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

// cropTop saves the top of the page down to the bottom of the named block plus a little space below it.
async function cropTop(page: Page, block: Locator, name: string, width: number) {
  mkdirSync(shotDir, { recursive: true });
  await page.evaluate(() => window.scrollTo(0, 0));
  const box = await block.first().boundingBox();
  if (!box) throw new Error(`no box for ${block}`);
  await page.screenshot({ path: `${shotDir}/${name}.png`, clip: { x: 0, y: 0, width, height: Math.ceil(box.y + box.height + 24) } });
}

// open signs in with a session whose projects, folders and role are given, and whose notebooks are listed.
// A notebook list of null makes the notebook read fail, as it does when no Worker has synced.
// An operator with only notebooks opens on Notebooks, so those tests open the Requests page by its link (#workbench).
async function open(page: Page, options: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null; role?: 'operator' | 'submitter'; ready?: boolean; hash?: string }) {
  const runtime = await fixture();
  const withSession = async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, role: options.role ?? 'operator', repositories: options.repositories, folder_projects: options.folders ?? [], ...(options.ready === undefined ? {} : { execution_ready: options.ready }) } });
  };
  await page.route('**/ui/session', withSession);
  await page.route('**/ui/login', withSession);
  await page.route('**/ui/api/v1/goals**', (route: Route) => route.fulfill({ json: { goals: [] } }));
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '' && request.method() === 'GET') {
      if (options.notebooks === null) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'No Worker is connected.' } } });
      return route.fulfill({ json: { notebooks: options.notebooks } });
    }
    if (/^\/[^/]+\/pages$/.test(path)) return route.fulfill({ json: { pages: [{ file: 'plan.md', title: 'Renovation plan', hash: 'h1', size: 40, updated_at: '2026-12-10T09:00:00Z' }], truncated: false, skipped: [] } });
    if (/^\/[^/]+\/pages\/plan\.md$/.test(path)) return route.fulfill({ json: { page: { file: 'plan.md', title: 'Renovation plan', hash: 'h1', size: 40, updated_at: '2026-12-10T09:00:00Z' }, content: '# Renovation plan\n\nStart here.' } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  await page.goto(options.hash ? new URL(`/ui/${options.hash}`, runtime.url).href : runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

test('an operator with no projects or notebooks sees both choices in the last step, and no setup block', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await expect(page.getByRole('region', choiceTitle)).toBeVisible();
  const notebooks = page.getByRole('link', { name: 'New notebook' });
  const software = page.getByRole('link', { name: 'Add a project' });
  await expect(notebooks).toHaveAttribute('href', '#everything?kind=notebook&new=notebook');
  await expect(software).toHaveAttribute('href', '#add-project');
  for (const card of [notebooks, software]) {
    const box = await card.boundingBox();
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(1);
});

test('the two choices sit side by side at 1280 and 390', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  const notebooks = page.getByRole('link', { name: 'New notebook' });
  const software = page.getByRole('link', { name: 'Add a project' });
  await page.setViewportSize({ width: 1280, height: 900 });
  const wide = [await notebooks.boundingBox(), await software.boundingBox()];
  expect(Math.abs((wide[0]?.y ?? 0) - (wide[1]?.y ?? 1))).toBeLessThan(2);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.phone-bar')).toBeVisible();
  await expectNoHorizontalScroll(page);
  const narrow = [await notebooks.boundingBox(), await software.boundingBox()];
  expect(narrow[1]?.y).toBe(narrow[0]?.y);
});

test('the notebook choice opens the New notebook form with templates', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await page.getByRole('link', { name: 'New notebook' }).click();
  await expect(page.getByRole('dialog', { name: 'New notebook' })).toBeVisible();
  await expect(page).toHaveURL(/#everything\?kind=notebook&new=notebook$/);
  await expect(page.getByRole('textbox', { name: /title/i })).toBeVisible();
});

test('the software project choice opens the add-project controls in Settings', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  // The add-project card is offered only when the link endpoint reports it available, so this test supplies that answer.
  await page.route(/\/ui\/api\/v1\/git\/projects(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
  await page.getByRole('link', { name: 'Add a project' }).click();
  await expect(page).toHaveURL(/#add-project$/);
  await expect(page.getByRole('heading', { name: 'Add a project', exact: true })).toBeInViewport();
});

test('a notebook finishes the last step, so Requests shows no first steps and no list of notebooks', async ({ page }) => {
  // The server lists a notebook folder in both repositories and folder_projects. Without the practice project there is no practice request.
  await open(page, { ready: true, repositories: ['house-plan'], folders: ['house-plan'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  await expect(page.getByRole('region', { name: 'Your requests' })).toBeVisible();
  await expect(page.getByRole('region', getStarted)).toHaveCount(0);
  await expect(page.getByRole('main').getByRole('link', { name: 'House renovation plan' })).toHaveCount(0);
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('a new notebook the session does not name yet finishes the step too', async ({ page }) => {
  await open(page, { ready: false, repositories: ['local'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  await expect(page.getByRole('region', getStarted).locator('.done').last()).toHaveText('Project or notebook');
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
});

test('a notebook and a non-notebook folder project show neither start panel nor setup block', async ({ page }) => {
  await open(page, { repositories: ['local', 'house-plan', 'site'], folders: ['house-plan', 'site'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('an operator with a project sees neither start panel', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('an existing user with a projects-folder project sees neither start panel nor setup block, as before', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], folders: ['site'], notebooks: [] });
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('a teammate never sees the start choice or the setup block', async ({ page }) => {
  await open(page, { ready: false, repositories: ['local'], notebooks: [], role: 'submitter' });
  await expect(page.getByRole('region', { name: 'Your requests' })).toBeVisible();
  await expect(page.getByRole('region', getStarted)).toHaveCount(0);
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('when the notebook list cannot load, no choice is offered and the setup block shows as before', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: null });
  await expect(page.getByRole('region', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toBeVisible();
});

test('the notebook overview explains storage and the hand-off form names what goes to the AI service', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'House renovation plan', exact: true, level: 1 })).toBeVisible();
  // The mark says it in its tooltip and accessible name, and leads to the service; the page itself has no paragraph.
  await expect(privacyMark(page)).toBeVisible();
  const hint = privacyMark(page).getByRole('tooltip', { includeHidden: true });
  await expect(hint).toBeHidden();
  await privacyMark(page).hover();
  await expect(hint).toHaveText(privacyWords);
  await expect(hint).toBeInViewport({ ratio: 1 });
  await expect(privacyMark(page)).toHaveAttribute('href', '#agents');
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Assign' }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true })).toBeVisible();
  await expect(page.locator('.hand-off').getByText('Your request and the notebook text are sent to the AI service.', { exact: true })).toBeVisible();
});

// captureStates saves the top of the page with the choice, at both widths, and the notebook privacy mark in one colour
// scheme. The notebook list is changed in place and the hash moves to Notebooks, so the same session is kept.
async function captureStates(page: Page, scheme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: scheme });
  const state: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null } = { repositories: ['local'], folders: [], notebooks: [] };
  await open(page, state);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expect(page.getByRole('region', choiceTitle)).toBeVisible();
    await expectNoHorizontalScroll(page);
    await cropTop(page, page.locator('.start-choice'), `start-choice-${scheme}-${size.name}`, size.width);
  }
  state.repositories = ['local', 'house-plan'];
  state.folders = ['house-plan'];
  state.notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
  await page.evaluate(() => { window.location.hash = '#everything?kind=notebook'; });
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(privacyMark(page)).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await cropTop(page, privacyMark(page), `notebook-privacy-${scheme}-${size.name}`, size.width);
  }
}

// captureSoftwarePath saves the top of the page after "Add a project" is chosen, at both widths.
async function captureSoftwarePath(page: Page, scheme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: scheme });
  await page.route(/\/ui\/api\/v1\/git\/projects(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
  await open(page, { repositories: ['local'], notebooks: [] });
  await page.getByRole('link', { name: 'Add a project' }).click();
  await expect(page.getByRole('heading', { name: 'Add a project', exact: true })).toBeInViewport();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    mkdirSync(shotDir, { recursive: true });
    await page.screenshot({ path: `${shotDir}/software-path-${scheme}-${size.name}.png`, clip: { x: 0, y: 0, width: size.width, height: size.height } });
  }
}

test('the start choice and notebook privacy mark are captured in light mode', async ({ page }) => {
  await captureStates(page, 'light');
});

test('the start choice and notebook privacy mark are captured in dark mode', async ({ page }) => {
  await captureStates(page, 'dark');
});

test('the software path after the choice is captured in light mode', async ({ page }) => {
  await captureSoftwarePath(page, 'light');
});

test('the software path after the choice is captured in dark mode', async ({ page }) => {
  await captureSoftwarePath(page, 'dark');
});
