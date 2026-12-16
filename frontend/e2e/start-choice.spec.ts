import { expect, test } from '@playwright/test';
import type { Locator, Page, Route } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import type { Runtime } from './runtime.js';

// The Requests page's start choice for an operator with no projects, the setup block that stands in when no choice
// is offered, and the privacy line on notebook screens. Session and notebook routes are mocked so each state is exact.
// Screenshots are crops of the top of the page, saved to START_SHOT_DIR, or to .local/review/feat-notebooks-front-door.
const shotDir = process.env.START_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'review', 'feat-notebooks-front-door');
const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];
const privacyLine = "Pages are saved as files in Factory's projects folder. When you hand a request to an agent, the request and the notebook text go to the AI service set in Settings.";
const setupTitle = { name: 'Work on your own website', exact: true };
const choiceTitle = { name: 'What would you like to work on?' };

type Notebooks = { name: string; title: string }[];

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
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
async function open(page: Page, options: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null; role?: 'operator' | 'submitter'; hash?: string }) {
  const runtime = await fixture();
  const withSession = async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, role: options.role ?? 'operator', repositories: options.repositories, folder_projects: options.folders ?? [] } });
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
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

test('an operator with no projects or notebooks sees both choices as cards, and no setup block', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await expect(page.getByRole('heading', choiceTitle)).toBeVisible();
  const notebooks = page.getByRole('link', { name: 'Write and organise with AI help (Notebooks)' });
  const software = page.getByRole('link', { name: 'Change a software project' });
  await expect(notebooks).toHaveAttribute('href', '#notebooks/new');
  await expect(software).toHaveAttribute('href', '#add-project');
  await expect(notebooks).toContainText('Plan, write and research. Hand pages to AI helpers.');
  await expect(software).toContainText("Fix or change a website or app's code.");
  for (const card of [notebooks, software]) {
    const box = await card.boundingBox();
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  }
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
  await expect(page.getByText('Start here', { exact: true })).toHaveCount(1);
});

test('the two cards sit side by side at 1280 and stack full width at 390', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  const notebooks = page.getByRole('link', { name: 'Write and organise with AI help (Notebooks)' });
  const software = page.getByRole('link', { name: 'Change a software project' });
  await page.setViewportSize({ width: 1280, height: 900 });
  const wide = [await notebooks.boundingBox(), await software.boundingBox()];
  expect(Math.abs((wide[0]?.y ?? 0) - (wide[1]?.y ?? 1))).toBeLessThan(2);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.phone-bar')).toBeVisible();
  await expectNoHorizontalScroll(page);
  const narrow = [await notebooks.boundingBox(), await software.boundingBox()];
  expect(narrow[1]?.y ?? 0).toBeGreaterThan((narrow[0]?.y ?? 0) + (narrow[0]?.height ?? 0) - 1);
  expect(Math.abs((narrow[0]?.width ?? 0) - (narrow[1]?.width ?? 0))).toBeLessThan(2);
});

test('the notebook choice opens the New notebook form with templates', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await page.getByRole('link', { name: 'Write and organise with AI help (Notebooks)' }).click();
  await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/#notebooks\/new$/);
  await expect(page.getByRole('textbox', { name: /title/i })).toBeVisible();
});

test('the software project choice opens the add-project controls in Settings', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  // The add-project card is offered only when the link endpoint reports it available, so this test supplies that answer.
  await page.route(/\/ui\/api\/v1\/git\/projects(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
  await page.getByRole('link', { name: 'Change a software project' }).click();
  await expect(page).toHaveURL(/#add-project$/);
  await expect(page.getByRole('heading', { name: 'Add a project from a link', exact: true })).toBeInViewport();
});

test('an operator who only has notebooks sees them listed on Requests, with no setup block', async ({ page }) => {
  // The server lists a notebook folder in both repositories and folder_projects.
  await open(page, { repositories: ['local', 'house-plan'], folders: ['house-plan'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  const panel = page.getByRole('region', { name: 'Your notebooks' });
  await expect(panel.getByRole('link', { name: 'House renovation plan' })).toHaveAttribute('href', '#notebook/house-plan');
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('a notebook folder does not count as a project', async ({ page }) => {
  await open(page, { repositories: ['local', 'house-plan'], folders: ['house-plan'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toBeVisible();
});

test('a notebook and a non-notebook folder project show neither start panel nor setup block', async ({ page }) => {
  await open(page, { repositories: ['local', 'house-plan', 'site'], folders: ['house-plan', 'site'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('an operator with a project sees neither start panel', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('an existing user with a projects-folder project sees neither start panel nor setup block, as before', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], folders: ['site'], notebooks: [] });
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('a teammate never sees the start choice or the setup block', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [], role: 'submitter' });
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toHaveCount(0);
});

test('when the notebook list cannot load, no choice is offered and the setup block shows as before', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: null });
  await expect(page.getByRole('heading', choiceTitle)).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('region', setupTitle)).toBeVisible();
});

test('the notebook overview explains storage and the hand-off form names what goes to the AI service', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }], hash: '#workbench' });
  await page.getByRole('link', { name: 'Notebooks', exact: true }).first().click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'House renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByText(privacyLine)).toBeVisible();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Assign' }).click();
  await expect(page.getByRole('heading', { name: 'Assign to an agent', exact: true })).toBeVisible();
  await expect(page.locator('.hand-off').getByText('Your request and the notebook text are sent to the AI service.', { exact: true })).toBeVisible();
});

// captureStates saves the top of the page with the choice, at both widths, and the notebook privacy line in one colour
// scheme. The notebook list is changed in place and the hash moves to Notebooks, so the same session is kept.
async function captureStates(page: Page, scheme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: scheme });
  const state: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null } = { repositories: ['local'], folders: [], notebooks: [] };
  await open(page, state);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expect(page.getByRole('heading', choiceTitle)).toBeVisible();
    await expectNoHorizontalScroll(page);
    await cropTop(page, page.locator('.start-choice'), `start-choice-${scheme}-${size.name}`, size.width);
  }
  state.repositories = ['local', 'house-plan'];
  state.folders = ['house-plan'];
  state.notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
  await page.evaluate(() => { window.location.hash = '#notebooks'; });
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByText(privacyLine)).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await cropTop(page, page.getByText(privacyLine), `notebook-privacy-${scheme}-${size.name}`, size.width);
  }
}

// captureSoftwarePath saves the top of the page after "Change a software project" is chosen, at both widths.
async function captureSoftwarePath(page: Page, scheme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: scheme });
  await page.route(/\/ui\/api\/v1\/git\/projects(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
  await open(page, { repositories: ['local'], notebooks: [] });
  await page.getByRole('link', { name: 'Change a software project' }).click();
  await expect(page.getByRole('heading', { name: 'Add a project from a link', exact: true })).toBeInViewport();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    mkdirSync(shotDir, { recursive: true });
    await page.screenshot({ path: `${shotDir}/software-path-${scheme}-${size.name}.png`, clip: { x: 0, y: 0, width: size.width, height: size.height } });
  }
}

test('the start choice and notebook privacy line are captured in light mode', async ({ page }) => {
  await captureStates(page, 'light');
});

test('the start choice and notebook privacy line are captured in dark mode', async ({ page }) => {
  await captureStates(page, 'dark');
});

test('the software path after the choice is captured in light mode', async ({ page }) => {
  await captureSoftwarePath(page, 'light');
});

test('the software path after the choice is captured in dark mode', async ({ page }) => {
  await captureSoftwarePath(page, 'dark');
});
