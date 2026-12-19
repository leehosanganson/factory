import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Every main page shares one layout: a header row with the only h1 and the tools, one message slot, then the body.
// The Requests board keeps at most three lanes side by side, with Failed above and Done and Stopped rows below.

async function fixture(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
}

async function signIn(page: Page, token: string) {
  const { url } = await fixture();
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true, level: 1 })).toBeVisible();
}

const created = '2026-12-10T09:00:00Z';
const goal = {
  goal: { id: 'goal_launch', project: 'fixture', name: 'Launch the spring menu', description: '', closed: false, can_edit: true, created_by: 'Operator', created_at: created, updated_at: created },
  progress: { total: 0, done: 0, in_progress: 0, needs_attention: 0 },
  requests: [], pull_requests: [],
};

// serveFolder answers the notebook calls for one notebook with one page and its History.
async function serveFolder(page: Page) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const parts = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '').split('/').filter(Boolean);
    const info = { file: 'plan.md', title: 'Renovation plan', hash: 'x', size: 4, updated_at: created };
    if (!parts.length) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (parts.length === 3) return route.fulfill({ json: { page: info, content: 'Plan' } });
    if (parts[3] === 'history') return route.fulfill({ json: { versions: [{ id: 'v1', time: created, who: 'You', description: 'You edited Renovation plan' }], truncated: false } });
    return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
  });
  await page.route('**/ui/api/v1/goals/goal_launch', (route) => route.fulfill({ json: goal }));
}

const mainPages = [
  ['Requests', '#workbench', 'Requests'],
  ['Notebooks', '#notebooks', 'Notebooks'],
  ['Goals', '#goals', 'Goals'],
  ['Goal page', '#goal/goal_launch', 'Launch the spring menu'],
  ['This week', '#digest', /This week|\d/],
  ['Notifications', '#notifications', 'Notifications'],
  ['History', '#notebook/house-plan/plan.md/history', 'History'],
  ['Settings', '#settings', 'Settings'],
  ['Settings section', '#settings/ai-model', 'AI model'],
  ['Tasks and schedules', '#operations', 'Tasks and schedules'],
] as const;

