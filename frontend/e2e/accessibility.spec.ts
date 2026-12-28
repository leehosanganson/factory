import { openPageHistory, visitPage, visitSettings } from './navigation.js';
import { mockDue, overdueRow } from './due-date-fixtures.js';
import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route, TestInfo } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Automated WCAG 2.0 A and AA checks on the main pages, at desktop and phone widths.
// The pages use the same mocked fixtures as the feature specs. No axe rules are disabled.
const sizes = [{ name: 'desktop', width: 1280, height: 800 }, { name: 'phone', width: 390, height: 844 }];
const wcagTags = ['wcag2a', 'wcag2aa'];
const threadID = 'accessibility-thread';
const created = '2026-01-01T12:00:00Z';

type Violation = { id: string; impact?: string | null; help: string; nodes: { target: unknown[]; failureSummary?: string }[] };

async function runtimeFixture(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// mockSideData answers the goal, saved request, weekly digest and project check routes with realistic data. The
// fixture server does not allow these routes, so without this the side panels and This week would show load errors.
// It is registered before sign-in, so every page in this spec sees it.
async function mockSideData(page: Page) {
  const goal = {
    id: 'goal_spring', project: 'fixture', name: 'Launch the spring menu', description: 'Every item on the spring menu is live on the website.',
    closed: false, can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created,
    progress: { total: 3, done: 1, in_progress: 2, needs_attention: 0 },
  };
  await page.route('**/ui/api/v1/goals**', (route) => (route.request().method() === 'GET' ? route.fulfill({ json: { goals: [goal] } }) : route.fallback()));
  const template = { id: 'tpl-spring', project: 'fixture', name: 'Update the menu page', task: 'Update the spring menu page.', agent: '', can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created };
  await page.route('**/ui/api/v1/templates**', (route) => (route.request().method() === 'GET' ? route.fulfill({ json: { templates: [template] } }) : route.fallback()));
  const week = {
    truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30', next_week_start: '2026-12-14',
    current_week_start: '2026-12-07', timezone: 'UTC', counts: { finished: 1, needs_attention: 1, in_progress: 1, waiting: 0 },
    finished: [{ id: 'req-done', status: 'done', created_at: created, finished_at: '2026-12-09T10:00:00Z', title: 'Ship the login page', project: 'fixture' }],
    needs_attention: [{ id: 'req-answer', status: 'needs_answer', created_at: created, title: 'Pick a database', needs_answer: true }],
    in_progress: [{ id: 'req-work', status: 'in_progress', created_at: created, title: 'Refactor billing' }],
    waiting: [],
  };
  await page.route('**/ui/api/v1/digest**', (route) => route.fulfill({ json: week }));
  await page.route('**/ui/api/v1/projects/*/checks', (route) => (route.request().method() === 'GET' ? route.fulfill({ json: { preset: 'automatic' } }) : route.fallback()));
}

async function signIn(page: Page, fixture: Runtime, token: string) {
  await mockSideData(page);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

// Only the operator's session is replaced for the first-run state: no project other than the practice one.
async function keepOnlyPracticeProject(page: Page) {
  await page.route('**/ui/session', async (route: Route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { repositories?: string[] };
    if (body.repositories) body.repositories = ['local'];
    await route.fulfill({ response, json: body });
  });
  await reopen(page);
}

// openRequestResult mocks one finished request and opens its review, as a submitter would see it.
async function openRequestResult(page: Page, fixture: Runtime) {
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = {
    id: 'accessibility-job', status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task: 'Add a greeting to hello.txt.' }, reply: 'Done.',
    download: true, changes: [{ path: 'hello.txt', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+Hello!\n' }], verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] },
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await signIn(page, fixture, fixture.submitterToken);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

const pages: { name: string; open: (page: Page, fixture: Runtime) => Promise<void> }[] = [
  {
    name: 'board',
    open: async (page, fixture) => {
      await mockDue(page, { mine: [overdueRow] });
      await signIn(page, fixture, fixture.token);
      await expect(page.locator('.ticket-due.is-overdue')).toBeVisible();
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    },
  },
  { name: 'request result', open: openRequestResult },
  {
    name: 'settings',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Settings');
      await expect(page.getByRole('heading', { name: 'Settings', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: "an agent's model",
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await page.route('**/ui/api/v1/harness', route => route.fulfill({ json: { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_online: false, worker_models: [] } }));
      await visitSettings(page, 'ai-model');
      await expect(page.getByRole('region', { name: 'AI model', exact: true })).toBeVisible();
    },
  },
  {
    name: 'calendar',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Calendar');
      await expect(page.getByRole('heading', { name: /^Calendar, /, level: 1 })).toBeVisible();
      await expect(page.locator('.calendar-surface[data-loading]')).toHaveCount(0);
    },
  },
  {
    name: 'goals',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Goals');
      await expect(page.getByRole('heading', { name: 'Goals', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'open schedule',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Schedules');
      await expect(page.getByRole('heading', { name: 'Schedules', exact: true, level: 1 })).toBeVisible();
      const row = page.locator('.schedules-panel .schedule-open').first();
      await row.press('Enter');
      await expect(row).toHaveAttribute('aria-expanded', 'true');
      await expect(page.getByRole('heading', { name: 'Recent runs' })).toBeVisible();
    },
  },
  {
    name: 'new schedule',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Schedules');
      await page.locator('.schedule-open').first().click();
      await expect(page.locator('.schedule-more').first()).toBeVisible();
      await page.getByRole('button', { name: 'New schedule', exact: true }).click();
      await expect(page.getByRole('dialog', { name: 'New schedule', exact: true })).toBeVisible();
    },
  },
  {
    name: 'this week',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'This week');
      await expect(page.locator('h1').first()).toBeVisible();
    },
  },
  {
    name: 'code project with finished requests',
    open: async (page, fixture) => {
      const thread = { id: 'finished', title: 'Update prices', project: 'fixture', state: 'done', updated_at: '2026-12-09T10:00:00Z' };
      await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [thread] } }));
      await signIn(page, fixture, fixture.token);
      await expect(page.locator('h1')).toHaveText('Board');
      await page.evaluate(() => { location.hash = '#project/folder/fixture'; });
      await expect(page.getByRole('region', { name: 'Finished tickets' }).getByRole('link', { name: 'Update prices' })).toBeVisible();
    },
  },
  {
    name: 'project page',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      for (const path of ['login', 'session']) await page.route('**/ui/' + path, async route => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...await response.json(), repositories: ['house-plan', 'site'], folder_projects: ['house-plan'] } });
      });
      await signIn(page, fixture, fixture.token);
      await expect(page.locator('h1')).toHaveText('Board');
      await page.evaluate(() => { location.hash = '#project/folder/house-plan'; });
      await expect(page.getByText(/The kitchen needs new cabinets/)).toBeVisible();
    },
  },
  {
    name: 'notebooks',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await expect(page.getByRole('heading', { name: 'Assets', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'notebook new form',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('button', { name: 'Add an asset' }).click();
      await page.locator('.project-add').getByRole('button', { name: 'Start notes', exact: true }).click();
      await expect(page.getByRole('dialog', { name: 'Start notes', exact: true })).toBeVisible();
    },
  },
  {
    name: 'notebook page list',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await expect(page.getByRole('list', { name: 'Skipped files' })).toBeVisible();
    },
  },
  {
    name: 'notebook page',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
      await page.getByRole('button', { name: 'Page options', exact: true }).click();
      await page.getByRole('button', { name: 'Preview', exact: true }).click();
    },
  },
  {
    name: 'notebook editor',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await expect(page.getByLabel('Page text')).toBeVisible();
    },
  },
  {
    name: 'notebook stale save',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await page.getByLabel('Page text').fill('A typed change.');
      await page.getByRole('button', { name: 'Save', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Reload', exact: true })).toBeVisible();
    },
  },
  {
    name: 'notebook history',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await openPageHistory(page);
      await expect(page.getByRole('list', { name: 'Versions' })).toBeVisible();
    },
  },
  {
    name: 'notebook old version',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await openPageHistory(page);
      await page.getByRole('link', { name: 'Leo updated the budget', exact: true }).click();
      await expect(page.locator('.old-version h1')).toHaveText(/^Version from /);
      await expect(page.getByRole('article', { name: 'Page changes' }).locator('ins')).toHaveCount(1);
      await expect(page.getByRole('button', { name: /^Show .*unchanged/ })).toBeVisible();
    },
  },
  {
    name: 'notebook hand-off form',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await page.getByRole('button', { name: 'Assign', exact: true }).click();
      await expect(page.getByLabel('Describe the work')).toBeVisible();
    },
  },
  {
    name: 'notebook selection form',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await visitPage(page, 'Notebooks');
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await page.getByRole('button', { name: 'Page options', exact: true }).click();
      await page.getByRole('button', { name: 'Preview', exact: true }).click();
      await page.locator('.page-body p').first().evaluate((paragraph) => {
        const range = document.createRange();
        range.selectNodeContents(paragraph);
        window.getSelection()?.removeAllRanges();
        window.getSelection()?.addRange(range);
      });
      await page.getByRole('button', { name: 'Assign this to an agent', exact: true }).click();
      await expect(page.getByLabel('Describe the change')).toBeVisible();
    },
  },
  {
    name: 'notebook review',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await page.evaluate(() => { window.location.hash = '#notebook/house-plan/result/review-job-1'; });
      await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'notebook review clash',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await page.evaluate(() => { window.location.hash = '#notebook/house-plan/result/review-job-1'; });
      await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
      await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
      await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
      await expect(page.locator('[data-message="error"]').filter({ hasText: 'Your pages changed while Factory was working' })).toBeVisible();
      await expect(page.getByRole('button', { name: 'Combine the changes', exact: true })).toBeVisible();
    },
  },
  {
    name: 'notebook review combining',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await mockCombine(page, 'running');
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await page.evaluate(() => { window.location.hash = '#notebook/house-plan/result/review-job-1'; });
      await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
      await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
      await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
      await page.getByRole('button', { name: 'Combine the changes', exact: true }).click();
      await page.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
      await expect(page.locator('[data-message="note"]').filter({ hasText: "Combining your changes with Factory's" })).toBeVisible();
    },
  },
  {
    name: 'notebook combined review',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await mockCombine(page, 'running');
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await page.evaluate(() => { window.location.hash = '#notebook/house-plan/result/combine-job-1'; });
      await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
      await expect(page.getByText("This combines your changes with Factory's.", { exact: true })).toBeVisible();
    },
  },
  {
    name: 'notebook hand choices',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await mockCombine(page, 'limit');
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await page.evaluate(() => { window.location.hash = '#notebook/house-plan/result/review-job-1'; });
      await expect(page.getByRole('heading', { name: 'Review', exact: true, level: 1 })).toBeVisible();
      await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
      await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
      await page.getByRole('button', { name: 'Combine the changes', exact: true }).click();
      await page.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Keep mine', exact: true })).toBeVisible();
    },
  },
  {
    name: 'first run',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      // Wait for the signed-in board before reloading, so the reload is not raced by the sign-in form.
      await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
      await keepOnlyPracticeProject(page);
      await expect(page.getByRole('region', { name: 'Get started', exact: true }).getByRole('button', { name: 'New project', exact: true })).toBeVisible();
    },
  },
];

