import { visitPage, visitSettings } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Issue intake Settings states. Each state answers the intake read and the GitHub status read
// so the page shows a believable combination, as a real Controller would. Screenshots are
// written only when INTAKE_UI_SHOT_DIR is set, so CI never writes them.
type Source = { alias: string; repository: string; label: string; enabled: boolean; last_checked_at?: string; last_error: string };
type Reply = { status: number; body: unknown };
type GitHubStatus = { available: boolean; connected: boolean; login?: string; token_last_four?: string; projects: { alias: string; repository: string; base_branch: string }[] };

const intakePath = /\/ui\/api\/v1\/intake(\/.*)?$/;
const githubPath = /\/ui\/api\/v1\/github(\/.*)?$/;
const shotDir = process.env.INTAKE_UI_SHOT_DIR;
const viewports = [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const;
const intakeRegion = (page: Page) => page.getByRole('region', { name: 'Issue intake', exact: true });
const projectSwitch = (region: Locator, repository: string) => region.getByRole('switch', { name: `Start work from issues in ${repository}:` });
const openSettings = (page: Page) => page.evaluate(() => { location.hash = '#settings/issues'; });
const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();

const githubConnected: GitHubStatus = { available: true, connected: true, login: 'octo-user', token_last_four: '1234', projects: [{ alias: 'widgets', repository: 'octo/widgets', base_branch: 'main' }] };
const githubNotConnected: GitHubStatus = { available: true, connected: false, projects: [] };
const githubNotSetUp: GitHubStatus = { available: false, connected: false, projects: [] };

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// stubIntake answers the intake read with the given sources, or a plain reply, and records saves.
async function stubIntake(page: Page, answer: { sources: Source[] } | Reply, onSave?: (body: { enabled: boolean; label: string }) => Source) {
  await page.route(intakePath, (route: Route) => {
    const request = route.request();
    if (request.method() === 'PUT' && onSave) {
      const body = JSON.parse(request.postData() || '{}') as { enabled: boolean; label: string };
      const saved = onSave(body);
      if ('sources' in answer) answer.sources = answer.sources.map(item => item.alias === saved.alias ? saved : item);
      return route.fulfill({ json: saved });
    }
    if ('status' in answer) return route.fulfill({ status: answer.status, json: answer.body });
    return route.fulfill({ json: { sources: answer.sources } });
  });
}

// stubGitHub answers the GitHub status read that the GitHub card and the intake card both use.
async function stubGitHub(page: Page, status: GitHubStatus) {
  await page.route(githubPath, (route) => route.fulfill({ json: status }));
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openSettings(page);
  await expect(page.getByRole('heading', { level: 1, name: 'Issue intake', exact: true })).toBeVisible();
}

// shoot captures the page at desktop and phone width, then restores the desktop size.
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

const unavailableCopy = "GitHub issue checking isn't available in this copy of Factory.";
const notSetUpCopy = 'GitHub isn’t set up on this server. GitHub settings';

// Each state: name, the intake answer, the GitHub status, whether the switch is on, the status line, and an optional alert.
const states: [string, { sources: Source[] } | Reply, GitHubStatus, boolean | null, string | null, string | null][] = [
  ['intake-off', { sources: [project({ enabled: false })] }, githubConnected, false, null, null],
  ['intake-on-never-checked', { sources: [project()] }, githubConnected, true, null, null],
  ['intake-on-checked', { sources: [project({ last_checked_at: minutesAgo(2) })] }, githubConnected, true, null, null],
  ['intake-issues-forbidden', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'issues_forbidden' })] }, githubConnected, true, null, 'GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.'],
  ['intake-token-rejected', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] }, githubConnected, true, null, 'GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.'],
  ['intake-rate-limited', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'rate_limited' })] }, githubConnected, true, null, 'GitHub asked Factory to slow down. It will try again later.'],
  ['intake-owner-no-access', { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'owner_no_access' })] }, githubConnected, true, null, 'The person these issues are for cannot open this project.'],
  ['intake-github-not-connected', { sources: [project({ enabled: false })] }, githubNotConnected, null, null, 'Factory needs GitHub to watch issues. Connect GitHub'],
  ['intake-github-not-set-up', { sources: [project({ enabled: false })] }, githubNotSetUp, null, null, notSetUpCopy],
  ['intake-not-available', { status: 503, body: { error: { code: 'durable_store_required', message: 'Issue intake needs the PostgreSQL store.' } } }, githubConnected, null, null, unavailableCopy],
];

