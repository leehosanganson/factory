import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// The projects folder: the Settings card and its states, the first-run option, the
// project picker label, and the request page's Apply and Undo flow. The session,
// folder, thread, and action calls are mocked so each state is deterministic.
// FOLDER_SHOT_DIR set to a folder saves screenshots at 1280 and 390 wide.
const shotDir = process.env.FOLDER_SHOT_DIR;
const baseTime = '2026-12-10T09:00:00Z';
const jobID = '11111111-2222-4333-8444-555555555555';
const branch = 'factory/11111111';
const widths = [
  { name: '1280', width: 1280, height: 900 },
  { name: '390', width: 390, height: 844 },
];

type Folder = { name: string; versioned: boolean; state: string; reason: string };
type Mock = {
  folders: Folder[];
  applied: boolean;
  pending: string;
  refusal: string;
  actions: string[];
};

async function fixture(): Promise<Runtime> {
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shot(page: Page, name: string) {
  if (shotDir) await page.screenshot({ path: `${shotDir}/${name}.png`, fullPage: true });
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

const thread = {
  id: 'thread-1',
  title: 'Add a contact page',
  status: 'succeeded',
  created_at: baseTime,
  updated_at: baseTime,
  completed_at: baseTime,
  mine: true,
  project: 'site',
};

function job(mock: Mock) {
  return {
    id: jobID,
    status: 'succeeded',
    created_at: baseTime,
    updated_at: baseTime,
    specification: { repository: 'site', task: 'Add a contact page.' },
    changes: [{ path: 'contact.html', added: 3, deleted: 0 }],
    folder_result: { project: 'site', branch, applied: mock.applied, undone: !mock.applied },
  };
}

async function open(page: Page, options: { repositories: string[]; folderProjects: string[]; mock: Mock; withThread?: boolean }) {
  const runtime = await fixture();
  // Sign-in takes its session from the login response, and later reads from /ui/session.
  const withProjects = async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, repositories: options.repositories, folder_projects: options.folderProjects } });
  };
  await page.route('**/ui/session', withProjects);
  await page.route('**/ui/login', withProjects);
  await page.route('**/ui/api/v1/folder/**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const { mock } = options;
    if (path === '/ui/api/v1/folder/projects') {
      return route.fulfill({ json: { path: '~/.factory/projects', available: true, projects: mock.folders, truncated: false, refresh_pending: false } });
    }
    const act = /^\/ui\/api\/v1\/folder\/projects\/([^/]+)\/(apply|undo)$/.exec(path);
    if (act && request.method() === 'POST') {
      mock.actions.push(`${act[2]}:${act[1]}`);
      if (mock.refusal) return route.fulfill({ status: 200, json: { id: 'act-refused', status: 'failed', message: mock.refusal } });
      mock.pending = act[2];
      return route.fulfill({ status: 202, json: { id: `act-${mock.actions.length}`, status: 'queued', message: '' } });
    }
    if (path.startsWith('/ui/api/v1/folder/actions/')) {
      mock.applied = mock.pending === 'apply';
      const message = mock.pending === 'apply' ? 'Applied to your project.' : 'Undone.';
      return route.fulfill({ json: { id: path.split('/').pop(), status: 'done', message } });
    }
    return route.fulfill({ status: 404, json: { error: { message: 'Not found.' } } });
  });
  if (options.withThread) {
    await page.route('**/ui/api/v1/threads**', (route: Route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === '/ui/api/v1/threads') return route.fulfill({ json: { threads: [thread], has_more: false } });
      return route.fulfill({ json: { thread, jobs: [job(options.mock)], read_only: false, goal: null } });
    });
  }
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

const freshMock = (): Mock => ({
  folders: [
    { name: 'site', versioned: true, state: 'ready', reason: '' },
    { name: 'blog', versioned: false, state: 'needs_version_control', reason: '' },
  ],
  applied: false,
  pending: '',
  refusal: '',
  actions: [],
});

test('the projects folder card shows the path, each state, and the picker label', async ({ page }) => {
  const mock = freshMock();
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock });
  await page.locator('a[href="#harness"]').first().click();
  await expect(page.getByText('~/.factory/projects', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Copy', exact: true })).toBeVisible();
  await expect(page.getByText('Ready', { exact: true }).first()).toBeVisible();
  await expect(page.getByText('Needs version control', { exact: true }).first()).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `folder-card-${size.name}`);
  }
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Queue a request' })).toBeVisible();
  await expect(page.locator('option', { hasText: 'site (projects folder)' }).first()).toHaveCount(1);
});

test('the first-run card offers a third option for the projects folder', async ({ page }) => {
  await open(page, { repositories: ['local'], folderProjects: [], mock: freshMock() });
  const firstRun = page.getByRole('region', { name: 'Work on your own website' });
  await expect(firstRun).toBeVisible();
  await expect(firstRun.getByRole('link', { name: 'Use a folder in your projects folder' })).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `first-run-${size.name}`);
  }
});

test('the request page applies and undoes a folder result for an operator', async ({ page }) => {
  const mock = freshMock();
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock, withThread: true });
  await page.locator('[data-thread-id="thread-1"]').click();
  await expect(page.getByText(`Your changes are saved in site on branch ${branch}.`)).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `request-page-${size.name}`);
  }
  await page.getByRole('button', { name: 'Apply to project', exact: true }).click();
  await expect(page.getByText('Applied to your project.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Apply to project', exact: true })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Undo', exact: true })).toBeEnabled();
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(page.getByText('Undone.')).toBeVisible();
  expect(mock.actions).toEqual(['apply:site', 'undo:site']);
});

test('a refused apply says why in plain words', async ({ page }) => {
  const mock = freshMock();
  mock.refusal = 'Factory cannot apply this yet: the project has uncommitted changes. Commit or discard them, then try again.';
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock, withThread: true });
  await page.locator('[data-thread-id="thread-1"]').click();
  await page.getByRole('button', { name: 'Apply to project', exact: true }).click();
  await expect(page.getByRole('alert')).toHaveText(mock.refusal);
  await expect(page.getByRole('button', { name: 'Apply to project', exact: true })).toBeEnabled();
});