// The middle version differs from the one before it, so its Changes view shows tracked changes and a fold.
const pageVersions = [
  { id: 'c'.repeat(40), time: '2026-12-10T09:00:00Z', who: 'You', description: 'You edited Renovation plan' },
  { id: 'b'.repeat(40), time: '2026-12-09T09:00:00Z', who: 'Leo', description: 'Leo updated the budget' },
  { id: 'a'.repeat(40), time: '2026-12-08T09:00:00Z', who: 'You', description: 'You started the plan' },
];

// mockNotebooks answers the notebook routes with one notebook, one page and one skipped file. Saves are
// refused as stale, so the stale state can be scanned.
async function mockNotebooks(page: Page) {
  const updated = created;
  const content = '# Renovation plan\n\nThe kitchen needs new cabinets, and the hallway can wait until the spring.\n\n## Budget\n\n- Cabinets: quotes from two builders, about 6,000 each\n- Sink and tap: choose by next month\n- Contingency: 10 percent\n\n## Decisions\n\n> Keep the original window. The builder says it is still sound.\n\nWe will check the boiler with `gas-safe` before any work starts. See [the builder notes](https://example.com/notes).\n\n### Open questions\n\n#### Who is the builder?\n\n1. When can work start?';
  const info = { file: 'plan.md', title: 'Renovation plan', hash: 'a'.repeat(64), size: content.length, updated_at: updated };
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/ui/api/v1/folder/notebooks') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    // An agent's result: its review, and a Keep that clashes with the page as the server answers it.
    if (path.includes('/results/')) {
      if (request.method() === 'POST') return route.fulfill({ status: 409, json: { error: { code: 'notebook_changes_clash', message: "Some pages changed both in this notebook and in Factory's result, so the changes clash. Nothing was kept.", pages: ['pages/plan.md'] } } });
      return route.fulfill({ json: { kept: false, pages: [{ path: 'pages/plan.md', title: 'Renovation plan', status: 'changed', regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before: 'The kitchen needs new cabinets.', after: 'The kitchen needs new cabinets and a sink.' }] }], truncated: false } });
    }
    if (path.endsWith('/pages')) return route.fulfill({ json: { pages: [info], truncated: false, skipped: [{ file: 'archive.md', problem: 'This file is larger than 256 KB.' }] } });
    if (request.method() === 'PUT') return route.fulfill({ status: 409, json: { error: { code: 'page_changed', message: 'This page changed while you were editing. Reload it to see the new version.' } } });
    if (path.endsWith('/history')) return route.fulfill({ json: { versions: pageVersions, truncated: false } });
    const version = pageVersions.find((entry) => path.endsWith('/history/' + entry.id));
    if (version) return route.fulfill({ json: { version, content: `# Renovation plan\n\nAn old version for the accessibility check.\n\n## Budget\n\nThe kitchen costs ${version.who === 'Leo' ? 'more' : 'less'} than the bathroom.` } });
    return route.fulfill({ json: { page: info, content } });
  });
}

