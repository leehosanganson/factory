import { visitPage, visitSettings } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Choosing how Factory checks a project when it is added or first set up, and the plain
// words on the main screens. The session, link, folder, thread and check-preset calls are
// mocked so each state is fixed. SETUP_SHOT_DIR set to a folder saves screenshots at 1280
// and 390 wide, in light and dark.
const shotDir = process.env.SETUP_SHOT_DIR;
const baseTime = '2026-12-12T09:00:00Z';
const unchecked = 'Factory found no tests or checks to run in this project.';
const helperStatus = /^Factory's helper is offline\. Start it to test models\./;

type Presets = { current: string; saves: string[] };

async function fixture(testInfo: { config: { metadata: Record<string, unknown> }; parallelIndex: number }): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function signIn(page: Page, runtime: Runtime) {
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// mockChecks answers one project's check preset and records each saved choice.
async function mockChecks(page: Page, presets: Presets) {
  await page.route('**/ui/api/v1/projects/*/checks', async (route: Route) => {
    const request = route.request();
    if (request.method() === 'PUT') {
      const body = request.postDataJSON() as { preset: string };
      presets.saves.push(body.preset);
      presets.current = body.preset;
    }
    const project = decodeURIComponent(new URL(request.url()).pathname.split('/')[5]);
    await route.fulfill({ json: { project, preset: presets.current } });
  });
}

// mockLinks lists the link projects and adds one named notes when the operator pastes a link.
async function mockLinks(page: Page) {
  const projects: { alias: string; url: string }[] = [];
  await page.route('**/ui/api/v1/git/projects', async (route: Route) => {
    const request = route.request();
    if (request.method() === 'POST') {
      const body = request.postDataJSON() as { url: string };
      const added = { alias: 'notes', url: body.url };
      projects.push(added);
      return route.fulfill({ status: 201, json: added });
    }
    return route.fulfill({ json: { available: true, projects } });
  });
}

// openSettings opens the Settings page, where the link, folder and AI model cards live.
async function openSettings(page: Page, section: 'ai-model' | 'code/link' | 'code/folder' | 'code/github') {
  await visitSettings(page, section);
  if (section === 'ai-model') return expect(page.getByRole('heading', { name: 'Teammates', level: 1, exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: { 'code/link': 'Public link', 'code/folder': 'Projects folder', 'code/github': 'GitHub' }[section], exact: true })).toBeVisible();
}

async function addLink(page: Page) {
  await openSettings(page, 'code/link');
  await page.getByRole('textbox', { name: 'Public link' }).fill('https://example.com/notes.git');
  await page.getByRole('button', { name: 'Add link', exact: true }).click();
  await expect(page.locator('.project-setup-checks')).toBeVisible();
}

test('adding a project offers the check choice, and saving it sets the first request\'s check', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  const presets: Presets = { current: 'automatic', saves: [] };
  await mockLinks(page);
  await mockChecks(page, presets);
  await signIn(page, runtime);
  await addLink(page);
  const setup = page.locator('.project-setup-checks');
  await expect(setup.getByRole('heading', { name: 'Check notes before its first ticket' })).toBeVisible();
  await expect(setup.getByRole('heading', { name: 'Check notes before its first ticket' })).toBeFocused();
  await expect(setup.getByText("Automatic runs the project's own tests, or checks the pages and links of a website that has none.", { exact: false })).toBeVisible();
  await expect(setup.getByRole('radio', { name: /Automatic/ })).toBeChecked();
  await setup.getByRole('radio', { name: /Check the website's pages and links/ }).check();
  await setup.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(setup.locator('.project-checks-status')).toHaveText("Saved. Factory will check this project's tickets this way.");
  expect(presets.saves).toEqual(['website']);
});

test('skipping the check choice saves nothing and keeps Automatic', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  const presets: Presets = { current: 'automatic', saves: [] };
  await mockLinks(page);
  await mockChecks(page, presets);
  await signIn(page, runtime);
  await addLink(page);
  const setup = page.locator('.project-setup-checks');
  await setup.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(page.locator('.project-setup-checks')).toHaveCount(0);
  expect(presets.saves).toEqual([]);
});

test('creating an empty project offers the check choice before its first ticket', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  const presets: Presets = { current: 'automatic', saves: [] };
  const folders = [{ name: 'site', versioned: true, state: 'ready', reason: '' }];
  await mockChecks(page, presets);
  await page.route('**/ui/api/v1/folder/**', async (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/ui/api/v1/folder/projects') {
      return route.fulfill({ json: { path: '~/.factory/projects', available: true, projects: folders, truncated: false, refresh_pending: false } });
    }
    if (path === '/ui/api/v1/folder/projects/new' && request.method() === 'POST') {
      const body = request.postDataJSON() as { name: string };
      folders.push({ name: body.name, versioned: true, state: 'ready', reason: '' });
      return route.fulfill({ status: 202, json: { id: 'act-new', status: 'queued', message: '' } });
    }
    if (path.startsWith('/ui/api/v1/folder/actions/')) {
      return route.fulfill({ json: { id: 'act-new', status: 'done', message: 'Created the empty project.' } });
    }
    return route.fulfill({ status: 404, json: { error: { message: 'Not found.' } } });
  });
  await signIn(page, runtime);
  await openSettings(page, 'code/folder');
  await page.getByLabel('Name for a new empty project').fill('notes');
  await page.getByRole('button', { name: 'Create empty project', exact: true }).click();
  const setup = page.locator('.project-setup-checks');
  await expect(setup.getByRole('heading', { name: 'Check notes before its first ticket' })).toBeVisible();
  await setup.getByRole('radio', { name: /I'll check it myself/ }).check();
  await setup.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(setup.locator('.project-checks-status')).toHaveText("Saved. Factory will check this project's tickets this way.");
  expect(presets.saves).toEqual(['none']);
});

test('the main screens use plain words for Factory\'s helper', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  await signIn(page, runtime);
  await openSettings(page, 'ai-model');
  await expect(page.getByText(helperStatus)).toBeVisible();
  const settings = page.getByRole('region', { name: 'AI model', exact: true });
  await expect(settings).not.toContainText('Worker');
  await page.getByRole("link", { name: "Schedules", exact: true }).click();
  await expect(page.getByRole('button', { name: 'New schedule', exact: true })).toBeVisible();
  await expect(page.locator('main')).not.toContainText('Worker');
});

