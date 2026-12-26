import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { mockAISetup } from './ai-setup-mocks.js';

// The operator's setup checklist at the top of Settings, and its one line on Requests. Readiness, projects, GitHub,
// teammates and phone alerts are mocked, so each test sets a known setup state. No model is called.
async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

type Setup = { ready: boolean; repositories: string[]; github: 'connected' | 'not_connected'; teammates: number; phone: boolean };

async function mockSetup(page: Page, setup: Setup) {
  await mockAISetup(page, { ready: setup.ready, repositories: setup.repositories });
  await page.route('**/ui/api/v1/github', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { available: true, connected: setup.github === 'connected', ...(setup.github === 'connected' ? { login: 'octo' } : {}), projects: [] } })
    : route.fallback());
  await page.route('**/ui/api/v1/git/projects', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { available: true, projects: [] } }) : route.fallback());
  const teammates = Array.from({ length: setup.teammates }, (_, index) => ({ username: `mate${index}`, name: `Mate ${index}`, principal_id: `mate-${index}`, enabled: true, must_change_password: false }));
  await page.route('**/ui/api/v1/teammates', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { teammates } }) : route.fallback());
  await page.route('**/ui/api/v1/invites', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { invites: [] } }) : route.fallback());
  await page.route('**/ui/api/v1/folder/notebooks', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { notebooks: [] } }) : route.fallback());
  await page.route('**/ui/api/v1/browser-push', (route) => route.fulfill({ json: { available: false } }));
  const phone = setup.phone ? { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-15T10:00:00Z' } : { available: true, configured: false };
  await page.route('**/ui/api/v1/phone-alerts', (route) => route.request().method() === 'GET' ? route.fulfill({ json: phone }) : route.fallback());
}

async function signIn(page: Page, token: string) {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

const checklist = (page: Page) => page.getByRole('region', { name: 'Set up Factory', exact: true });
const step = (page: Page, name: string) => checklist(page).getByRole('listitem').filter({ has: page.locator('.setup-step-name', { hasText: new RegExp(`^${name}$`) }) });
const summaryLine = (page: Page) => page.locator('.setup-summary');

async function openSettings(page: Page) {
  await visitPage(page, 'Settings');
  await expect(checklist(page)).toBeVisible();
}

async function expectStep(page: Page, name: string, status: string, detail?: string) {
  await expect(step(page, name).locator('.setup-step-status')).toHaveText(status);
  if (detail) await expect(step(page, name).locator('.setup-step-detail')).toHaveText(detail);
}

for (const stays of [true, false]) test(`loading the AI model keeps New project still, and finishing it ${stays ? 'carries focus forward' : 'leaves focus where the person moved it'}`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const setup = await mockAISetup(page, { repositories: ['local'] });
  // Start with an empty Board so a late Waiting for you row cannot move both steps.
  await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [], has_more: false } }));
  let release!: () => void;
  const response = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/harness', async route => {
    await response;
    await route.fallback();
  });
  await signIn(page, (await fixture()).token);
  const project = summaryLine(page).getByRole('button', { name: 'New project' });
  await expect(project).toBeVisible();
  const before = await project.boundingBox();
  release();
  const model = summaryLine(page).getByRole('link', { name: 'Choose an AI model' });
  await model.focus();
  expect((await project.boundingBox())!.y).toBe(before!.y);
  const steps = summaryLine(page).getByRole('link', { name: 'See all setup steps' });
  if (!stays) await steps.focus();
  setup.makeReady();
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(model).toHaveCount(0);
  await expect(stays ? project : steps).toBeFocused();
});

