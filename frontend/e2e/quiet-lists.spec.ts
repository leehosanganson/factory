import { readFile } from 'node:fs/promises';
import type { Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The Inbox, a page's History and the New request form say what they can with marks, faces and place. These specs hold
// what a glance cannot check: names for screen readers, keys, empty and failed lists, long names and many rows.
const now = Date.now();
const ago = (hours: number) => new Date(now - hours * 3600_000).toISOString();
const long = 'Rewrite the opening hours on every page of the website, in the footer and on the door sign, before the holidays start';
const word = 'Kitchenrenovationandgardenplanningwithallthequotesfromeverybuilder';
type Any = Record<string, unknown>;

async function signIn(page: Page, hash: string) {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.evaluate((to) => { location.hash = to; }, hash);
}

async function fitsPhone(page: Page, rows: string) {
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
  for (const row of await page.locator(rows).all()) {
    const box = (await row.boundingBox())!;
    expect(box.height).toBeGreaterThanOrEqual(44);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
  }
}

// facesInLine checks that the first face of every version stands on the line, whether or not its row shows a title.
const facesInLine = (page: Page) => expect.poll(() => page.locator('.history-row').evaluateAll((rows) =>
  new Set(rows.map((row) => Math.round(row.querySelector('.ticket-face')!.getBoundingClientRect().left - row.getBoundingClientRect().left))).size)).toBe(1);

const thread = (id: string, title: string, fields: Any) => ({ id, title, status: 'done', job_ids: [], created_at: ago(5), updated_at: ago(1), ...fields });
const notice = (id: number, thread_id: string, status: string, title: string, hours: number, fields: Any = {}) => ({ id, thread_id, status, title, created_at: ago(hours), ...fields });

async function mockInbox(page: Page, notifications: () => unknown[] | undefined) {
  await page.route('**/ui/api/v1/threads?*', (route) => route.fulfill({ json: { has_more: false, threads: [
    thread('ask', long, { status: 'needs_answer', question: 'After 7 days?', agent: 'Claude Code', assigned_agent: 'claude' }),
    thread('any', 'Sort the photos', { status: 'in_progress', assigned_agent: 'automatic' }),
  ] } }));
  await page.route('**/ui/api/v1/notifications**', (route) => {
    if (route.request().method() !== 'GET') return route.fulfill({ status: 204 });
    const rows = notifications();
    return rows ? route.fulfill({ json: { notifications: rows, has_more: false } }) : route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
  });
}
const notices = [
  notice(9, 'ask', 'needs_answer', long, 2),
  notice(8, 'team', 'comment', word, 3, { count: 4 }),
  notice(7, 'any', 'in_progress', 'Sort the photos', 27),
  notice(6, 'gone', 'done', 'Paint the meeting room', 400),
];

test('an Inbox row shows why, who and when, and no face the notice does not give', async ({ page }) => {
  await mockInbox(page, () => notices);
  await signIn(page, '#inbox-title');
  const rows = page.locator('.notice-row');
  await expect(rows).toHaveCount(4);
  await expect(page.getByRole('region', { name: 'Needs you' }).locator('.notice-row')).toHaveCount(1);
  await expect(page.getByRole('region', { name: 'Earlier' }).getByRole('button', { name: 'Open: Sort the photos' })).toBeVisible();
  await expect(rows.nth(0).getByRole('img', { name: 'Needs you', exact: true })).toBeVisible();
  await expect(rows.nth(0).getByRole('img', { name: 'Claude Code', exact: true })).toBeVisible();
  await expect(rows.nth(0).locator('time')).toHaveText('2h');
  await expect(rows.nth(0).locator('time')).toHaveAttribute('title', /^Asked .*\d/);
  // Who wrote the comments is not in the notice, no agent was picked, and the last ticket is not loaded.
  for (const row of [1, 2, 3]) await expect(rows.nth(row).locator('.ticket-face')).toHaveCount(0);
  await expect(rows.nth(1).getByRole('button', { name: `4 new comments on ${word}`, exact: true })).toBeVisible();
  const reasons = await page.locator('.notice-row:not([data-question]) .notice-ask').evaluateAll(items => items.map(item => item.getBoundingClientRect().left));
  expect(new Set(reasons).size).toBe(1);
  await fitsPhone(page, '.notice-row, .notice-title');
  await page.getByRole('link', { name: 'This week', exact: true }).click();
  await expect(page).toHaveURL(/#digest$/);
});

test('unread rows stay marked while the Inbox is open, and are read on the next visit', async ({ page }) => {
  await mockInbox(page, () => notices);
  await signIn(page, '#inbox-title');
  const unread = page.locator('.notice-row').getByRole('img', { name: 'Unread', exact: true });
  await expect(page.locator('.notice-row')).toHaveCount(4);
  await expect(unread).toHaveCount(4);
  await page.evaluate(() => { location.hash = '#workbench'; });
  await expect(page.locator('#requests-title')).toBeVisible();
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(page.locator('.notice-row').first()).toBeVisible();
  await expect(unread).toHaveCount(0);
});

test('Enter on a title and a click anywhere on its row open the ticket', async ({ page }) => {
  await mockInbox(page, () => notices);
  await signIn(page, '#inbox-title');
  const row = page.locator('.notice-row').first();
  await row.getByRole('button', { name: long, exact: true }).focus();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/#request\/ask$/);
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  const time = row.locator('time');
  await row.hover();
  const open = row.getByRole('button', { name: `Open: ${long}`, exact: true });
  await expect(open).toHaveCSS('opacity', '1');
  await expect(time).toHaveCSS('opacity', '0');
  const stamp = (await time.boundingBox())!;
  const box = (await row.boundingBox())!;
  await row.click({ position: { x: stamp.x + stamp.width / 2 - box.x, y: stamp.y + stamp.height / 2 - box.y } });
  await expect(page).toHaveURL(/#request\/ask$/);
});

test('the Inbox loads, says it is empty, and offers Try again when it cannot load', async ({ page }) => {
  let rows: unknown[] | undefined = undefined;
  await mockInbox(page, () => rows);
  await signIn(page, '#inbox-title');
  const inbox = page.locator('.notification-list');
  await expect(inbox.getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
  rows = [];
  await inbox.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(inbox).toContainText('All caught up');
  await expect(inbox.getByRole('button', { name: 'Try again', exact: true })).toHaveCount(0);
});

test('fifty Inbox rows keep one line each on a desktop', async ({ page }) => {
  await mockInbox(page, () => Array.from({ length: 50 }, (_, i) => notice(100 - i, `t${i}`, 'done', `Request number ${i}`, i * 5)));
  await page.setViewportSize({ width: 1280, height: 800 });
  await signIn(page, '#inbox-title');
  await expect(page.locator('.notice-row')).toHaveCount(50);
  const heights = await page.locator('.notice-row').evaluateAll((rows) => rows.map((row) => row.getBoundingClientRect().height));
  expect(Math.max(...heights)).toBeLessThanOrEqual(40);
  await fitsPhone(page, '.notice-row');
});

const id = (index: number) => index.toString(16).padStart(40, '0');
const edited = (index: number, time: string, who: string, makers: Any[] | undefined, description = `${who} edited Renovation plan`) => ({ id: id(index), time, who, makers, description });
const pageInfo = { file: 'plan.md', title: 'Renovation plan', hash: 'a'.repeat(64), size: 9, updated_at: ago(2) };

async function mockHistory(page: Page, versions: () => unknown[] | undefined) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/notebooks')) return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House plan' }] } });
    if (path.endsWith('/working')) return route.fulfill({ json: { hand_offs: [], more: false } });
    const listed = versions();
    if (path.endsWith('/history')) return listed ? route.fulfill({ json: { versions: listed, truncated: false } }) : route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'The history is not available right now.' } } });
    if (path.includes('/history/')) return route.fulfill({ json: { version: (listed as Any[]).find((version) => path.endsWith(String(version.id))), content: 'Order the tiles.' } });
    return route.fulfill({ json: { page: pageInfo, content: 'Order the tiles.' } });
  });
}
const historyHash = '#notebook/house-plan/plan.md/history';

