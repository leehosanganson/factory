import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Choosing how Factory checks a project when it is added or first set up, and the plain
// words on the main screens. The session, link, folder, thread and check-preset calls are
// mocked so each state is fixed. SETUP_SHOT_DIR set to a folder saves screenshots at 1280
// and 390 wide, in light and dark.
const shotDir = process.env.SETUP_SHOT_DIR;
const baseTime = '2026-12-12T09:00:00Z';
const threadID = 'setup-checks-thread';
const unchecked = 'Factory found no tests or checks to run in this project.';
const helperSentence = "Factory's helper is the program on this computer that carries out your requests.";

type Presets = { current: string; saves: string[] };

async function fixture(testInfo: { config: { metadata: Record<string, unknown> } }): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function signIn(page: Page, runtime: Runtime) {
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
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
async function openSettings(page: Page) {
  await page.getByRole('button', { name: 'Settings', exact: true }).or(page.getByRole('link', { name: 'Settings', exact: true })).first().click();
  await expect(page.getByRole("heading", { name: "AI model settings", exact: true })).toBeVisible();
}

async function addLink(page: Page) {
  await openSettings(page);
  await page.getByLabel('Public link').fill('https://example.com/notes.git');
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
  await expect(setup.getByRole('heading', { name: 'Check notes before its first request' })).toBeVisible();
  await expect(setup.getByText('Automatic runs the tests and checks the project already has', { exact: false })).toBeVisible();
  await expect(setup.getByRole('radio', { name: /Automatic/ })).toBeChecked();
  await setup.getByRole('radio', { name: /Check the website's pages and links/ }).check();
  await setup.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(setup.locator('.project-checks-status')).toHaveText("Saved. Factory will check this project's requests this way.");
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

test('creating an empty project offers the check choice before its first request', async ({ page }, testInfo) => {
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
  await openSettings(page);
  await page.getByLabel('Name for a new empty project').fill('notes');
  await page.getByRole('button', { name: 'Create empty project', exact: true }).click();
  const setup = page.locator('.project-setup-checks');
  await expect(setup.getByRole('heading', { name: 'Check notes before its first request' })).toBeVisible();
  await setup.getByRole('radio', { name: /I'll check it myself/ }).check();
  await setup.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(setup.locator('.project-checks-status')).toHaveText("Saved. Factory will check this project's requests this way.");
  expect(presets.saves).toEqual(['none']);
});

test('the main screens use plain words for Factory\'s helper', async ({ page }, testInfo) => {
  const runtime = await fixture(testInfo);
  await signIn(page, runtime);
  await openSettings(page);
  await expect(page.getByText(helperSentence, { exact: false }).first()).toBeVisible();
  const settings = page.locator('section', { has: page.getByRole('heading', { name: 'AI model settings', exact: true }) });
  await expect(settings).not.toContainText('Worker');
  await page.getByRole("link", { name: "Tasks and schedules", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Send a request", exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send request', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Queue a request' })).toHaveCount(0);
});

async function mockThread(page: Page) {
  const thread = { id: threadID, status: 'done', created_at: baseTime, updated_at: baseTime, completed_at: baseTime, mine: true, project: 'fixture', title: 'Write notes' };
  const job = { id: 'setup-checks-job', status: 'succeeded', created_at: baseTime, updated_at: baseTime, specification: { repository: 'fixture', task: 'Write notes.' }, reply: 'Done.', verification: { checks: [], limitations: [unchecked] } };
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route: Route) => route.fulfill({ json: { thread, jobs: [job] } }));
}

for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`plain-words and setup screens at ${width} wide, ${scheme}`, async ({ page }, testInfo) => {
      test.skip(!shotDir, 'SETUP_SHOT_DIR is not set');
      const runtime = await fixture(testInfo);
      const dir = `${shotDir}`;
      await mkdir(dir, { recursive: true });
      const shot = (name: string, locator?: ReturnType<Page['locator']>) => (locator ? locator.screenshot({ path: `${dir}/${name}-${width}-${scheme}.png` }) : page.screenshot({ path: `${dir}/${name}-${width}-${scheme}.png`, fullPage: true }));
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme });
      const presets: Presets = { current: 'automatic', saves: [] };
      await mockLinks(page);
      await mockChecks(page, presets);
      await mockThread(page);
      await signIn(page, runtime);
      await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Send request', exact: true })).toBeVisible();
      await shot('request-form');
      await openSettings(page);
      await shot('settings', page.locator('section', { has: page.getByRole('heading', { name: 'AI model settings', exact: true }) }));
      await addLink(page);
      await shot('setup-step', page.locator('.project-setup-checks'));
      await page.getByRole('link', { name: 'Workbench', exact: true }).click();
      await page.locator(`[data-thread-id="${threadID}"]`).click();
      await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
      await shot('request-review');
    });
  }
}
