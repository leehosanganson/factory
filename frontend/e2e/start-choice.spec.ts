import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import type { Runtime } from './runtime.js';

// The Requests page's start choice for an operator with no projects, and the privacy line on notebook screens.
// Session and notebook routes are mocked so each state is exact. Screenshots go to START_SHOT_DIR, or to
// .local/review/feat-notebooks-front-door in the checkout.
const shotDir = process.env.START_SHOT_DIR ?? resolve(process.cwd(), '..', '.local', 'review', 'feat-notebooks-front-door');
const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];
const privacyLine = "Pages are saved as files in Factory's projects folder. When you hand a request to an agent, the request and the notebook text go to the AI service set in Settings.";

type Notebooks = { name: string; title: string }[];

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shot(page: Page, name: string) {
  mkdirSync(shotDir, { recursive: true });
  await page.screenshot({ path: `${shotDir}/${name}.png`, fullPage: true });
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

// open signs in with a session whose projects, folders and role are given, and whose notebooks are listed.
// A notebook list of null makes the notebook read fail, as it does when no Worker has synced.
async function open(page: Page, options: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null; role?: 'operator' | 'submitter' }) {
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
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

test('an operator with no projects or notebooks sees both choices', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Write and organise with AI help (Notebooks)' })).toHaveAttribute('href', '#notebooks/new');
  await expect(page.getByRole('link', { name: 'Change a software project' })).toHaveAttribute('href', '#add-project');
  await expect(page.getByRole('link', { name: 'Paste a link to a public repository' })).toBeVisible();
});

test('the notebook choice opens the New notebook form with templates', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  await page.getByRole('link', { name: 'Write and organise with AI help (Notebooks)' }).click();
  await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/#notebooks\/new$/);
  await expect(page.getByRole('textbox', { name: /title/i })).toBeVisible();
});

test('the software project choice opens Settings', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [] });
  // The add-project card is offered only when the link endpoint reports it available, so this test supplies that answer.
  await page.route(/\/ui\/api\/v1\/git\/projects(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
  await page.getByRole('link', { name: 'Change a software project' }).click();
  await expect(page).toHaveURL(/#add-project$/);
  await expect(page.getByRole('heading', { name: 'Add a project from a link', exact: true })).toBeInViewport();
});

test('an operator who only has notebooks sees them listed on Requests', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  const panel = page.getByRole('region', { name: 'Your notebooks' });
  await expect(panel.getByRole('link', { name: 'House renovation plan' })).toHaveAttribute('href', '#notebook/house-plan');
  await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toHaveCount(0);
});

test('a notebook folder does not count as a project', async ({ page }) => {
  await open(page, { repositories: ['local'], folders: ['house-plan'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toBeVisible();
});

test('an operator with a project sees neither start panel', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toHaveCount(0);
});

test('a teammate never sees the start choice', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [], role: 'submitter' });
  await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
});

test('when the notebook list cannot load, nothing is offered', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: null });
  await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Your notebooks' })).toHaveCount(0);
});

test('a notebook says where its text goes, on the notebook and its hand-off form', async ({ page }) => {
  await open(page, { repositories: ['local'], notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] });
  await page.getByRole('link', { name: 'Notebooks', exact: true }).first().click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'House renovation plan', exact: true, level: 1 })).toBeVisible();
  await expect(page.getByText(privacyLine)).toBeVisible();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Hand to an agent' }).click();
  await expect(page.getByRole('heading', { name: 'Hand to an agent', exact: true })).toBeVisible();
  await expect(page.locator('.hand-off').getByText(privacyLine)).toBeVisible();
});

// captureStates saves the start choice and a notebook's privacy line at both widths in one colour scheme. The
// notebook list is changed in place and the hash moves to Notebooks, so the same session is kept.
async function captureStates(page: Page, scheme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: scheme });
  const state: { repositories: string[]; folders?: string[]; notebooks: Notebooks | null } = { repositories: ['local'], notebooks: [] };
  await open(page, state);
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expect(page.getByRole('heading', { name: 'What would you like to work on?' })).toBeVisible();
    await expectNoHorizontalScroll(page);
    await shot(page, `start-choice-${scheme}-${size.name}`);
  }
  state.notebooks = [{ name: 'house-plan', title: 'House renovation plan' }];
  await page.evaluate(() => { window.location.hash = '#notebooks'; });
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByText(privacyLine)).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `notebook-privacy-${scheme}-${size.name}`);
  }
}

test('the start choice and notebook privacy line are captured in light mode', async ({ page }) => {
  await captureStates(page, 'light');
});

test('the start choice and notebook privacy line are captured in dark mode', async ({ page }) => {
  await captureStates(page, 'dark');
});
