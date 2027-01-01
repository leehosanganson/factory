import { openBoardFilters } from './navigation.js';
import { expect, test } from './fixture.js';
import { chooseProject } from './controls.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Every sheet, dialog, menu and confirm opens through one layer system. These tests hold its shared
// rules: a modal layer keeps Tab inside and makes the page inert, Escape closes only the top layer, focus
// returns to the opener and never falls to the page body, typed text is kept, and letter shortcuts stay
// off while a layer is open or a field has focus. Requests are mocked; sign-in uses the fixture server.
const created = '2026-12-10T09:00:00Z';
const question = 'Keep the old grammar for old posts, or convert them all?';
const rows = [
  { id: 'ask-thread', title: 'Switch the blog to the new Markdown grammar', status: 'needs_answer', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'run-thread', title: 'Update the pricing page', status: 'in_progress', created_at: created, updated_at: created, mine: true, project: 'fixture' },
  { id: 'done-thread', title: 'Update the pricing table component', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' },
];

async function runtime(): Promise<Runtime> {
  return JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
}

async function mockRequests(page: Page, completed: string[] = []) {
  await page.route('**/ui/api/v1/threads**', (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const detail = /^\/ui\/api\/v1\/threads\/([^/]+)$/.exec(path);
    const entries = /^\/ui\/api\/v1\/threads\/([^/]+)\/entries$/.exec(path);
    const complete = /^\/ui\/api\/v1\/threads\/([^/]+)\/complete$/.exec(path);
    if (request.method() === 'GET' && path === '/ui/api/v1/threads') return route.fulfill({ json: { threads: rows, has_more: false } });
    if (request.method() === 'GET' && detail) {
      const row = rows.find((item) => item.id === detail[1]);
      if (!row) return route.fallback();
      const job = { id: `${row.id}-job`, status: row.status === 'in_progress' ? 'running' : 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: row.title }, ...(row.status === 'needs_answer' ? { awaiting_answer: { question } } : {}) };
      return route.fulfill({ json: { thread: row, jobs: [job], read_only: false } });
    }
    if (request.method() === 'GET' && entries && rows.some((item) => item.id === entries[1])) {
      return route.fulfill({ json: { entries: [], has_more: false } });
    }
    if (complete) {
      completed.push(complete[1]);
      return route.fulfill({ json: {} });
    }
    return route.fallback();
  });
}

async function signIn(page: Page, role: 'submitter' | 'operator' = 'submitter', completed: string[] = []) {
  const fixture = await runtime();
  await mockRequests(page, completed);
  // No native browser dialog may appear: every confirm is a layer.
  page.on('dialog', (dialog) => { throw new Error(`native dialog shown: ${dialog.message()}`); });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.locator('[data-lane="work"]')).toBeVisible();
}