async function mockGitHub(page: Page) {
  const projects: { alias: string; repository: string; base_branch: string }[] = [];
  await page.route('**/ui/api/v1/github', (route: Route) => route.fulfill({ json: { available: true, connected: true, login: 'octo', token_last_four: '1234', projects } }));
  await page.route('**/ui/api/v1/github/projects', async (route: Route) => {
    const body = route.request().postDataJSON() as { repository: string };
    const added = { alias: 'site', repository: body.repository, base_branch: 'main' };
    projects.push(added);
    return route.fulfill({ status: 201, json: added });
  });
}

test('adding a GitHub repository offers the check choice, which Done closes without saving', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  const presets: Presets = { current: 'automatic', saves: [] };
  await mockGitHub(page);
  await mockChecks(page, presets);
  await signIn(page, runtime);
  await openSettings(page, 'code/github');
  await page.getByLabel('Add a repository').fill('octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  const setup = page.locator('.project-setup-checks');
  await expect(setup.getByRole('heading', { name: 'Check site before its first ticket' })).toBeFocused();
  await expect(setup.getByRole('radio', { name: /Automatic/ })).toBeChecked();
  await setup.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(page.locator('.project-setup-checks')).toHaveCount(0);
  expect(presets.saves).toEqual([]);
  expect(presets.current).toBe('automatic');
});