test('History draws who made each version: an agent, Factory, several people and a removed person', async ({ page }) => {
  // Midday on fixed days, so a run around midnight has the same days.
  const day = (days: number, hour: number) => { const at = new Date(); at.setDate(at.getDate() - days); at.setHours(hour, 0, 0, 0); return at.toISOString(); };
  await mockHistory(page, () => [
    edited(1, day(1, 15), 'Claude Code', [{ name: 'Mira', agent: 'Claude Code' }], long),
    edited(2, day(1, 11), 'Someone', [{ name: 'Someone' }]),
    edited(3, day(3, 12), 'Mira', [{ name: word }, { name: 'Leo' }, { name: 'you' }, { name: 'Ana' }, { name: 'Tom' }]),
    edited(4, day(3, 11), 'Before names were recorded', undefined, 'Edited Renovation plan'),
    edited(5, day(9, 9), 'Factory', undefined, 'Factory started the plan'),
  ]);
  await signIn(page, historyHash);
  const rows = page.getByRole('list', { name: 'Versions' }).getByRole('listitem');
  await expect(rows).toHaveCount(5);
  await expect(rows.nth(0)).toContainText('Current version');
  await expect(rows.nth(0).locator('[data-current] .agent-face')).toHaveAttribute('title', 'Claude Code');
  await expect(rows.nth(0)).toContainText(long);
  // A removed person has a plain figure, not letters, and Factory its own mark.
  await expect(rows.nth(1).locator('.ticket-face svg')).toHaveCount(1);
  await expect(rows.nth(1).locator('.maker-name')).toHaveText('Someone');
  await expect(rows.nth(2).locator('.maker-name')).toHaveCount(3);
  await expect(rows.nth(2).locator('.maker-more')).toHaveText('+2');
  await expect(rows.nth(3).locator('.maker-unnamed')).toBeVisible();
  await expect(rows.nth(4).locator('.maker-factory')).toBeVisible();
  // Each day is said once, above its first version.
  await expect(page.locator('.history-day')).toHaveCount(3);
  await expect(rows.nth(0).locator('.history-day')).toHaveText('Yesterday');
  await expect(rows.nth(1).locator('.history-day')).toHaveCount(0);
  await facesInLine(page);
  await rows.nth(1).getByRole('link', { name: 'Someone edited Renovation plan', exact: true }).focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('.old-version h1')).toHaveText(/^Version from /);
  await expect(page.locator('.version-facts .maker-name')).toHaveText('Someone');
  await page.goBack();
  await expect(rows).toHaveCount(5);
  await fitsPhone(page, '.history-row');
  await facesInLine(page);
});

