import { visitPage, visitSettings } from './navigation.js';
import { keepsNoProjects } from './ai-setup-mocks.js';
import { expect, test } from './fixture.js';
import { chooseProject } from './controls.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The projects folder: the Settings card and its states, the first-run option, the
// project picker label, and the request page's Approve and Undo flow. The session,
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
  // A later run that left the saved change waiting: it only answered, or it failed.
  later?: 'answered' | 'failed';
  // The request was closed, so its change waits for nobody.
  closed?: boolean;
};

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function shot(page: Page, name: string) {
  if (shotDir) await page.screenshot({ path: `${shotDir}/${name}.png`, fullPage: true });
}

async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

// The board's lanes use the server's request statuses; a finished request is "done".
const thread = {
  id: 'thread-1',
  title: 'Add a contact page',
  status: 'done',
  created_at: baseTime,
  updated_at: baseTime,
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
    verification: { checks: [], limitations: [] },
    changes: [{ path: 'contact.html', added: 3, deleted: 0 }],
    folder_result: { project: 'site', branch, applied: mock.applied, undone: mock.pending === 'undo', can_approve: !mock.applied && !mock.closed, applying: mock.pending === 'approve', approval_error: mock.pending === 'failed' ? mock.refusal : '' },
  };
}

const laterID = '66666666-7777-4888-8999-000000000000';
function laterJob(mock: Mock) {
  const base = { id: laterID, created_at: baseTime, updated_at: baseTime, specification: { repository: 'site', task: 'What colour is the button?' } };
  return mock.later === 'failed'
    ? { ...base, status: 'failed' }
    : { ...base, status: 'succeeded', reply: 'It is blue.', verification: { checks: [], limitations: [] } };
}

async function open(page: Page, options: { repositories: string[]; folderProjects: string[]; mock: Mock; withThread?: boolean; teammate?: boolean }) {
  const runtime = await fixture();
  // Sign-in takes its session from the login response, and later reads from /ui/session.
  const withProjects = async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, repositories: options.repositories, folder_projects: options.folderProjects } });
  };
  await page.route('**/ui/session', withProjects);
  await page.route('**/ui/login', withProjects);
  // The goal picker loads goals for the chosen project; an empty list keeps the page free of
  // a goal load failure note that has nothing to do with the folder under test.
  await page.route('**/ui/api/v1/goals**', (route: Route) => route.fulfill({ json: { goals: [] } }));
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
      const { mock } = options;
      if (path.endsWith('/merge')) {
        expect(route.request().headers()['if-match']).toBe('"' + (mock.later ? laterID : jobID) + '"');
        expect(route.request().postData()).toBeNull();
        mock.actions.push('approve');
        mock.pending = 'approve';
        return route.fulfill({ status: 202, json: { applying: true } });
      }
      const completed_at = mock.applied || mock.pending === 'undo' ? baseTime : undefined;
      const outcome = mock.later === 'failed' ? { outcome: 'failed', failure_reason: 'Factory could not finish this request.' } : {};
      return route.fulfill({ json: { thread: { ...thread, ...outcome, completed_at }, jobs: mock.later ? [job(mock), laterJob(mock)] : [job(mock)], read_only: false, goal: null } });
    });
  }
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(options.teammate ? runtime.submitterToken : runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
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
  await visitSettings(page, 'code/folder');
  await expect(page.getByText('~/.factory/projects', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Copy', exact: true })).toBeVisible();
  await expect(page.getByRole('list', { name: 'Projects in your folder' })).not.toContainText('site');
  await expect(page.getByText('Not tracking changes yet', { exact: true }).first()).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `folder-card-${size.name}`);
  }
  await visitPage(page, 'Schedules');
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  await expect(page.locator('#schedule-repository').locator('..').locator('option', { hasText: 'site' })).toHaveCount(1);
  await page.keyboard.press('Escape');
  // A draft card names the folder project the same way the picker does.
  await visitPage(page, 'Board');
  await page.getByRole('button', { name: 'New ticket' }).click();
  const draft = page.getByRole('dialog', { name: 'New ticket' });
  await chooseProject(page, 'site');
  await draft.getByLabel('Ticket title', { exact: true }).fill('Tidy the site footer');
  await draft.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await expect(page.locator('.draft-ticket').filter({ hasText: 'Tidy the site footer' }).getByText('Project: site', { exact: true })).toBeVisible();
});

