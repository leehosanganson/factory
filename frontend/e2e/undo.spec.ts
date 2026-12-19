import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// One action model: a change shows one toast in the page's message slot with Undo for 10 seconds, then leaves an Undo
// chip on its card or line. Z undoes the latest change. Requests and notebooks are mocked; sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const people = [
  { id: 'alice', name: 'Alice Ray' },
  { id: 'bob', name: 'Bob Lee' },
];
type Row = { id: string; title: string; status: string; mine: boolean; created_at: string; updated_at: string; project: string; owner?: string; owner_name?: string; owner_mine?: boolean };
const rows: Row[] = [
  { id: 'undo-plain', title: 'Unassigned work', status: 'done', mine: true, created_at: created, updated_at: created, project: 'fixture' },
  { id: 'undo-other', title: 'Other work', status: 'done', mine: true, created_at: created, updated_at: created, project: 'fixture' },
];
type Said = { tone: string; text: string };

async function runtime(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
}

// listen records every message the announcer regions are given.
async function listen(page: Page) {
  await page.addInitScript(() => {
    const record: { tone: string; text: string }[] = [];
    const last = new Map<Element, string>();
    (window as unknown as { said: typeof record }).said = record;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) {
        const text = region.textContent ?? '';
        if (text && text !== last.get(region)) record.push({ tone: region.getAttribute('data-announcer') ?? '', text });
        last.set(region, text);
      }
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
}
const said = (page: Page) => page.evaluate(() => (window as unknown as { said: Said[] }).said.slice());
// heard waits until a region of that tone was given the words. Polite messages said close together are read as one.
const heard = (page: Page, tone: string, text: string) =>
  expect.poll(async () => (await said(page)).filter((entry) => entry.tone === tone).map((entry) => entry.text).join(' ')).toContain(text);

// mockOwners keeps each request's owner between reads, as the server does, and records every owner write.
async function mockOwners(page: Page, options: { failSave?: boolean } = {}) {
  const live = new Map<string, Partial<Row>>();
  const view = (row: Row): Row => ({ ...row, ...live.get(row.id) });
  const saves: string[] = [];
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: rows.map(view), has_more: false } }));
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people } }));
  for (const row of rows) await page.route(`**/ui/api/v1/threads/${row.id}`, (route) => route.fulfill({ json: { thread: view(row), jobs: [], read_only: false } }));
  await page.route('**/ui/api/v1/threads/*/owner', async (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    const owner = (route.request().postDataJSON() as { owner: string }).owner;
    saves.push(owner);
    if (options.failSave) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    const person = people.find((candidate) => candidate.id === owner);
    const fields: Partial<Row> = person ? { owner: person.id, owner_name: person.name, owner_mine: person.id === 'alice' } : { owner: undefined, owner_name: undefined, owner_mine: false };
    live.set(id, fields);
    return route.fulfill({ json: { id, owner_mine: fields.owner_mine ?? false, ...(person ? { owner: person.id, owner_name: person.name } : {}) } });
  });
  return saves;
}