// mockCombine answers the combine route: 'running' starts a combine job that stays running, and 'limit' refuses
// with the server's combine limit. The combined job's review carries the original request. Other routes fall through
// to mockNotebooks, which is registered first.
async function mockCombine(page: Page, answer: 'running' | 'limit') {
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/results/**', (route: Route) => {
    const request = route.request();
    const action = new URL(request.url()).pathname.split('/').pop();
    if (request.method() === 'POST' && action === 'combine') {
      if (answer === 'limit') return route.fulfill({ status: 409, json: { error: { code: 'combine_limit', message: 'Factory has already combined these changes twice. Keep one of the results, or discard them.' } } });
      return route.fulfill({ status: 202, json: { job: { id: 'combine-job-1', status: 'queued' }, replayed: false, links: {} } });
    }
    if (request.method() === 'GET' && action === 'combine-job-1') {
      return route.fulfill({ json: { kept: false, pages: [], truncated: false, combined: { request: 'Add the builder questions and the kitchen sink to the plan.' } } });
    }
    return route.fallback();
  });
  await page.route('**/ui/api/v1/jobs/combine-job-1', (route: Route) => route.fulfill({ json: { id: 'combine-job-1', status: 'running' } }));
}

function describe(violations: Violation[]) {
  return violations.map((violation) => `${violation.impact ?? 'unknown'} ${violation.id}: ${violation.help} (${violation.nodes.map((node) => `${JSON.stringify(node.target)} ${node.failureSummary?.split('\n').pop() ?? ''}`).join('; ')})`);
}