const review = (page: Page) => page.getByRole('dialog', { name: 'Ticket review', exact: true });
const composer = (page: Page) => page.getByRole('dialog', { name: 'New ticket' });
const cardButton = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`);
const notOnBody = async (page: Page) => expect.poll(() => page.evaluate(() => document.activeElement !== document.body && document.activeElement !== null)).toBe(true);
const inert = (page: Page, selector: string) => page.evaluate((target) => !!document.querySelector(target)?.closest('[inert]'), selector);

// focusTrail presses key count times and returns the id or label of each focused element.
async function focusTrail(page: Page, key: string, count: number) {
  const trail: string[] = [];
  for (let index = 0; index < count; index++) {
    await page.keyboard.press(key);
    trail.push(await page.evaluate(() => {
      const active = document.activeElement as HTMLElement | null;
      const inside = !!active?.closest('dialog[open], [aria-modal="true"]');
      return `${inside ? 'in' : 'OUT'}:${active?.id || active?.getAttribute('aria-label') || active?.textContent?.trim().slice(0, 20) || active?.tagName}`;
    }));
  }
  return trail;
}

test.describe('New ticket composer', () => {
  test('is modal, keeps Tab and Shift+Tab inside, and returns focus to the button that opened it', async ({ page }) => {
    await signIn(page);
    const opener = page.locator('#new-request');
    await opener.click();
    const dialog = composer(page);
    await expect(dialog).toHaveAttribute('aria-modal', 'true');
    await expect(dialog.getByLabel('Ticket title', { exact: true })).toBeFocused();
    expect(await inert(page, 'main h1')).toBe(true);
    expect(await inert(page, '.sidebar')).toBe(true);
    for (const key of ['Tab', 'Shift+Tab']) {
      const trail = await focusTrail(page, key, 14);
      expect(trail.filter((step) => step.startsWith('OUT')), `${key} left the composer: ${trail.join(', ')}`).toEqual([]);
    }
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(opener).toBeFocused();
    expect(await inert(page, 'main h1')).toBe(false);
  });

  test('C opens it from a card and Escape returns focus to that card; C does nothing in a field or an open layer', async ({ page }) => {
    await signIn(page);
    const card = cardButton(page, 'run-thread');
    await card.focus();
    await page.keyboard.press('c');
    const task = composer(page).getByLabel('Ticket title', { exact: true });
    await expect(task).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(composer(page)).toBeHidden();
    await expect(card).toBeFocused();

    // A focused field takes the letter as text.
    await openBoardFilters(page);
    await page.getByLabel('Search tickets').fill('');
    await page.getByLabel('Search tickets').press('c');
    await expect(page.getByLabel('Search tickets')).toHaveValue('c');
    await expect(composer(page)).toBeHidden();
    await page.getByLabel('Search tickets').fill('');

    await page.keyboard.press('Escape');

    // With the review open as a modal sheet, C neither opens the composer nor types anywhere.
    await page.setViewportSize({ width: 1000, height: 800 });
    await card.click();
    await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
    await page.keyboard.press('c');
    await expect(composer(page)).toBeHidden();
    await page.keyboard.press('Escape');
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
  });

  test('closing keeps the typed task and says Draft kept', async ({ page }) => {
    await signIn(page);
    const opener = page.locator('#new-request');
    await opener.click();
    await composer(page).getByLabel('Ticket title', { exact: true }).fill('Check every footer link');
    await composer(page).getByRole('button', { name: 'Cancel' }).click();
    await expect(composer(page)).toBeHidden();
    await expect(opener).toBeFocused();
    await expect(page.locator('[data-announcer="polite"]')).toContainText('Draft kept');
    await opener.click();
    await expect(composer(page).getByLabel('Ticket title', { exact: true })).toHaveValue('Check every footer link');
    await expect(composer(page).getByText('Draft kept')).toBeVisible();
  });
});

test.describe('review sheet on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('is modal, keeps Tab inside, keeps the answer across Close and Escape, and returns focus to the card', async ({ page }) => {
    await signIn(page);
    const card = cardButton(page, 'ask-thread');
    await card.click();
    const sheet = review(page);
    await expect(sheet.getByRole('heading', { level: 2 })).toBeFocused();
    await expect(sheet).toHaveAttribute('aria-modal', 'true');
    expect(await inert(page, '[data-lane="work"]')).toBe(true);
    for (const key of ['Tab', 'Shift+Tab']) {
      const trail = await focusTrail(page, key, 30);
      expect(trail.filter((step) => step.startsWith('OUT')), `${key} left the sheet: ${trail.join(', ')}`).toEqual([]);
    }

    const answer = sheet.getByLabel('Your answer');
    await answer.fill('Convert them all');
    await sheet.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
    await notOnBody(page);
    await expect(page.locator('[data-announcer="polite"]')).toContainText('Draft kept');

    await card.click();
    await expect(review(page).getByLabel('Your answer')).toHaveValue('Convert them all');
    await expect(review(page).getByText('Draft kept')).toBeVisible();
    // Escape closes even with text in the field, because the text is kept.
    await review(page).getByLabel('Your answer').press('End');
    await review(page).getByLabel('Your answer').pressSequentially(', please');
    await page.keyboard.press('Escape');
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
    await card.click();
    await expect(review(page).getByLabel('Your answer')).toHaveValue('Convert them all, please');
  });

  test('the backdrop below the sheet closes it on a wider screen', async ({ page }) => {
    await page.setViewportSize({ width: 1000, height: 800 });
    await signIn(page);
    const card = cardButton(page, 'done-thread');
    await card.click();
    const sheet = review(page);
    await expect(sheet.getByRole('heading', { level: 2 })).toBeFocused();
    await expect(sheet).toHaveAttribute('aria-modal', 'true');
    const box = (await sheet.boundingBox())!;
    await page.mouse.click(box.x + box.width / 2, box.y + box.height + 20);
    await expect(sheet).toHaveCount(0);
    await expect(card).toBeFocused();
  });
});

test.describe('nested confirm', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('Escape closes only the confirm, then the sheet; Cancel closes nothing else and changes nothing', async ({ page }) => {
    const completed: string[] = [];
    await signIn(page, 'operator', completed);
    const card = cardButton(page, 'done-thread');
    await card.click();
    const sheet = review(page);
    const more = sheet.getByRole('button', { name: 'More actions' });
    await more.click();
    await sheet.getByRole('button', { name: 'Close ticket' }).click();
    const confirm = page.getByRole('dialog', { name: 'Close this ticket?' });
    await expect(confirm).toHaveAttribute('aria-modal', 'true');
    await expect(confirm.getByRole('button', { name: 'Close ticket' })).toBeFocused();
    expect(await inert(page, '.request-peek')).toBe(true);
    await page.keyboard.press('Escape');
    await expect(confirm).toHaveCount(0);
    await expect(sheet).toBeVisible();
    await expect(more).toBeFocused();

    await more.click();
    await sheet.getByRole('button', { name: 'Close ticket' }).click();
    await confirm.getByRole('button', { name: 'Cancel' }).click();
    await expect(confirm).toHaveCount(0);
    await expect(sheet).toBeVisible();
    await expect(more).toBeFocused();
    expect(completed).toEqual([]);

    await page.keyboard.press('Escape');
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
  });
});

test.describe('ticket review on a wide screen', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('keeps focus above the board, and Escape returns focus to the card', async ({ page }) => {
    await signIn(page);
    const card = cardButton(page, 'done-thread');
    await card.click();
    const sheet = review(page);
    await expect(sheet.getByRole('heading', { level: 2 })).toBeFocused();
    await expect(sheet).toHaveAttribute('aria-modal', 'true');
    expect(await inert(page, '[data-lane="work"]')).toBe(true);
    await cardButton(page, 'run-thread').focus();
    await expect(sheet.getByRole('heading', { level: 2 })).toBeFocused();
    await card.focus();
    await page.keyboard.press('Escape');
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
  });

  test('C waits for the sheet to close, then opens New ticket and returns focus', async ({ page }) => {
    await signIn(page);
    const card = cardButton(page, 'done-thread');
    await card.click();
    const title = review(page).getByRole('heading', { level: 2 });
    await expect(title).toBeFocused();
    await page.keyboard.press('c');
    await expect(composer(page)).toBeHidden();
    await expect(title).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(card).toBeFocused();
    await page.keyboard.press('c');
    await expect(composer(page).getByLabel('Ticket title', { exact: true })).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(card).toBeFocused();
    await openBoardFilters(page);
    const search = page.getByLabel('Search tickets');
    await search.fill('pricing');
    await search.press('Escape');
    await expect(search).toBeFocused();
  });

  test('stays modal and keeps focus when the window narrows past 1200px', async ({ page }) => {
    await signIn(page);
    const card = cardButton(page, 'done-thread');
    await card.click();
    await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
    await expect(review(page)).toHaveAttribute('aria-modal', 'true');
    const other = cardButton(page, 'run-thread');
    await other.focus();
    await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
    await page.setViewportSize({ width: 1000, height: 800 });
    await expect(review(page)).toHaveAttribute('aria-modal', 'true');
    expect(await inert(page, '[data-lane="work"]')).toBe(true);
    await expect.poll(() => page.evaluate(() => !!document.activeElement?.closest('[role="dialog"][aria-label="Ticket review"]'))).toBe(true);
    await notOnBody(page);
    await page.keyboard.press('Escape');
    await expect(review(page)).toHaveCount(0);
    await expect(card).toBeFocused();
  });
});

for (const [width, height] of [[568, 280], [1000, 280]] as const) test(`every filter can be reached at ${width}x${height}`, async ({ page }) => {
  await signIn(page);
  await page.setViewportSize({ width, height });
  await openBoardFilters(page);
  const search = page.getByLabel('Search tickets');
  // Tab brings the last field into view, above the phone's bottom bar, where a person can press it.
  await page.locator('#board-sort').focus();
  await page.keyboard.press('Tab');
  await expect(search).toBeFocused();
  await page.locator('#board-sort').focus();
  await page.locator('#board-filters').hover();
  await page.mouse.wheel(0, 600);
  await page.waitForTimeout(200);
  expect(await search.evaluate((field) => {
    const box = field.getBoundingClientRect();
    return field.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
  })).toBe(true);
});

test.describe('menus', () => {
  test('arrow keys move through a menu, and Escape closes it back to its button', async ({ page }) => {
    await signIn(page);
    await page.locator('#new-request').click();
    await chooseProject(page, 'fixture');
    await composer(page).getByLabel('Ticket title', { exact: true }).fill('Draft for the menu');
    await composer(page).getByRole('button', { name: 'Save draft' }).click();
    if (await page.locator('.drafts-tray:not([open])').count()) await page.locator('.drafts-tray summary').click();
    const more = page.locator('.draft-ticket').getByRole('button', { name: 'More', exact: true });
    await more.focus();
    await page.keyboard.press('ArrowDown');
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Edit', exact: true })).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true })).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true })).toHaveCount(0);
    await expect(more).toBeFocused();

    // A click elsewhere closes the menu and leaves focus where the person clicked.
    await more.click();
    await openBoardFilters(page);
    const search = page.getByLabel('Search tickets');
    await search.click();
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true })).toHaveCount(0);
    await expect(search).toBeFocused();
    // The open filters may lie over the draft.
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    await expect(search).toBeHidden();
    await more.click();
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true })).toBeVisible();
    await page.locator('main h1').click();
    await expect(page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true })).toHaveCount(0);
    await expect(more).not.toBeFocused();

    await more.click();
    await page.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true }).click();
    await expect(page.locator('.draft-ticket')).toHaveCount(0);
    await notOnBody(page);
  });
});