test('with nothing set up, Requests names what is still needed and Settings shows every step as not done', async ({ page }) => {
  const { token } = await fixture();
  await mockSetup(page, { ready: false, repositories: ['local'], github: 'not_connected', teammates: 0, phone: false });
  await signIn(page, token);

  await expect(summaryLine(page).locator('[data-message="note"]')).toHaveText('Still needed: an AI model and a project.');
  await expect(summaryLine(page).getByRole('link', { name: 'Choose an AI model' })).toHaveAttribute('href', '#ai-model');
  await expect(summaryLine(page).locator('.next')).toHaveText('AI model');
  // The steps are one ordered list, and the ways to begin sit in the last step. Only the next step has a filled button.
  await expect(summaryLine(page).getByRole('heading', { name: 'Get started', exact: true })).toBeVisible();
  await expect(summaryLine(page).getByRole('listitem')).toHaveCount(2);
  await expect(summaryLine(page).getByRole('listitem').last().getByRole('button', { name: 'New project', exact: true })).toBeVisible();
  await expect(summaryLine(page).locator('.setup-primary')).toHaveText('Choose an AI model');
  await summaryLine(page).getByRole('link', { name: 'See all setup steps' }).click();
  await expect(page).toHaveURL(/#setup$/);
  await expect(checklist(page)).toBeInViewport();

  const summary = checklist(page).locator('summary');
  await expect(summary).toContainText('0 of 5 done');
  await expect(checklist(page).locator('details')).toHaveAttribute('open', '');
  await expectStep(page, 'AI model', 'Not done', 'Needed to start tickets');
  await expectStep(page, 'Your projects', 'Not done', 'Practice only');
  await expectStep(page, 'GitHub', 'Not done', 'Zip downloads only');
  await expectStep(page, 'Teammates', 'Not done', 'No teammates yet');
  await expectStep(page, 'Phone alerts', 'Not done');
  await expect(step(page, 'AI model')).toContainText('Required');
  await expect(step(page, 'Your projects')).toContainText('Required');
  for (const optional of ['GitHub', 'Teammates', 'Phone alerts']) await expect(step(page, optional)).toContainText('Optional');
});

test('with the required steps done, the checklist folds to one line that opens again, and Requests has no setup line', async ({ page }) => {
  const { token } = await fixture();
  await mockSetup(page, { ready: true, repositories: ['local', 'fixture'], github: 'not_connected', teammates: 0, phone: false });
  await signIn(page, token);
  await expect(page.getByRole('region', { name: 'Your tickets' })).toBeVisible();
  await expect(summaryLine(page)).toHaveCount(0);

  await visitPage(page, 'Settings');
  await expect(checklist(page)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#setup'; });
  const summary = checklist(page).locator('summary');
  await expect(summary).toContainText('2 of 5 done. Required steps done');
  await expect(summary.locator('..')).not.toHaveAttribute('open', '');
  await expect(checklist(page).locator('details')).not.toHaveAttribute('open', '');
  await expect(step(page, 'AI model')).toBeHidden();

  await summary.click();
  await expect(summary.locator('..')).toHaveAttribute('open', '');
  await expectStep(page, 'AI model', 'Done', 'Ready');
  await expectStep(page, 'Your projects', 'Done', '1 project');
  await expectStep(page, 'GitHub', 'Not done');
  await expectStep(page, 'Teammates', 'Not done');
  await expectStep(page, 'Phone alerts', 'Not done');
});

test('with every step done, the checklist reads 5 of 5 done and each step is marked done', async ({ page }) => {
  const { token } = await fixture();
  await mockSetup(page, { ready: true, repositories: ['local', 'fixture', 'acme-site', 'docs', 'shop'], github: 'connected', teammates: 2, phone: true });
  await signIn(page, token);
  await visitPage(page, 'Settings');
  await expect(checklist(page)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#setup'; });
  const summary = checklist(page).locator('summary');
  await expect(summary).toContainText('5 of 5 done');
  await expect(checklist(page).locator('details')).not.toHaveAttribute('open', '');
  await summary.click();
  await expectStep(page, 'Your projects', 'Done', '4 projects');
  await expectStep(page, 'GitHub', 'Done', 'Pull requests');
  await expectStep(page, 'Teammates', 'Done', '2 teammates');
  await expectStep(page, 'Phone alerts', 'Done', 'On');
});

test('someone with only a notebook has that step done, and all setup steps open that notebook list', async ({ page }) => {
  const { token } = await fixture();
  await mockSetup(page, { ready: false, repositories: ['local', 'house-plan'], github: 'not_connected', teammates: 0, phone: false });
  await page.route('**/ui/api/v1/folder/notebooks', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House plan' }] } }) : route.fallback());
  await signIn(page, token);
  await expect(summaryLine(page).locator('[data-message="note"]')).toHaveText('Still needed: an AI model.');
  await expect(summaryLine(page).locator('.done')).toHaveText('Project');
  await expect(summaryLine(page).getByRole('button', { name: 'New project' })).toHaveCount(0);
  await summaryLine(page).getByRole('link', { name: 'See all setup steps' }).click();
  await expectStep(page, 'Notes', 'Done', '1 project');
  await step(page, 'Notes').getByRole('link').click();
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
});

test('a submitter sees no setup line and no checklist', async ({ page }) => {
  const { submitterToken } = await fixture();
  await mockSetup(page, { ready: false, repositories: ['local'], github: 'not_connected', teammates: 0, phone: false });
  await signIn(page, submitterToken);
  await expect(page.getByRole('region', { name: 'Your tickets' })).toBeVisible();
  await expect(summaryLine(page)).toHaveCount(0);
  await page.evaluate(() => { window.location.hash = '#setup'; });
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(checklist(page)).toHaveCount(0);
  await expect(page.getByText('Set up Factory')).toHaveCount(0);
});

test('each step link scrolls to its own control', async ({ page }) => {
  const { token } = await fixture();
  await mockSetup(page, { ready: false, repositories: ['local'], github: 'not_connected', teammates: 0, phone: false });
  await signIn(page, token);
  await openSettings(page);
  const targets: [string, string, () => Locator][] = [
    ['Set up: Choose an AI model', '#agents/-', () => page.getByRole('region', { name: 'AI model', exact: true })],
    ['Set up: Go to project settings', '#add-project', () => page.locator('#add-project')],
    ['Set up: Go to GitHub settings', '#github', () => page.getByRole('heading', { name: 'GitHub', exact: true })],
    ['Set up: Go to Teammates', '#teammates', () => page.getByRole('heading', { name: 'Teammates', exact: true })],
  ];
  for (const [link, hash, target] of targets) {
    await page.evaluate(() => { window.location.hash = '#setup'; });
    await expect(checklist(page)).toBeInViewport();
    await checklist(page).getByRole('link', { name: link, exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`${hash}$`));
    await expect(target()).toBeInViewport();
  }
  await page.evaluate(() => { window.location.hash = '#setup'; });
  await checklist(page).getByRole('link', { name: 'Set up: Go to Notification settings', exact: true }).click();
  await expect(page).toHaveURL(/#settings\/notifications$/);
  await expect(page.getByRole('heading', { name: 'Notifications', exact: true })).toBeVisible();
  await expect(page.locator('.notify')).toBeInViewport();
});

for (const scheme of ['light', 'dark'] as const) {
  test(`on a 360px phone the setup line and the checklist fit without sideways scroll, ${scheme}`, async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 780 });
    await page.emulateMedia({ colorScheme: scheme });
    const { token } = await fixture();
    await mockSetup(page, { ready: false, repositories: ['local'], github: 'not_connected', teammates: 0, phone: false });
    await signIn(page, token);
    const noSidewaysScroll = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
    const tapSized = async (control: Locator) => expect((await control.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);

    await expect(summaryLine(page)).toBeVisible();
    await noSidewaysScroll();
    await expect(summaryLine(page).getByRole('button', { name: 'New project', exact: true })).toBeVisible();
    await tapSized(summaryLine(page).getByRole('button', { name: 'New project', exact: true }));
    for (const link of await summaryLine(page).getByRole('link').all()) await tapSized(link);

    await summaryLine(page).getByRole('link', { name: 'See all setup steps' }).click();
    await expect(checklist(page)).toBeVisible();
    await expect(step(page, 'Teammates')).toBeVisible();
    await noSidewaysScroll();
    await tapSized(checklist(page).locator('summary'));
    for (const link of await checklist(page).getByRole('link').all()) await tapSized(link);
  });
}