test('secondary pages share the list width on desktop', async ({ page }, testInfo) => {
  const fixture = await runtimeFixture(testInfo);
  await page.setViewportSize({ width: 1280, height: 800 });
  await signIn(page, fixture, fixture.token);
  for (const [name, selector, width] of [
    ['Goals', '.goals-page > .page-content', 960],
    ['This week', '.digest-panel > .page-content', 960],
    ['Notifications', '.notifications-page > .page-content', 960],
    ['Schedules', '.schedules-panel', 960],
    ['Settings', 'section[aria-labelledby="settings-title"]', 960],
    ['Users', '.agents-page > .page-content', 960],
  ] as const) {
    if (name === 'Settings') await visitSettings(page, 'checks');
    else if (name === 'Users') await page.evaluate(() => { location.hash = '#users'; });
    else if (name === 'Notifications') await visitSettings(page, 'notifications');
    else await visitPage(page, name);
    const content = page.locator(selector);
    await expect(content).toBeVisible();
    const actual = await content.evaluate((element) => element.getBoundingClientRect().width);
    expect(Math.abs(actual - width), name).toBeLessThanOrEqual(1);
  }
});

test('desktop request peek casts a shadow in dark mode', async ({ page }, testInfo) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.setViewportSize({ width: 1280, height: 800 });
  await openRequestResult(page, await runtimeFixture(testInfo));
  await expect(page.locator('.request-peek')).not.toHaveCSS('box-shadow', 'none');
});