for (const [width, height] of [[1440, 900], [390, 844]] as const) {
  test(`every main page uses the one page layout at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await serveFolder(page);
    await signIn(page, (await fixture()).token);
    for (const [name, hash, title] of mainPages) {
      await test.step(name, async () => {
        await page.evaluate((target) => { location.hash = target; }, hash);
        const frame = page.locator('main .page-frame');
        await expect(frame).toHaveCount(1);
        const heading = frame.locator(':scope > .page-head > h1');
        await expect(heading).toHaveText(title);
        await expect(page.locator('h1')).toHaveCount(1);
        // Header, message slot and body come in that order, so keyboard order is title, tools, then body.
        await expect(frame.locator(':scope > *')).toHaveCount(3);
        expect(await frame.evaluate((el) => [...el.children].map((child) => child.className))).toEqual(['page-head', 'page-messages', 'page-content']);
        const order = await frame.evaluate((el) => {
          const h1 = el.querySelector('.page-head > h1')!;
          const tools = el.querySelector('.page-head > .page-actions');
          const body = el.querySelector('.page-content')!;
          const before = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
          return { toolsAfterTitle: !tools || before(h1, tools), bodyAfterTools: before(tools ?? h1, body) };
        });
        expect(order).toEqual({ toolsAfterTitle: true, bodyAfterTools: true });
        if (width === 390) {
          expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
        }
      });
    }
  });
}

const now = new Date().toISOString();
const thread = (id: string, status: string, extra: Record<string, unknown> = {}) => ({ id, title: `Request ${id}`, status, mine: true, created_at: now, updated_at: now, ...extra });
const boardThreads = [
  thread('failed', 'done', { outcome: 'failed' }),
  thread('question', 'needs_answer', { owner_mine: true, owner: 'me' }),
  thread('review', 'done'),
  thread('working', 'in_progress'),
  thread('closed', 'done', { completed_at: now }),
  thread('stopped', 'done', { outcome: 'stopped' }),
];

async function openBoard(page: Page, threads: unknown[]) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads, has_more: false } }));
  await signIn(page, (await fixture()).submitterToken);
}

const box = async (page: Page, selector: string) => (await page.locator(selector).boundingBox())!;

test('the board shows at most three lanes side by side, Failed above and Done and Stopped rows below', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  // Lanes slide in one after another; measure them at rest.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await openBoard(page, boardThreads);
  const lanes = page.locator('.ticket-lanes > .ticket-lane');
  await expect(lanes).toHaveCount(3);
  await expect(lanes.locator('.lane-heading h2')).toHaveText(['Needs you', 'Ready to review', 'Working']);
  const tops = await lanes.evaluateAll((items) => items.map((item) => Math.round(item.getBoundingClientRect().top)));
  expect(new Set(tops).size).toBe(1);
  const failed = await box(page, '[data-lane="failed"]');
  const row = await box(page, '.ticket-lanes');
  expect(failed.y + failed.height).toBeLessThanOrEqual(row.y);
  expect(failed.width).toBeGreaterThanOrEqual(row.width - 1);
  await expect(page.getByRole('region', { name: 'Run failed', exact: true }).locator('[data-thread-id="failed"]')).toBeVisible();
  for (const name of ['Done', 'Stopped']) {
    const group = page.getByRole('region', { name, exact: true });
    expect((await group.boundingBox())!.y).toBeGreaterThanOrEqual(row.y + row.height);
    expect((await group.boundingBox())!.width).toBeGreaterThanOrEqual(row.width - 1);
  }
  await expect(lanes.locator('.lane-count')).toHaveText(['1', '1', '1']);
});

test('Done and Stopped rows fold away and stay folded after a reload', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBoard(page, boardThreads);
  const done = page.getByRole('region', { name: 'Done', exact: true });
  const toggle = done.getByRole('button', { name: /^Done/ });
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
  await expect(done.locator('[data-thread-id="closed"]')).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(done.locator('[data-thread-id="closed"]')).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Stopped', exact: true }).locator('[data-thread-id="stopped"]')).toBeVisible();
  await page.reload();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(done.locator('[data-thread-id="closed"]')).toHaveCount(0);
  await toggle.click();
  await expect(done.locator('[data-thread-id="closed"]')).toBeVisible();
});

test('All clear stands in for Needs you, and the lanes stack in the same order on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openBoard(page, boardThreads.filter((row) => row.id !== 'question'));
  await expect(page.locator('.all-clear')).toContainText('All clear');
  await expect(page.getByRole('region', { name: 'Needs you', exact: true })).toHaveCount(0);
  const lanes = page.locator('.ticket-lanes > .ticket-lane');
  await expect(lanes.locator('.lane-heading h2')).toHaveText(['Ready to review', 'Working']);
  const [first, second] = await lanes.evaluateAll((items) => items.map((item) => item.getBoundingClientRect().top));
  expect(second).toBeGreaterThan(first);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('Filter shows the active filter as its label and clears it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openBoard(page, boardThreads);
  const tools = page.locator('.page-head .page-actions');
  const filter = tools.getByRole('button', { name: 'Filter', exact: true });
  await expect(page.getByLabel('Owner', { exact: true })).toBeHidden();
  await filter.click();
  await expect(filter).toHaveAttribute('aria-expanded', 'true');
  await page.getByLabel('Owner', { exact: true }).selectOption('me');
  const active = tools.getByRole('button', { name: 'Filter: Owner: Me', exact: true });
  await expect(active).toBeVisible();
  await expect(active).toContainText('Owner: Me');
  await expect(page.locator('[data-thread-id]')).toHaveCount(1);
  await tools.getByRole('button', { name: 'Clear filters', exact: true }).click();
  await expect(tools.getByRole('button', { name: 'Filter', exact: true })).toBeVisible();
  await expect(page.getByLabel('Owner', { exact: true })).toHaveValue('any');
  await expect(page.locator('[data-thread-id]')).toHaveCount(boardThreads.length);
});