for (const [name, answer, github, on, status, problem] of states) {
  test(`issue intake state: ${name}`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await stubIntake(page, answer);
    await stubGitHub(page, github);
    await signInAsOperator(page, fixture);
    const region = intakeRegion(page);
    if (on === null) {
      await expect(region).toContainText(problem ?? '');
      await expect(region.getByRole('switch')).toHaveCount(0);
    } else {
      const toggle = projectSwitch(region, 'octo/widgets');
      await expect(toggle).toBeVisible();
      await expect(toggle).toBeChecked({ checked: on });
      await expect(toggle).toHaveAccessibleName(`Start work from issues in octo/widgets: ${on ? 'On' : 'Off'}`);
      await expect(region).not.toContainText('Factory has not checked yet.');
      if (status) await expect(region.locator('[data-message="note"]').filter({ hasText: status })).toBeVisible();
      if (problem) await expect(region.locator('[data-message="error"]').filter({ hasText: problem })).toBeVisible();
    }
    await shoot(page, name, region);
  });
}

test('the switch is a visible control that saves at once and says so', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] }, (body) => project({ enabled: body.enabled, label: body.label }));
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.getByText('Anyone who can add the label can start agent work.')).toBeVisible();
  await region.getByRole('button', { name: 'How issue intake works' }).click();
  await expect(region.getByText(/Factory checks open issues about once a minute/)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(projectSwitch(region, 'octo/widgets')).toHaveAttribute('type', 'checkbox');
  await expect(projectSwitch(region, 'octo/widgets')).not.toBeChecked();
  await projectSwitch(region, 'octo/widgets').click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeChecked();
  await expect(projectSwitch(region, 'octo/widgets')).toHaveAccessibleName(/: On$/);
  await expect(region.locator('[data-message="note"]').filter({ hasText: 'Turned on.' })).toBeVisible();
});

// elementShot saves one card at desktop and phone width when INTAKE_UI_SHOT_DIR is set, for the next-step states.
async function elementShot(page: Page, region: Locator, name: string) {
  if (!shotDir) return;
  await mkdir(shotDir, { recursive: true });
  for (const [label, viewport] of viewports) {
    await page.setViewportSize(viewport);
    await region.screenshot({ path: join(shotDir, `element-${name}-${label}.png`) });
  }
  await page.setViewportSize(viewports[0][1]);
}

const tokenLinkHref = /^https:\/\/github\.com\/settings\/personal-access-tokens\/new\?/;

test('a forbidden token points to the GitHub card with one control, and offers no token link here', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'issues_forbidden' })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.getByRole('link')).toHaveCount(0);
  await expect(region.getByRole('button', { name: 'Fix this in GitHub settings', exact: true })).toBeVisible();
  await elementShot(page, region, 'intake-issues-forbidden');
});

test('Connect GitHub first has one control that focuses the token field', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubNotConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await elementShot(page, region, 'intake-github-not-connected');
  await region.getByRole('link', { name: 'Connect GitHub', exact: true }).click();
  await expect(page.getByLabel('GitHub token', { exact: true })).toBeFocused();
});

test('a rejected token has one control that moves to a new-token link in the GitHub card, and no token link in the intake card', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.getByRole('link')).toHaveCount(0);
  await expect(region.getByRole('button', { name: 'Fix this in GitHub settings', exact: true })).toHaveClass(/secondary/);
  await elementShot(page, region, 'intake-token-rejected');
  await region.getByRole('button', { name: 'Fix this in GitHub settings', exact: true }).click();
  await expect(page.locator('section.github-settings').first().getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toBeVisible();
  const link = page.locator('#github-new-token');
  await expect(link).toBeFocused();
  await expect(link).toHaveAttribute('href', tokenLinkHref);
  await expect(link).toBeInViewport();
  await elementShot(page, page.locator('.github-settings').first(), 'github-after-fix');
});

test('an intake card with no GitHub routes on this copy is hidden, not left loading', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { status: 404, body: { error: { code: 'not_found', message: 'Not found.' } } });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Settings');
  await expect(page.locator('.settings-list a[href="#settings/issues"]')).toHaveCount(0);
  await visitSettings(page, 'code/github');
  await expect(page.getByRole('heading', { level: 1, name: 'GitHub' })).toBeVisible();
  await expect(intakeRegion(page)).toHaveCount(0);
  await expect(page.getByText('Loading issue settings...', { exact: false })).toHaveCount(0);
});