test('the first-run card links to code settings with the projects folder', async ({ page }) => {
  // The setup block shows where the server cannot keep projects and the notebook list cannot be read.
  await keepsNoProjects(page);
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'No Worker is connected.' } } }));
  await open(page, { repositories: ['local'], folderProjects: [], mock: freshMock() });
  const firstRun = page.getByRole('region', { name: 'Work on your own website' });
  await expect(firstRun).toBeVisible();
  await expect(firstRun.getByRole('link', { name: 'Add a project' })).toHaveAttribute('href', '#settings/code');
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    // An element crop of only the card, so the shot shows the option and nothing around it.
    if (shotDir) await firstRun.screenshot({ path: `${shotDir}/first-run-${size.name}.png` });
  }
});

test('the projects folder card shows states needing attention', async ({ page }) => {
  const mock = freshMock();
  mock.folders = [
    { name: 'site', versioned: true, state: 'ready', reason: '' },
    { name: 'blog', versioned: false, state: 'needs_version_control', reason: 'Set up version control to use this folder.' },
    { name: 'big-archive', versioned: true, state: 'too_large', reason: 'This project is larger than 200 MB or 5000 files, so Factory cannot use it yet' },
    { name: 'Old_Name', versioned: true, state: 'rename', reason: 'Rename this folder using lowercase letters, numbers and dashes.' },
    { name: 'leaked', versioned: true, state: 'secrets_tracked', reason: 'This project tracks secret-looking files. Stop tracking them, then try again.' },
    { name: 'tangled', versioned: true, state: 'unsafe_git_config', reason: "This project's Git settings ask Factory to run other programs, so Factory won't touch it. Remove those settings to use it." },
  ];
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock });
  await visitSettings(page, 'code/folder');
  for (const label of ['Not tracking changes yet', 'Too large', 'Rename this folder', 'Secrets to remove', 'Unsafe settings to remove']) {
    await expect(page.getByText(label, { exact: true }).first()).toBeVisible();
  }
  await expect(page.getByText("This project's Git settings ask Factory to run other programs", { exact: false }).first()).toBeVisible();
  for (const size of widths) {
    await page.setViewportSize({ width: size.width, height: size.height });
    await expectNoHorizontalScroll(page);
    await shot(page, `folder-states-${size.name}`);
  }
});

test('a reader sees who can approve, not the controls', async ({ page }) => {
  await open(page, { repositories: ['site'], folderProjects: ['site'], mock: freshMock(), withThread: true, teammate: true });
  await page.route('**/ui/api/v1/threads/thread-1', (route) => route.fulfill({ json: {
    thread: { ...thread, mine: false }, read_only: true,
    jobs: [{ id: jobID, status: 'succeeded', created_at: baseTime, updated_at: baseTime }],
  } }));
  await page.locator('[data-thread-id="thread-1"]').click();
  await expect(page.getByText('The person who sent it, the owner or an admin can approve.')).toBeVisible();
  await expect(page.getByRole('button', { name: /^(Approve|Undo)$/ })).toHaveCount(0);
});

for (const teammate of [true, false]) {
  test((teammate ? 'submitter' : 'operator') + ' approves a folder result once and waits for the Worker', async ({ page }) => {
    const mock = freshMock();
    await page.emulateMedia({ colorScheme: 'dark' });
    await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock, withThread: true, teammate });
    await page.locator('[data-thread-id="thread-1"]').click();
    const sheet = page.locator('.thread-result');
    const approve = sheet.getByRole('button', { name: 'Approve', exact: true });
    await expect(approve).toBeVisible();
    await expect(sheet.getByRole('button', { name: 'Apply to project' })).toHaveCount(0);
    await expect(sheet.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(0);
    await expect(sheet.locator('.check-mark')).toContainText('Not checked');
    for (const size of widths) {
      await page.setViewportSize({ width: size.width, height: size.height });
      await expectNoHorizontalScroll(page);
      await shot(page, 'request-page-' + size.name);
    }
    await approve.click();
    await page.getByRole('button', { name: 'Approve anyway', exact: true }).click();
    await expect(sheet.getByText('Applying…')).toBeVisible();
    await expect(sheet.locator('.request-context')).toContainText('Ready to review');
    mock.pending = '';
    mock.applied = true;
    await expect(sheet.locator('.request-context')).toContainText('Done', { timeout: 10000 });
    await expect(sheet.getByRole('img', { name: 'The changes are now in “site”.', exact: true })).toBeVisible();
    const undo = sheet.getByRole('button', { name: 'Undo', exact: true });
    if (teammate) await expect(undo).toHaveCount(0);
    else {
      await undo.click();
      await expect(page.locator('[data-message="note"]', { hasText: 'Undone.' })).toBeVisible();
      await expect(sheet.locator('.request-context')).toContainText('Done');
    }
    expect(mock.actions).toEqual(teammate ? ['approve'] : ['approve', 'undo:site']);
  });
}