test('setting up version control for a folder project offers the check choice', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  const presets: Presets = { current: 'automatic', saves: [] };
  const folders = [{ name: 'notes', versioned: false, state: 'needs_version_control', reason: '' }];
  await mockChecks(page, presets);
  await page.route('**/ui/api/v1/folder/**', async (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/ui/api/v1/folder/projects') {
      return route.fulfill({ json: { path: '~/.factory/projects', available: true, projects: folders, truncated: false, refresh_pending: false } });
    }
    if (path === '/ui/api/v1/folder/projects/notes/setup' && request.method() === 'POST') {
      folders[0] = { name: 'notes', versioned: true, state: 'ready', reason: '' };
      return route.fulfill({ status: 202, json: { id: 'act-setup', status: 'queued', message: '' } });
    }
    if (path.startsWith('/ui/api/v1/folder/actions/')) {
      return route.fulfill({ json: { id: 'act-setup', status: 'done', message: 'Set up version control for notes.' } });
    }
    return route.fulfill({ status: 404, json: { error: { message: 'Not found.' } } });
  });
  await signIn(page, runtime);
  await openSettings(page, 'code/folder');
  await page.getByRole('button', { name: 'Set up notes to track changes', exact: true }).click();
  const setup = page.locator('.project-setup-checks');
  await expect(setup.getByRole('heading', { name: 'Check notes before its first ticket' })).toBeVisible();
  await setup.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(page.locator('.project-setup-checks')).toHaveCount(0);
  expect(presets.saves).toEqual([]);
});

// mockRequests answers three finished requests and two helper sessions, a small realistic set for the screenshots.
async function mockRequests(page: Page) {
  const requests = [
    { id: 'shot-req-1', title: 'Write the spring menu page', task: 'Write the spring menu page.' },
    { id: 'shot-req-2', title: 'Fix the broken links', task: 'Fix the broken links on the contact page.' },
    { id: 'shot-req-3', title: 'Add a contact form', task: 'Add a contact form to the home page.' },
  ];
  const threads = requests.map((item) => ({ id: item.id, status: 'done', created_at: baseTime, updated_at: baseTime, completed_at: baseTime, mine: true, project: 'notes', title: item.title }));
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads } }));
  for (const item of requests) {
    const thread = threads.find((value) => value.id === item.id);
    const job = { id: `${item.id}-job`, status: 'succeeded', created_at: baseTime, updated_at: baseTime, specification: { repository: 'notes', task: item.task }, reply: 'Done.', verification: { checks: [], limitations: [unchecked] } };
    await page.route(`**/ui/api/v1/threads/${item.id}`, (route: Route) => route.fulfill({ json: { thread, jobs: [job] } }));
  }
  const sessions = [
    { id: 'session-1', principal_id: 'helper-1', status: 'active', created_at: baseTime, retired_at: null, heartbeat_at: baseTime },
    { id: 'session-2', principal_id: 'helper-2', status: 'active', created_at: baseTime, retired_at: null, heartbeat_at: baseTime },
  ];
  await page.route('**/ui/api/v1/worker-sessions*', (route: Route) => route.fulfill({ json: { sessions, has_more: false } }));
}

for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`request review and request form at ${width} wide, ${scheme}`, async ({ page }, testInfo) => {
      test.skip(!shotDir, 'SETUP_SHOT_DIR is not set');
      const runtime = await fixture(testInfo);
      const dir = `${shotDir}`;
      await mkdir(dir, { recursive: true });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme });
      await mockRequests(page);
      await signIn(page, runtime);
      await page.locator('[data-thread-id="shot-req-1"]').click();
      const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
      await expect(review.getByRole('heading', { level: 2 })).toBeVisible();
      // The review screen shows only the request board and its review, never the Settings page.
      await expect(page.getByRole('region', { name: 'AI model', exact: true })).toHaveCount(0);
      await expect(page.getByRole('complementary', { name: 'Workspace navigation', includeHidden: true })).toHaveCount(1);
      await review.screenshot({ path: `${dir}/request-review-${width}-${scheme}.png` });

      await page.keyboard.press('Escape');
      await expect(review).toBeHidden();
      await visitPage(page, 'Schedules');
      await page.getByRole('button', { name: 'New schedule', exact: true }).click();
      const form = page.getByRole('dialog', { name: 'New schedule', exact: true });
      await expect(form.getByRole('button', { name: 'Create schedule', exact: true })).toBeVisible();
      await form.screenshot({ path: `${dir}/schedule-form-${width}-${scheme}.png` });
    });
  }
}