test('a repository that was disconnected has a control that focuses the Add repository field', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'project_disconnected' })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await elementShot(page, region, 'intake-project-disconnected');
  await region.getByRole('button', { name: 'Add octo/widgets again', exact: true }).click();
  await expect(page.getByLabel('Add a repository', { exact: true })).toBeFocused();
});

test('a label another copy already watches has a control that focuses the label field', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'owner_changed' })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.locator('[data-message="error"]')).toContainText('Another copy of Factory already uses this label for this project.');
  await region.getByRole('button', { name: 'Change the label', exact: true }).click();
  await expect(region.getByLabel('Label to watch')).toBeFocused();
  await elementShot(page, region, 'intake-owner-changed');
});

test('a busy poller says what to do if it keeps happening, with no dead end', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'poller_busy' })] });
  await signInAsOperator(page, fixture);
  await expect(intakeRegion(page).locator('[data-message="error"]').filter({ hasText: 'close the other Factory copy that uses this database' })).toBeVisible();
});

test('a Factory that is starting is not called unavailable, and Try again reloads the settings', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  let fetches = 0;
  await page.route(intakePath, (route) => {
    fetches += 1;
    if (fetches === 1) return route.fulfill({ status: 503, json: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } });
    return route.fulfill({ json: { sources: [project({ last_checked_at: minutesAgo(2) })] } });
  });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.locator('[data-message="error"]').filter({ hasText: 'Factory is starting or busy' })).toBeVisible();
  await expect(region).not.toContainText('PostgreSQL');
  await elementShot(page, region, 'intake-starting');
  const before = fetches;
  await region.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeVisible();
  expect(fetches).toBeGreaterThan(before);
});

test('issue settings say Factory is starting when the GitHub read is not ready either', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let starting = true;
  const notReady = { status: 503, json: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } };
  await page.route(githubPath, (route) => route.fulfill(starting ? notReady : { json: githubConnected }));
  await page.route(intakePath, (route) => route.fulfill(starting ? notReady : { json: { sources: [project()] } }));
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.locator('[data-message="error"] span')).toHaveText('Factory is starting or busy. Wait a moment.');
  starting = false;
  await region.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeVisible();
});

test('a failed load of issue settings says so briefly and offers Try again', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  let fetches = 0;
  await page.route(intakePath, (route) => {
    fetches += 1;
    if (fetches === 1) return route.fulfill({ status: 500, json: {} });
    return route.fulfill({ json: { sources: [project({ enabled: false })] } });
  });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await expect(region.locator('[data-message="error"]').filter({ hasText: 'Factory could not load issue settings.' })).toBeVisible();
  await elementShot(page, region, 'intake-load-error');
  await region.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeVisible();
});

test('clicking outside the switch track in the label also toggles intake', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let saves = 0;
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] }, (body) => {
    saves += 1;
    return project({ enabled: body.enabled, label: body.label });
  });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  const row = region.locator('.issue-intake-project').filter({ hasText: 'octo/widgets' }).locator('.issue-intake-toggle');
  await row.getByRole('switch').click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeChecked();
  expect(saves).toBe(1);
  await row.click({ position: { x: 5, y: 2 } });
  await expect(projectSwitch(region, 'octo/widgets')).not.toBeChecked();
  expect(saves).toBe(2);
});

test('the phone tap target for the switch row is at least 44px tall', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await page.setViewportSize({ width: 390, height: 844 });
  await signInAsOperator(page, fixture);
  const row = intakeRegion(page).locator('.issue-intake-toggle').first();
  const box = await row.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  const style = await row.evaluate((element) => getComputedStyle(element).minHeight);
  expect(parseFloat(style)).toBeGreaterThanOrEqual(44);
  const track = await intakeRegion(page).getByRole("switch").first().boundingBox();
  expect(Math.round(track?.width ?? 0)).toBe(44);
  expect(Math.round(track?.height ?? 0)).toBe(24);
});

test('the label can be edited while intake is off, and the page says it takes effect when turned on', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  await region.getByRole('button', { name: 'Edit label factory for octo/widgets', exact: true }).click();
  await expect(region.getByLabel('Label to watch')).toBeEditable();
  await expect(region.getByText('This label takes effect when you turn intake on.')).toBeVisible();
});

