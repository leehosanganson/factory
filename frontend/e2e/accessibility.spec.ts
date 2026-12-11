import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';
import type { Page, Route, TestInfo } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Automated WCAG 2.0 A and AA checks on the main pages, at desktop and phone widths.
// The pages use the same mocked fixtures as the feature specs. No axe rules are disabled.
const sizes = [{ name: 'desktop', width: 1280, height: 800 }, { name: 'phone', width: 390, height: 844 }];
const wcagTags = ['wcag2a', 'wcag2aa'];
const threadID = 'accessibility-thread';
const created = '2026-01-01T12:00:00Z';

type Violation = { id: string; impact?: string | null; help: string; nodes: { target: unknown[]; failureSummary?: string }[] };

async function runtimeFixture(testInfo: TestInfo): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function signIn(page: Page, fixture: Runtime, token: string) {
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
  await page.reload();
}

// openRequestResult mocks one finished request and opens its review, as a submitter would see it.
async function openRequestResult(page: Page, fixture: Runtime) {
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = {
    id: 'accessibility-job', status: 'succeeded', created_at: created, updated_at: created,
    specification: { repository: 'fixture', task: 'Add a greeting to hello.txt.' }, reply: 'Done.',
    download: true, changes: [], verification: { checks: [{ name: 'exact-content', outcome: 'passed' }] },
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await signIn(page, fixture, fixture.submitterToken);
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

const pages: { name: string; open: (page: Page, fixture: Runtime) => Promise<void> }[] = [
  {
    name: 'board',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
    },
  },
  { name: 'request result', open: openRequestResult },
  {
    name: 'settings',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Settings', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'AI model settings', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'goals',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Goals', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Goals', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'notebooks',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Notebooks', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'notebook page',
    open: async (page, fixture) => {
      await mockNotebooks(page);
      await signIn(page, fixture, fixture.token);
      await page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Notebooks', exact: true }).click();
      await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
      await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
      await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
    },
  },
  {
    name: 'first run',
    open: async (page, fixture) => {
      await signIn(page, fixture, fixture.token);
      // Wait for the signed-in board before reloading, so the reload is not raced by the sign-in form.
      await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
      await keepOnlyPracticeProject(page);
      await expect(page.getByRole('region', { name: 'Work on your own website', exact: true })).toBeVisible();
    },
  },
];

// mockNotebooks answers the notebook routes with one notebook and one page, so those screens have content to scan.
async function mockNotebooks(page: Page) {
  const updated = created;
  const content = '# Renovation plan\n\nA short page for the accessibility check.';
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/ui/api/v1/folder/notebooks') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path.endsWith('/pages')) return route.fulfill({ json: { pages: [{ file: 'plan.md', title: 'Renovation plan', hash: 'a'.repeat(64), size: content.length, updated_at: updated }], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: { file: 'plan.md', title: 'Renovation plan', hash: 'a'.repeat(64), size: content.length, updated_at: updated }, content } });
  });
}

function describe(violations: Violation[]) {
  return violations.map((violation) => `${violation.impact ?? 'unknown'} ${violation.id}: ${violation.help} (${violation.nodes.map((node) => `${JSON.stringify(node.target)} ${node.failureSummary?.split('\n').pop() ?? ''}`).join('; ')})`);
}

for (const size of sizes) {
  for (const target of pages) {
    test(`${target.name} has no WCAG 2.0 A or AA violations at ${size.width}px`, async ({ page }, testInfo) => {
      const fixture = await runtimeFixture(testInfo);
      await page.setViewportSize({ width: size.width, height: size.height });
      await target.open(page, fixture);
      // Lanes fade in when the board renders. Scan the settled colours, not a frame partway through the fade.
      await page.waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
      const results = await new AxeBuilder({ page }).withTags(wcagTags).analyze();
      expect(describe(results.violations as Violation[])).toEqual([]);
    });
  }
}