const schemes = ['light', 'dark'] as const;

for (const scheme of schemes) {
  for (const size of sizes) {
    for (const target of pages) {
      test(`${target.name} has no WCAG 2.0 A or AA violations at ${size.width}px in ${scheme} mode`, async ({ page }, testInfo) => {
        const fixture = await runtimeFixture(testInfo);
        await page.emulateMedia({ colorScheme: scheme });
        await page.setViewportSize({ width: size.width, height: size.height });
        await target.open(page, fixture);
        // Lanes fade in when the board renders. Scan the settled colours, not a frame partway through the fade. An endless
        // animation, such as the editor's blinking cursor, never settles and is not waited for.
        await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running' || animation.effect?.getTiming().iterations === Infinity));
        const scan = async () => {
          const { incomplete, violations } = await new AxeBuilder({ page }).withTags(wcagTags).analyze();
          expect(describe(violations as Violation[])).toEqual([]);
          return incomplete.filter((rule) => rule.id === 'color-contrast').flatMap((rule) => rule.nodes.map((node) => `${node.target.join(' ')}: ${node.failureSummary}`));
        };
        let unresolved = await scan();
        // Axe cannot judge a lane that its scroller cuts off, so look at that end of the board too.
        const scrolled = await page.locator('.ticket-lanes').evaluateAll(([lanes]) => {
          if (!lanes || lanes.scrollWidth <= lanes.clientWidth) return false;
          lanes.scrollLeft = lanes.scrollWidth;
          return true;
        });
        if (scrolled) {
          const target = (text: string) => text.slice(0, text.indexOf(': '));
          const atEnd = new Set((await scan()).map(target));
          unresolved = unresolved.filter((text) => atEnd.has(target(text)));
        }
        // Axe cannot resolve some backgrounds under the phone layout; the desktop layout must resolve all of them.
        expect(unresolved.length, unresolved.join('\n')).toBeLessThanOrEqual(size.width === 1280 ? 0 : 2);
      });
    }
  }
}

function buttonContrast(button: Element) {
  const style = getComputedStyle(button);
  const luminance = (color: string) => {
    // color-mix() computes to color(srgb r g b) with channels from 0 to 1 rather than rgb() from 0 to 255.
    const scale = color.startsWith('color(srgb') ? 1 : 255;
    const [r, g, b] = color.match(/[\d.]+/g)!.map((channel) => {
      const v = Number(channel) / scale;
      return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  // A transparent button shows whatever is behind it, so measure against the nearest painted ancestor.
  let painted: Element | null = button;
  while (painted && /rgba\(.*,\s*0\)$|transparent/.test(getComputedStyle(painted).backgroundColor)) painted = painted.parentElement;
  const foreground = luminance(style.color);
  const background = luminance(painted ? getComputedStyle(painted).backgroundColor : 'rgb(255, 255, 255)');
  return (Math.max(foreground, background) + 0.05) / (Math.min(foreground, background) + 0.05);
}

// Keyboard focus must show a visible ring in both colour schemes. Focus is moved with Tab so the ring is the :focus-visible one.
for (const scheme of schemes) {
  test(`primary New ticket button has readable text in ${scheme} mode`, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: scheme });
    const fixture = await runtimeFixture(testInfo);
    await signIn(page, fixture, fixture.token);
    const primary = page.getByRole('button', { name: 'New ticket', exact: true });
    await expect(primary).toBeVisible();
    expect(await primary.evaluate(buttonContrast)).toBeGreaterThanOrEqual(4.5);
    await expect(primary).toHaveCSS('font-weight', '600');
    expect(await page.evaluate(async () => {
      await document.fonts.ready;
      return Array.from(document.fonts).some((face) => face.family === 'Inter' && face.status === 'loaded');
    })).toBe(true);
  });

  test(`disabled Save goal remains readable in ${scheme} mode`, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: scheme });
    await openRequestResult(page, await runtimeFixture(testInfo));
    await page.getByRole('button', { name: 'Add ticket fields' }).press('Enter');
    await page.getByRole('button', { name: 'Goal', exact: true }).press('Enter');
    const save = page.getByRole('button', { name: 'Save goal', exact: true });
    await expect(save).toBeDisabled();
    const contrast = await save.evaluate(buttonContrast);
    expect(contrast).toBeGreaterThanOrEqual(3);
  });

  test(`keyboard focus shows a visible ring in ${scheme} mode`, async ({ page }, testInfo) => {
    const fixture = await runtimeFixture(testInfo);
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 1280, height: 800 });
    await pages[0].open(page, fixture);
    const link = page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Goals', exact: true });
    await link.focus();
    await page.keyboard.press('Shift+Tab');
    await page.keyboard.press('Tab');
    await expect(link).toBeFocused();
    const ring = await link.evaluate((element) => {
      const style = getComputedStyle(element);
      return { matches: element.matches(':focus-visible'), outlineStyle: style.outlineStyle, outlineWidth: parseFloat(style.outlineWidth) };
    });
    expect(ring.matches).toBe(true);
    expect(ring.outlineStyle).not.toBe('none');
    expect(ring.outlineWidth).toBeGreaterThanOrEqual(2);
  });
}