test('a change that is not waiting for approval is described as a separate copy', async ({ page }) => {
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock: { ...freshMock(), closed: true }, withThread: true });
  await page.locator('[data-thread-id="thread-1"]').click();
  const sheet = page.locator('.thread-result');
  await expect(sheet.getByRole('img', { name: 'The changes are saved as a separate copy for “site”.', exact: true })).toBeVisible();
  await expect(sheet.getByRole('img', { name: /until someone approves them/ })).toHaveCount(0);
  await expect(sheet.getByRole('button', { name: /^(Approve|Undo)$/ })).toHaveCount(0);
});

for (const later of ['answered', 'failed'] as const) {
  test(`a saved change stays approvable after a follow-up that ${later}`, async ({ page }) => {
    const mock: Mock = { ...freshMock(), later };
    await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock, withThread: true, teammate: true });
    await page.locator('[data-thread-id="thread-1"]').click();
    const outcome = page.getByRole('region', { name: 'Outcome and next action' });
    const approve = page.getByRole('button', { name: 'Approve earlier result', exact: true });
    await expect(approve).toBeVisible();
    await expect(outcome.getByText('Approve applies the change from an earlier run.')).toBeVisible();
    await expect(outcome.getByText('contact.html', { exact: true })).toBeVisible();
    // The mark says what happens to the change; its branch name is for people who look in Details.
    await expect(outcome.getByRole('img', { name: 'The changes are kept apart from “site” until someone approves them.', exact: true })).toBeVisible();
    await expect(outcome.getByText(branch)).toHaveCount(0);
    await expect(page.getByText(branch)).toBeHidden();
    await page.locator('.technical-details > summary', { hasText: 'Details' }).first().click();
    await expect(page.locator('.technical-details').getByText(branch).first()).toBeVisible();
    await page.locator('.technical-details > summary', { hasText: 'Details' }).first().click();
    for (const size of widths) {
      await page.setViewportSize({ width: size.width, height: size.height });
      await expectNoHorizontalScroll(page);
      await shot(page, `later-${later}-${size.name}`);
    }
    await approve.click();
    await page.getByRole('button', { name: 'Approve anyway', exact: true }).click();
    await expect(page.locator('.ticket-choice').getByText('Applying…')).toBeVisible();
    mock.pending = '';
    mock.applied = true;
    await expect(page.locator('.request-context')).toContainText('Done', { timeout: 10000 });
    await expect(outcome.getByRole('img', { name: 'The changes are now in “site”.', exact: true })).toBeVisible();
    await expect(approve).toHaveCount(0);
    expect(mock.actions).toEqual(['approve']);
  });
}

test('a Worker refusal keeps the result in review and explains how to retry', async ({ page }) => {
  const mock = freshMock();
  mock.refusal = 'The project has uncommitted changes. Commit or discard them, then try again.';
  await open(page, { repositories: ['local', 'site'], folderProjects: ['site'], mock, withThread: true, teammate: true });
  await page.locator('[data-thread-id="thread-1"]').click();
  const approve = page.getByRole('dialog', { name: 'Ticket review' }).getByRole('button', { name: 'Approve', exact: true });
  await approve.click();
  await page.getByRole('button', { name: 'Approve anyway', exact: true }).click();
  await expect(page.getByText('Applying…')).toBeVisible();
  mock.pending = 'failed';
  await expect(page.locator('.approve-error')).toHaveText(mock.refusal, { timeout: 10000 });
  await expect(page.locator('.request-context')).toContainText('Ready to review');
  await expect(approve).toBeEnabled();
});
