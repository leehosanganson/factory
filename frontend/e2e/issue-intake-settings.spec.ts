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
const projectSwitch = (region: Locator, repository: string) => region.getByRole('switch', { name: `Start work from issues in ${repository}`, exact: true });
const openSettings = (page: Page) => page.locator('a[href="#harness"]').first().click();
const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// stubIntake answers the intake read with the given sources (and whether GitHub is connected), or a plain reply.
async function stubIntake(page: Page, answer: { sources: Source[]; connected?: boolean } | Reply, onSave?: (body: { enabled: boolean; label: string }) => Source) {
  await page.route(intakePath, (route: Route) => {
    const request = route.request();
    if (request.method() === 'PUT' && onSave) {
      const body = JSON.parse(request.postData() || '{}') as { enabled: boolean; label: string };
      return route.fulfill({ json: onSave(body) });
    }
    if ('status' in answer) return route.fulfill({ status: answer.status, json: answer.body });
    return route.fulfill({ json: { connected: answer.connected ?? true, sources: answer.sources } });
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

// Each state: name, the intake answer, whether the switch is on, the status line, and an optional alert.
const states: [string, { sources: Source[]; connected?: boolean } | Reply, boolean | null, string | null, string | null][] = [
  ['intake-off', { sources: [project({ enabled: false })] }, false, 'Off. Factory is not checking this project.', null],
  ['intake-on-never-checked', { sources: [project()] }, true, 'Factory has not checked yet.', null],
  ['intake-on-checked', { sources: [project({ last_checked_at: minutesAgo(2) })] }, true, 'Last checked 2 minutes ago.', null],
  ['intake-issues-forbidden', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'issues_forbidden' })] }, true, 'Last checked 2 minutes ago.', 'GitHub would not let Factory read issues. Your token needs Issues: Read and write.'],
  ['intake-token-rejected', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] }, true, 'Last checked 2 minutes ago.', 'GitHub did not accept the token. Reconnect GitHub above.'],
  ['intake-rate-limited', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'rate_limited' })] }, true, 'Last checked 2 minutes ago.', 'GitHub asked Factory to slow down. It will try again later.'],
  ['intake-github-not-connected', { sources: [project({ enabled: false })], connected: false }, false, null, 'Connect GitHub above first.'],
  ['intake-not-available', { status: 503, body: { error: { code: 'durable_store_required', message: 'Issue intake needs the PostgreSQL store.' } } }, null, null, null],
];

for (const [name, answer, on, status, problem] of states) {
  test(`issue intake state: ${name}`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await stubIntake(page, answer);
    await signInAsOperator(page, fixture);
    const region = intakeRegion(page);
    if (on === null) {
      await expect(region.getByText("This copy of Factory can't start work from GitHub issues. Ask whoever runs Factory to switch to the PostgreSQL store. (needs PostgreSQL)", { exact: true })).toBeVisible();
    } else {
      const toggle = projectSwitch(region, 'octo/widgets');
      await expect(toggle).toBeVisible();
      await expect(toggle).toBeChecked({ checked: on });
      await expect(region.getByText(on ? 'On' : 'Off', { exact: true })).toBeVisible();
      if (status) await expect(region.getByRole('status').filter({ hasText: status })).toBeVisible();
      if (problem) await expect(region.getByRole('alert').filter({ hasText: problem })).toBeVisible();
    }
    await shoot(page, name, region);
  });
}

test('the switch is a visible control that saves at once and says so', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, { sources: [project({ enabled: false })] }, (body) => project({ enabled: body.enabled, label: body.label }));
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await projectSwitch(region, 'octo/widgets').click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeChecked();
  await expect(region.getByText('On', { exact: true })).toBeVisible();
  await expect(region.getByRole('status').filter({ hasText: 'Turned on.' })).toBeVisible();
});

test('the phone tap target for the switch row is at least 44px tall', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await page.setViewportSize({ width: 390, height: 844 });
  await signInAsOperator(page, fixture);
  const row = intakeRegion(page).locator('.issue-intake-toggle').first();
  const box = await row.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  const style = await row.evaluate((element) => getComputedStyle(element).minHeight);
  expect(parseFloat(style)).toBeGreaterThanOrEqual(44);
});

test('the label can be edited while intake is off, and the page says it takes effect when turned on', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.getByLabel('Label to watch')).toBeEditable();
  await expect(region.getByText('This label takes effect when you turn intake on.')).toBeVisible();
});

test('each project has its own block, switch and status', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubIntake(page, { sources: [project(), project({ alias: 'site', repository: 'octo/site', enabled: false, last_checked_at: minutesAgo(5) })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  const widgets = region.locator('.issue-intake-project').filter({ hasText: 'octo/widgets' });
  const site = region.locator('.issue-intake-project').filter({ hasText: 'octo/site' });
  await expect(projectSwitch(widgets, 'octo/widgets')).toBeChecked();
  await expect(projectSwitch(site, 'octo/site')).not.toBeChecked();
  await expect(site.getByRole('status')).toHaveText('Off. Factory is not checking this project.');
  await expect(site.getByLabel('Label to watch')).toHaveValue('factory');
  await shoot(page, 'intake-two-projects', region);
});

test('the full Settings page shows the GitHub card above the issue section', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  // The fixture does not proxy the AI model settings read, so the page stubs it, as the GitHub settings screenshots do.
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_online: false, execution_ready: false, worker_models: [] } }));
  await page.route(githubPath, (route) => route.fulfill({ json: { available: true, connected: true, login: 'octo-user', token_last_four: '1234', projects: [{ alias: 'widgets', repository: 'octo/widgets', base_branch: 'main' }] } }));
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2) })] });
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