// Muted text (card times, project names, Reply to, captions) meets WCAG AA (4.5:1) on every surface it sits on, and
// stays lighter than body text so the hierarchy holds. Axe only measures what a page shows, so the tokens are checked here.
for (const scheme of schemes) {
  test(`muted text meets AA on panel, page and sunk surfaces in ${scheme} mode`, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: scheme });
    await pages[0].open(page, await runtimeFixture(testInfo));
    const ratios = await page.evaluate(() => {
      const rgb = (token: string) => {
        const probe = document.createElement('span');
        probe.style.color = `var(${token})`;
        document.body.append(probe);
        const channels = (getComputedStyle(probe).color.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
        probe.remove();
        return channels;
      };
      const luminance = (colour: number[]) => colour.map((value) => { const v = value / 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; })
        .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
      const ratio = (a: string, b: string) => { const [x, y] = [luminance(rgb(a)), luminance(rgb(b))].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };
      return {
        panel: ratio('--muted', '--panel'), paper: ratio('--muted', '--paper'), sunk: ratio('--muted', '--sunk'), hover: ratio('--muted', '--hover'),
        softOnPanel: ratio('--ink-soft', '--panel'),
      };
    });
    for (const surface of ['panel', 'paper', 'sunk', 'hover'] as const) expect(ratios[surface], `muted on ${surface}`).toBeGreaterThanOrEqual(4.5);
    expect(ratios.softOnPanel - ratios.panel).toBeGreaterThanOrEqual(3);
  });
}

// Axe skips disabled controls and placeholders. Measure their text directly.
test('Settings in dark mode keeps disabled button labels and placeholder text readable', async ({ page }, testInfo) => {
  const fixture = await runtimeFixture(testInfo);
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.setViewportSize({ width: 1280, height: 800 });
  await pages.find((target) => target.name === "an agent's model")!.open(page, fixture);
  const save = page.getByRole('button', { name: 'Use this model', exact: true });
  await expect(save).toBeDisabled();
  const measured = await save.evaluate((button) => {
    const rgb = (value: string) => (value.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
    const luminance = (colour: number[]) => {
      const [r, g, b] = colour.map((value) => { const v = value / 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; });
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const ratio = (a: number[], b: number[]) => { const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };
    const behind = (element: Element | null) => {
      for (let e = element; e; e = e.parentElement) { const colour = getComputedStyle(e).backgroundColor; if (!/rgba\(.*,\s*0\)$|transparent/.test(colour)) return rgb(colour); }
      return [255, 255, 255];
    };
    const style = getComputedStyle(button);
    const label = ratio(rgb(style.color), behind(button));
    const field = document.getElementById('harness-model')!;
    return {
      label, border: style.borderWidth, shadow: style.boxShadow,
      placeholder: ratio(rgb(getComputedStyle(field, '::placeholder').color), behind(field)),
    };
  });
  expect(measured.label).toBeGreaterThanOrEqual(4.5);
  expect(measured.border).toBe('0px');
  expect(measured.shadow).toBe('none');
  expect(measured.placeholder).toBeGreaterThanOrEqual(4.5);
});