test('each project has its own row, switch and status', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project(), project({ alias: 'site', repository: 'octo/site', enabled: false, last_checked_at: minutesAgo(5) })] });
  await signInAsOperator(page, fixture);
  const region = intakeRegion(page);
  const widgets = region.locator('.issue-intake-project').filter({ hasText: 'octo/widgets' });
  const site = region.locator('.issue-intake-project').filter({ hasText: 'octo/site' });
  await expect(projectSwitch(widgets, 'octo/widgets')).toBeChecked();
  await expect(projectSwitch(site, 'octo/site')).not.toBeChecked();
  await expect(projectSwitch(site, 'octo/site')).toHaveAccessibleName(/: Off$/);
  await site.getByRole('button', { name: 'Edit label factory for octo/site', exact: true }).click();
  await expect(site.getByLabel('Label to watch')).toHaveValue('factory');
  await shoot(page, 'intake-two-projects', region);
});

test('the GitHub card opens separately from issue intake', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  // The fixture does not proxy the AI model settings read, so the page stubs it, as the GitHub settings screenshots do.
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_online: false, execution_ready: false, worker_models: [] } }));
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2) })] });
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'code/github');
  await expect(intakeRegion(page)).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'GitHub', exact: true })).toBeVisible();
  if (shotDir) {
    await mkdir(shotDir, { recursive: true });
    for (const [label, viewport] of viewports) {
      await page.setViewportSize(viewport);
      await page.screenshot({ path: join(shotDir, `settings-full-${label}.png`), fullPage: true });
    }
    await page.setViewportSize(viewports[0][1]);
  }
});

test('a request created from an issue appears on the board under Working', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const thread = { id: 'issue-thread', title: 'Issue 42: Fix the parser', status: 'in_progress', stopping: false, queued: true, created_at: minutesAgo(3), updated_at: minutesAgo(3) };
  await page.route('**/ui/api/v1/threads*', (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    return route.fulfill({ json: { threads: [thread], has_more: false } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Working', exact: true }).getByText('Issue 42: Fix the parser')).toBeVisible();
  await shoot(page, 'board-issue-request');
});

test('disconnecting GitHub clears the token notice and makes intake read again', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let connectedNow = true;
  await page.route(githubPath, (route) => {
    if (route.request().method() === 'DELETE') {
      connectedNow = false;
      return route.fulfill({ json: githubNotConnected });
    }
    return route.fulfill({ json: connectedNow ? githubConnected : githubNotConnected });
  });
  let intakeReads = 0;
  await page.route(intakePath, (route) => {
    intakeReads += 1;
    return route.fulfill({ json: { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] } });
  });
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'code/github');
  const card = page.locator('section.github-settings').first();
  await expect(card.getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toBeVisible();
  const before = intakeReads;
  await page.locator('#github-disconnect').click();
  await page.getByRole('button', { name: 'Yes, disconnect GitHub', exact: true }).click();
  await expect(card.getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toHaveCount(0);
  await expect(page.locator('#github-new-token')).toHaveCount(0);
  await expect.poll(() => intakeReads).toBeGreaterThan(before);
  await visitSettings(page, 'issues');
  await expect(intakeRegion(page).getByText('Factory needs GitHub to watch issues. Connect GitHub', { exact: true })).toBeVisible();
});

test('turning off the project with the token problem clears the GitHub card notice', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] }, (body) => project({ enabled: body.enabled, label: body.label }));
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'code/github');
  await expect(page.locator('#github-new-token')).toBeVisible();
  await visitSettings(page, 'issues');
  await projectSwitch(intakeRegion(page), 'octo/widgets').click();
  await expect(projectSwitch(intakeRegion(page), 'octo/widgets')).not.toBeChecked();
  await visitSettings(page, 'code/github');
  await expect(page.locator('#github-disconnect')).toBeVisible();
  await expect(page.locator('#github-new-token')).toHaveCount(0);
  await expect(page.locator('section.github-settings').first().getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toHaveCount(0);
});

test('Fix moves to the GitHub heading when the GitHub card cannot load', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] });
  await signInAsOperator(page, fixture);
  await expect(intakeRegion(page).getByRole('button', { name: 'Fix this in GitHub settings', exact: true })).toBeVisible();
  await page.route(githubPath, route => route.fulfill({ status: 500, json: {} }));
  await intakeRegion(page).getByRole('button', { name: 'Fix this in GitHub settings', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Factory could not load your GitHub settings.' })).toBeVisible();
  await expect(page.getByRole('heading', { level: 1, name: 'GitHub' })).toBeFocused();
});