async function signIn(page: Page) {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
const toast = (page: Page) => page.locator('.action-toast');

// setOwner opens the request's sheet and saves a new owner through its picker.
async function setOwner(page: Page, id: string, owner: string) {
  await card(page, id).locator('.thread-select').click();
  await page.getByText('Change owner or due date', { exact: true }).click();
  await page.getByLabel('Change owner', { exact: true }).selectOption(owner);
  await page.getByRole('button', { name: 'Save owner', exact: true }).click();
}

function overlaps(a: { x: number; y: number; width: number; height: number }, b: { x: number; y: number; width: number; height: number }) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

async function expectNoOverlap(target: Locator, others: Locator) {
  const box = await target.boundingBox();
  expect(box).not.toBeNull();
  for (const other of await others.all()) {
    const otherBox = await other.boundingBox();
    if (otherBox) expect(overlaps(box!, otherBox), 'the toast must not cover a card').toBe(false);
  }
}

test.describe('undo on the requests board', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('an owner change shows one toast with Undo in the page message slot, and Undo writes the old owner back', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(card(page, 'undo-plain').getByRole('img', { name: 'Bob Lee', exact: true })).toBeVisible();
    // One message, in the Requests page's message slot, clear of every card.
    await expect(toast(page)).toHaveCount(1);
    await expect(page.locator('[data-page="requests"] > .page-messages > .action-toast')).toHaveText(/Owner saved\./);
    await expect(page.locator('[data-message]:visible').filter({ hasText: /owner/i })).toHaveCount(1);
    await expectNoOverlap(toast(page), page.locator('article.request-card'));
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page)).toHaveCount(0);
    await expect(card(page, 'undo-plain').locator('.ticket-owner')).toHaveCount(0);
    expect(saves).toEqual(['bob', '']);
    await heard(page, 'polite', 'Undone: Owner saved');
    await expect(card(page, 'undo-plain').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
  });

  test('after 10 seconds the toast ends and the card keeps an Undo chip that still works', async ({ page }) => {
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveCount(1);
    await expect(card(page, 'undo-plain').getByRole('button', { name: 'Undo: Owner saved', exact: true })).toHaveCount(0);
    await page.clock.runFor(10_500);
    await expect(toast(page)).toHaveCount(0);
    const chip = card(page, 'undo-plain').getByRole('button', { name: 'Undo: Owner saved', exact: true });
    await expect(chip).toBeVisible();
    expect((await chip.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expect(card(page, 'undo-other').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
    await chip.click();
    await expect(chip).toHaveCount(0);
    await expect(card(page, 'undo-plain').locator('.ticket-owner')).toHaveCount(0);
    expect(saves).toEqual(['bob', '']);
  });

  test('Z undoes the latest change, says when there is nothing to undo, and is ignored while typing', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page);
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveCount(1);
    // Typing z in a field types it; nothing is undone.
    await page.getByRole('dialog', { name: 'Request review' }).getByRole('button', { name: 'Send back', exact: true }).click();
    const field = page.getByLabel('Follow-up task', { exact: true });
    await field.click();
    await page.keyboard.press('z');
    await expect(field).toHaveValue('z');
    expect(saves).toEqual(['bob']);
    await page.getByRole('heading', { name: 'Requests', exact: true }).click();
    await page.keyboard.press('z');
    await expect(card(page, 'undo-plain').locator('.ticket-owner')).toHaveCount(0);
    expect(saves).toEqual(['bob', '']);
    await heard(page, 'polite', 'Undone: Owner saved');
    await page.keyboard.press('z');
    await heard(page, 'polite', 'Nothing to undo');
    expect(saves).toEqual(['bob', '']);
  });

  test('a failed change shows its reason and no Undo', async ({ page }) => {
    await listen(page);
    const saves = await mockOwners(page, { failSave: true });
    await page.clock.install();
    await signIn(page);
    await setOwner(page, 'undo-plain', 'bob');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await expect(toast(page)).toHaveText('The owner was not saved. Try again.');
    await expect(toast(page).getByRole('button')).toHaveCount(0);
    await heard(page, 'assertive', 'The owner was not saved. Try again.');
    await page.clock.runFor(10_500);
    await expect(toast(page)).toHaveCount(0);
    await expect(card(page, 'undo-plain').getByRole('button', { name: /^Undo/ })).toHaveCount(0);
    await page.getByRole('heading', { name: 'Requests', exact: true }).click();
    await page.keyboard.press('z');
    expect(saves).toEqual(['bob']);
  });
});

// A notebook result kept inline below the page title can be undone: Undo restores the version before it.
const heading = '# Renovation plan\n\n';
const before = 'The kitchen needs new cabinets.';
const after = 'The kitchen needs new cabinets and a new sink.';
const task = 'Add what else the kitchen needs.';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');

