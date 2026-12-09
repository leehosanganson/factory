import { expect, test } from '@playwright/test';
import type { Locator, Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// Issue intake Settings states. Each state is answered by a mocked intake read so the
// page shows the exact row a real check would leave behind. Screenshots are written only
// when INTAKE_UI_SHOT_DIR is set, so CI never writes them.
type Source = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };
type Reply = { status: number; body: unknown };

const intakePath = /\/ui\/api\/v1\/intake(\/.*)?$/;
const githubPath = /\/ui\/api\/v1\/github(\/.*)?$/;
const shotDir = process.env.INTAKE_UI_SHOT_DIR;
const viewports = [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const;
const intakeRegion = (page: Page) => page.getByRole('region', { name: 'Start work from GitHub issues', exact: true });
const openSettings = (page: Page) => page.locator('a[href="#harness"]').first().click();
const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// stubIntake answers the intake read (and any save) with the given sources or a plain reply.
async function stubIntake(page: Page, answer: Source[] | Reply, onSave?: (body: { enabled: boolean; label: string }) => Source) {
  await page.route(intakePath, (route: Route) => {
    const request = route.request();
    if (request.method() === 'PUT' && onSave) {
      const body = JSON.parse(request.postData() || '{}') as { enabled: boolean; label: string };
      return route.fulfill({ json: onSave(body) });
    }
    if (!Array.isArray(answer)) return route.fulfill({ status: answer.status, json: answer.body });
    return route.fulfill({ json: { sources: answer } });
  });
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openSettings(page);
  await expect(intakeRegion(page).getByRole('heading', { name: 'Start work from GitHub issues', exact: true })).toBeVisible();
}

// shoot captures the page at desktop and phone width, scrolling to scrollTo first when given, then restores the desktop size.
async function shoot(page: Page, name: string, scrollTo?: Locator) {
  if (!shotDir) return;
  await mkdir(shotDir, { recursive: true });
  for (const [label, viewport] of viewports) {
    await page.setViewportSize(viewport);
    await scrollTo?.scrollIntoViewIfNeeded();
    await page.screenshot({ path: join(shotDir, `${name}-${label}.png`), fullPage: true });
  }
  await page.setViewportSize(viewports[0][1]);
}

const project = (overrides: Partial<Source> = {}): Source => ({ alias: 'widgets', repository: 'octo/widgets', label: 'factory', enabled: true, last_error: '', ...overrides });

const states: [string, string, Source[] | Reply, string, string | undefined][] = [
  ['intake-off', 'Off for this project', [project({ enabled: false })], 'Factory has not checked yet.', undefined],
  ['intake-on-never-checked', 'On for this project', [project()], 'Factory has not checked yet.', undefined],
  ['intake-on-checked', 'On for this project', [project({ last_checked_at: minutesAgo(2) })], 'Last checked 2 minutes ago.', undefined],
  ['intake-issues-forbidden', 'On for this project', [project({ last_checked_at: minutesAgo(2), last_error: 'issues_forbidden' })], 'Last checked 2 minutes ago.', 'GitHub would not let Factory read issues. Your token needs Issues: Read and write.'],
  ['intake-token-rejected', 'On for this project', [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })], 'Last checked 2 minutes ago.', 'GitHub did not accept the token. Reconnect GitHub above.'],
  ['intake-rate-limited', 'On for this project', [project({ last_checked_at: minutesAgo(2), last_error: 'rate_limited' })], 'Last checked 2 minutes ago.', 'GitHub asked Factory to slow down. It will try again later.'],
  ['intake-not-available', '', { status: 503, body: { error: { code: 'durable_store_required', message: 'Issue intake needs the PostgreSQL store.' } } }, '', undefined],
];

for (const [name, switchName, answer, status, problem] of states) {
  test(`issue intake state: ${name}`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await stubIntake(page, answer);
    await signInAsOperator(page, fixture);
    const region = intakeRegion(page);
    if (switchName === '') {
      await expect(region.getByText('Issue intake needs the PostgreSQL store.')).toBeVisible();
    } else {
      const toggle = region.getByRole('switch', { name: switchName, exact: true });
      await expect(toggle).toBeVisible();
      await expect(toggle).toBeChecked({ checked: switchName.startsWith('On') });
      await expect(region.getByText(status, { exact: true })).toBeVisible();
      if (problem) await expect(region.getByRole('alert').filter({ hasText: problem })).toBeVisible();
    }
    await shoot(page, name, intakeRegion(page));
  });
}

test('the on/off switch saves at once and says so', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, [project({ enabled: false })], (body) => project({ enabled: body.enabled, label: body.label }));
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await region.getByRole('switch', { name: 'Off for this project', exact: true }).click();
  await expect(region.getByRole('switch', { name: 'On for this project', exact: true })).toBeChecked();
  await expect(region.getByText('Turned on.', { exact: false })).toBeVisible();
});

test('each project shows its own switch and label', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, [project(), project({ alias: 'site', repository: 'octo/site', enabled: false, last_checked_at: minutesAgo(5) })]);
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  const widgets = region.locator('.issue-intake-project').filter({ hasText: 'octo/widgets' });
  const site = region.locator('.issue-intake-project').filter({ hasText: 'octo/site' });
  await expect(widgets.getByRole('switch', { name: 'On for this project', exact: true })).toBeChecked();
  await expect(site.getByRole('switch', { name: 'Off for this project', exact: true })).not.toBeChecked();
  await expect(site.getByLabel('Label to watch')).toHaveValue('factory');
  await shoot(page, 'intake-two-projects', intakeRegion(page));
});

test('the full Settings page shows the GitHub card above the issue section', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  // The fixture does not proxy the AI model settings read, so the page stubs it, as the GitHub settings screenshots do.
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_online: false, execution_ready: false, worker_models: [] } }));
  await page.route(githubPath, (route) => route.fulfill({ json: { available: true, connected: true, login: 'octo-user', token_last_four: '1234', projects: [{ alias: 'widgets', repository: 'octo/widgets', base_branch: 'main' }] } }));
  await stubIntake(page, [project({ last_checked_at: minutesAgo(2) })]);
  await signInAsOperator(page, fixture);
  await expect(page.getByRole('region', { name: 'GitHub connection', exact: true })).toBeVisible();
  if (shotDir) {
    await mkdir(shotDir, { recursive: true });
    for (const [label, viewport] of viewports) {
      await page.setViewportSize(viewport);
      await page.screenshot({ path: join(shotDir, `settings-full-${label}.png`), fullPage: true });
    }
    await page.setViewportSize(viewports[0][1]);
  }
});

test('a request created from an issue appears on the board under Work', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const thread = { id: 'issue-thread', title: 'Issue 42: Fix the parser', status: 'in_progress', stopping: false, queued: true, created_at: minutesAgo(3), updated_at: minutesAgo(3) };
  await page.route('**/ui/api/v1/threads*', (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    return route.fulfill({ json: { threads: [thread], has_more: false } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-lane="work"]').getByText('Issue 42: Fix the parser')).toBeVisible();
  await shoot(page, 'board-issue-request');
});