test('a disconnect that fails keeps the token notice and its new-token link', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await page.route(githubPath, (route) => {
    if (route.request().method() === 'DELETE') {
      return route.fulfill({ status: 500, json: { error: { code: 'github_save_failed', message: 'Factory could not forget the GitHub connection.' } } });
    }
    return route.fulfill({ json: githubConnected });
  });
  await stubIntake(page, { sources: [project({ last_checked_at: minutesAgo(2), last_error: 'token_rejected' })] });
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'code/github');
  const card = page.locator('section.github-settings').first();
  await page.locator('#github-disconnect').click();
  await page.getByRole('button', { name: 'Yes, disconnect GitHub', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'Factory could not forget the GitHub connection.' })).toBeVisible();
  await expect(card.getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toBeVisible();
  await expect(page.locator('#github-new-token')).toBeVisible();
});

test('after GitHub is reconnected, the token notice does not come back', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let connectedNow = true;
  let reconnected = false;
  let intakeReadsAfterConnect = 0;
  await page.route(githubPath, (route) => {
    const method = route.request().method();
    if (method === 'DELETE') {
      connectedNow = false;
      return route.fulfill({ json: githubNotConnected });
    }
    if (method === 'POST') {
      connectedNow = true;
      reconnected = true;
      return route.fulfill({ json: githubConnected });
    }
    return route.fulfill({ json: connectedNow ? githubConnected : githubNotConnected });
  });
  // The Controller clears token errors when a new token is connected, so the next intake read has none.
  await page.route(intakePath, (route) => {
    if (reconnected) intakeReadsAfterConnect += 1;
    return route.fulfill({ json: { sources: [project({ last_checked_at: minutesAgo(2), last_error: reconnected ? '' : 'token_rejected' })] } });
  });
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'code/github');
  const card = page.locator('section.github-settings').first();
  await expect(card.getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toBeVisible();
  await page.locator('#github-disconnect').click();
  await page.getByRole('button', { name: 'Yes, disconnect GitHub', exact: true }).click();
  await expect(page.locator('#github-new-token')).toHaveCount(0);
  await page.getByLabel('GitHub token', { exact: true }).fill('github_pat_example');
  await page.getByRole('button', { name: 'Connect', exact: true }).click();
  await expect(page.locator('#github-disconnect')).toBeVisible();
  await expect.poll(() => intakeReadsAfterConnect).toBeGreaterThan(0);
  await expect(card.getByText('GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.', { exact: true })).toHaveCount(0);
  await expect(page.locator('#github-new-token')).toHaveCount(0);
});

test('the switch saves immediately without applying an unsaved label', async ({ page }) => {
  const writes: { enabled: boolean; label: string }[] = [];
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] }, body => {
    writes.push(body);
    return project(body);
  });
  await signInAsOperator(page, await runtime());
  const region = intakeRegion(page);
  await region.getByRole('button', { name: 'Edit label factory for octo/widgets', exact: true }).click();
  const field = region.getByLabel('Label to watch');
  await expect(field).toBeFocused();
  const save = region.getByRole('button', { name: 'Save label' });
  await expect(save).toHaveCount(0);
  await field.fill('build');
  await projectSwitch(region, 'octo/widgets').click();
  await expect(projectSwitch(region, 'octo/widgets')).toBeChecked();
  expect(writes).toEqual([{ enabled: true, label: 'factory' }]);
  await expect(field).toHaveValue('build');
  await save.click();
  await expect(save).toHaveCount(0);
  expect(writes).toEqual([{ enabled: true, label: 'factory' }, { enabled: true, label: 'build' }]);
  await expect(region.getByRole('button', { name: 'Edit label build for octo/widgets' })).toBeFocused();
});


test('failed saves keep the previous switch and the typed label until cancelled', async ({ page }) => {
  await stubGitHub(page, githubConnected);
  await stubIntake(page, { sources: [project({ enabled: false })] });
  await signInAsOperator(page, await runtime());
  await page.route('**/ui/api/v1/intake/widgets', route => route.fulfill({ status: 500, json: {} }));
  const region = intakeRegion(page);
  const toggle = projectSwitch(region, 'octo/widgets');
  await toggle.click();
  await expect(region.getByText(/could not save/)).toBeVisible();
  await expect(toggle).not.toBeChecked();
  const edit = region.getByRole('button', { name: 'Edit label factory for octo/widgets' });
  await edit.click();
  const field = region.getByLabel('Label to watch');
  await expect(field).toBeFocused();
  await field.fill('review');
  await region.getByRole('button', { name: 'Save label' }).click();
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(field).toHaveValue('review');
  await region.getByRole('button', { name: 'Cancel' }).click();
  await expect(edit).toBeFocused();
  await edit.click();
  await expect(field).toHaveValue('factory');
});