test('History says when it is empty or cannot load, and holds fifty versions', async ({ page }) => {
  let versions: unknown[] | undefined;
  await mockHistory(page, () => versions);
  await signIn(page, historyHash);
  const problem = page.locator('.history-page [data-message="error"]');
  await expect(problem).toContainText('The history is not available right now.');
  versions = [];
  await problem.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(problem).toHaveCount(0);
  await expect(page.locator('.history-page')).toContainText('No earlier versions yet.');
  versions = Array.from({ length: 50 }, (_, i) => edited(i + 1, ago(i * 7), 'Mira', [{ name: 'Mira' }]));
  await page.reload();
  await expect(page.locator('.history-row')).toHaveCount(50);
  await expect(page.locator('[data-current]')).toHaveCount(1);
  await fitsPhone(page, '.history-row');
});

test('the project field shows by its look that a request still needs a project', async ({ page }) => {
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: ['fixture', 'website'], folder_projects: [] } });
  });
  await page.route('**/ui/login', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: ['fixture', 'website'], folder_projects: [] } });
  });
  await signIn(page, '#workbench');
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  const project = dialog.getByRole('button', { name: 'Project', exact: true });
  const start = dialog.getByRole('button', { name: 'Start now', exact: true });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.mouse.move(0, 0);
  const look = () => project.evaluate(element => {
    const style = getComputedStyle(element);
    return { ink: style.color, fill: style.backgroundColor };
  });
  await expect(project).toHaveText('Choose a project');
  const empty = await look();
  // The reason is still said on the button that waits for it.
  await expect(start).toBeDisabled();
  await expect(start).toHaveAccessibleDescription(/Choose a project/);
  await expect(dialog.getByRole('button', { name: 'Add unassigned' })).toBeDisabled();
  await dialog.getByLabel('Ticket title', { exact: true }).fill('Tidy the footer links');
  const needed = await look();
  expect(needed.fill).not.toBe(empty.fill);
  expect(needed.ink).not.toBe(empty.ink);
  await project.click();
  await page.getByRole('option', { name: 'website', exact: true }).click();
  await page.mouse.move(0, 0);
  await expect(project).toHaveText('website');
  const chosen = await look();
  expect(chosen.fill).not.toBe(needed.fill);
  expect(chosen.ink).not.toBe(needed.ink);
  expect(chosen).not.toEqual(empty);
});