async function mockNotebook(page: Page) {
  const state = { content: heading + before, actions: [] as string[] };
  const info = () => ({ file: 'plan.md', title: 'Renovation plan', hash: sha(state.content), size: Buffer.byteLength(state.content), updated_at: created });
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info()], truncated: false, skipped: [] } });
    if (path === '/house-plan/working') return route.fulfill({ json: { hand_offs: [] } });
    if (path === '/house-plan/results/undo-job') {
      return route.fulfill({ json: { kept: false, pages: [{ path: 'pages/plan.md', title: 'Renovation plan', status: 'changed', regions: [{ before_start: 3, before_end: 3, after_start: 3, after_end: 3, before, after }] }], truncated: false } });
    }
    const action = path.match(/^\/house-plan\/results\/undo-job\/(keep|restore-before)$/)?.[1];
    if (action && route.request().method() === 'POST') {
      state.actions.push(action);
      state.content = heading + (action === 'keep' ? after : before);
      return route.fulfill({ json: {} });
    }
    if (path === '/house-plan/pages/plan.md' && route.request().method() === 'GET') return route.fulfill({ json: { page: info(), content: state.content } });
    return route.fallback();
  });
  await page.route('**/ui/api/v1/threads', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return route.fulfill({ status: 201, json: { thread: { id: 'undo-thread' }, job: { id: 'undo-job', status: 'queued', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } } } });
  });
  await page.route('**/ui/api/v1/jobs/undo-job', (route) => route.fulfill({
    json: { id: 'undo-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'house-plan', task } },
  }));
  return state;
}

// keepInline hands the page to an agent, waits for its result below the title, and keeps it.
async function keepInline(page: Page) {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Notebooks', exact: true }).click();
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.locator('#page-text')).toHaveValue(before);
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  await page.getByLabel('What should the agent do?').fill(task);
  await page.getByRole('button', { name: 'Send to the agent', exact: true }).click();
  const review = page.locator('section.review');
  await expect(review.locator('.review-after')).toContainText(after, { timeout: 10_000 });
  await review.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await review.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect(page.locator('#page-text')).toHaveValue(after);
  return review;
}

test.describe('undo on a notebook page', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('a kept result can be undone from its toast', async ({ page }) => {
    await listen(page);
    const notebook = await mockNotebook(page);
    await page.clock.install();
    const review = await keepInline(page);
    // The result shows once, in place in the review, with Undo.
    const shown = review.locator('.action-toast');
    await expect(shown).toContainText('Kept. These changes are now in your notebook.');
    await expect(page.locator('.action-toast')).toHaveCount(1);
    await shown.getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(page.locator('#page-text')).toHaveValue(before);
    expect(notebook.actions).toEqual(['keep', 'restore-before']);
    await expect(page.locator('.action-toast')).toHaveCount(0);
    await expect(review.locator('[data-message="note"]')).toHaveText('The pages show the versions from before this was kept.');
    await heard(page, 'polite', 'Undone: Kept. These changes are now in your notebook');
  });

  test('a kept result can be undone from its line after the toast ends', async ({ page }) => {
    const notebook = await mockNotebook(page);
    await page.clock.install();
    const review = await keepInline(page);
    await expect(review.locator('.action-toast')).toHaveCount(1);
    // Focus on the result pauses the toast, so move it away first.
    await page.locator('#page-text').focus();
    await page.clock.runFor(10_500);
    await expect(page.locator('.action-toast')).toHaveCount(0);
    await expect(review.locator('[data-message="note"]')).toHaveText('These changes are in your notebook.');
    const chip = review.getByRole('button', { name: /^Undo: Kept/ });
    await expect(chip).toBeVisible();
    await chip.click();
    await expect(page.locator('#page-text')).toHaveValue(before);
    expect(notebook.actions).toEqual(['keep', 'restore-before']);
    await expect(chip).toHaveCount(0);
  });
});
