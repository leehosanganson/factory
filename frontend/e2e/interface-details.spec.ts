import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';
import { visitPage } from './navigation.js';
import { openEditor } from './editor-page.js';
import { LiveMock } from './live-mock.js';

// Small interface details that are easy to break: what a notice does when the person moves on, and the size, words and
// room of the controls and labels on a request and a notebook page.
const at = '2026-12-19T09:00:00Z';
const wide = { width: 1280, height: 900 };
const phone = { width: 390, height: 844 };
const toast = (page: Page) => page.locator('.action-toast');
const sheet = (page: Page) => page.locator('.thread-result');
type Finished = Partial<Row> & { delivery?: 'folder' };
const finished = (id: string, fields: Finished = {}) => todoRow(id, 'Fix the footer links', { status: 'done', agent: 'Pi', ...fields });
const job = (fields: object) => ({ id: 'job-1', status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'fixture', task: 'Fix the footer links' }, agent_name: 'Pi', agent: 'Pi', reply: 'Done.', verification: { checks: [], limitations: [] }, changes: [{ path: 'a.html', added: 1, deleted: 1 }], ...fields });

async function serve(page: Page, row: Row, latest: object) {
  await page.route(`**/ui/api/v1/threads/${row.id}`, (route) => route.fulfill({ json: { thread: row, jobs: [latest] } }));
}
async function openRequest(page: Page, id: string) {
  await page.evaluate((hash) => { location.hash = hash; }, `#request/${id}`);
  await expect(sheet(page).locator('h2').first()).toBeVisible();
}
async function box(locator: Locator) {
  const found = await locator.boundingBox();
  expect(found).not.toBeNull();
  return found!;
}

test.describe('a notice when the person goes to another page', () => {
  test.use({ viewport: wide });

  test('a finished action\'s notice stays over its own page and ends on the next one', async ({ page }, info) => {
    const row = finished('merge-me');
    await mockTickets(page, [row]);
    await serve(page, row, job({ verification: { checks: [{ name: 'tests', outcome: 'passed' }] }, pull_request: { url: 'https://github.com/e/s/pull/3', number: 3, can_merge: true, review: { state: 'waiting' } } }));
    await page.route('**/ui/api/v1/threads/merge-me/merge', (route) => route.fulfill({ json: { thread: { ...row, completed_at: at }, merged: true } }));
    await signIn(page, info);
    await openRequest(page, row.id);
    await sheet(page).getByRole('button', { name: 'Approve', exact: true }).click();
    await expect(toast(page)).toContainText('Approved. Pull request #3 merged.');
    // The sheet closes back to the board it opened over, which is the same page.
    await page.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(sheet(page)).toHaveCount(0);
    await expect(toast(page)).toContainText('Approved. Pull request #3 merged.');
    await visitPage(page, 'Goals');
    await expect(page.getByRole('heading', { level: 1, name: 'Goals', exact: true })).toBeVisible();
    await expect(toast(page)).toHaveCount(0);
  });

  test('a notice with an Undo still possible stays, and its Undo works from the next page', async ({ page }, info) => {
    const state = await mockTickets(page, [todoRow('give-away', 'Fix the footer links')]);
    await signIn(page, info);
    await assign(page, 'Bob Lee');
    await expect(toast(page)).toContainText('Assigned to Bob Lee.');
    await visitPage(page, 'Goals');
    await expect(page.getByRole('heading', { level: 1, name: 'Goals', exact: true })).toBeVisible();
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page)).toHaveCount(0);
    await expect.poll(() => state.ownerPuts.map((put) => put.owner)).toEqual(['bob', '']);
  });

  test('a failure stays, then ends after its usual time', async ({ page }, info) => {
    const state = await mockTickets(page, [todoRow('refused', 'Fix the footer links')]);
    state.refuse = () => ({ status: 500, code: 'internal' });
    await page.clock.install();
    await signIn(page, info);
    await assign(page, 'Bob Lee');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await visitPage(page, 'Goals');
    await expect(page.getByRole('heading', { level: 1, name: 'Goals', exact: true })).toBeVisible();
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await page.clock.runFor(11_000);
    await expect(toast(page)).toHaveCount(0);
  });

  async function assign(page: Page, name: string) {
    await page.locator('article.request-card').getByRole('button', { name: 'Assignee: No one', exact: true }).click();
    await page.getByRole('menuitemradio', { name, exact: true }).click();
  }
});

test.describe('Ask Factory to check', () => {
  test.use({ viewport: wide });
  // A run that only tests the work saves no new change, so a request whose change waits in the projects folder would lose it.
  test('is offered for a pull request, and not for a change saved in the projects folder', async ({ page }, info) => {
    const inFolder = finished('in-folder', { check: 'not_checked', delivery: 'folder', task: 'Add a contact page', title: 'Add a contact page' });
    const pulled = finished('pulled', { check: 'not_checked' });
    await mockTickets(page, [inFolder, pulled]);
    await serve(page, inFolder, job({ folder_result: { project: 'fixture', branch: 'factory/11111111', applied: false, undone: false, can_approve: true, applying: false, approval_error: '' } }));
    await serve(page, pulled, job({ pull_request: { url: 'https://github.com/e/s/pull/3', number: 3, review: { state: 'waiting' } } }));
    await signIn(page, info);
    const ask = page.getByRole('menuitem', { name: 'Ask Factory to check this', exact: true });
    const more = (id: string) => page.locator('article.request-card').filter({ has: page.locator(`[data-thread-id="${id}"]`) }).getByRole('button', { name: /^More/ });
    await page.locator('[data-thread-id="pulled"]').hover();
    await more('pulled').click();
    await expect(ask).toBeVisible();
    await page.keyboard.press('Escape');
    await page.locator('[data-thread-id="in-folder"]').hover();
    await more('in-folder').click();
    await expect(page.getByRole('menuitem', { name: 'Send back', exact: true })).toBeVisible();
    await expect(ask).toHaveCount(0);
    await page.keyboard.press('Escape');

    await openRequest(page, 'pulled');
    await expect(sheet(page).getByRole('button', { name: 'Ask Factory to check this work', exact: true })).toBeVisible();
    await openRequest(page, 'in-folder');
    await expect(sheet(page).getByText('Finished, but not checked')).toBeVisible();
    await expect(sheet(page).getByText('If something looks wrong, send a follow-up.')).toBeVisible();
    await expect(sheet(page).getByRole('button', { name: /Ask Factory/ })).toHaveCount(0);
  });
});

for (const viewport of [wide, phone]) {
  test.describe(`at ${viewport.width}px`, () => {
    test.use({ viewport });

    test('the assignee keeps its label and its whole name', async ({ page }, info) => {
      const row = finished('labelled');
      await mockTickets(page, [row]);
      await serve(page, row, job({}));
      await signIn(page, info);
      await openRequest(page, row.id);
      const context = sheet(page).locator('.request-context');
      await expect(context.getByText('Assignee', { exact: true })).toBeVisible();
      const name = context.locator('.assignee-name');
      await expect(name).toHaveText('Pi');
      expect(await name.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
      const right = await box(context.locator('.assignee-trigger'));
      expect(right.x + right.width).toBeLessThanOrEqual(viewport.width);
    });

    test('Start again is as tall as the other buttons', async ({ page }, info) => {
      const row = finished('stopped', { outcome: 'stopped' });
      await mockTickets(page, [row]);
      await serve(page, row, job({ status: 'canceled' }));
      await signIn(page, info);
      await openRequest(page, row.id);
      const again = await box(sheet(page).getByRole('button', { name: 'Start again', exact: true }));
      expect(Math.round(again.height)).toBe(viewport === phone ? 44 : 30);
    });

    test('Send back lines up with the comment box, which grows with its text', async ({ page }, info) => {
      const row = finished('send-back');
      await mockTickets(page, [row]);
      await serve(page, row, job({}));
      await signIn(page, info);
      await openRequest(page, row.id);
      const field = sheet(page).getByLabel('Add a comment');
      const send = sheet(page).getByRole('button', { name: 'Send back', exact: true });
      // off is how far the button's top and bottom are from the box's, read together because the sheet slides in.
      const off = () => send.evaluate((button) => {
        const [mine, its] = [button.getBoundingClientRect(), button.closest('form')!.querySelector('textarea')!.getBoundingClientRect()];
        return { top: Math.round(Math.abs(mine.top - its.top)), bottom: Math.round(Math.abs(mine.bottom - its.bottom)) };
      });
      expect(await off()).toEqual({ top: 0, bottom: 0 });
      const empty = await box(field);
      // Off or on, the edge is the one every secondary button has.
      const edge = (button: Locator) => button.evaluate((element) => { const style = getComputedStyle(element); return `${style.borderTopWidth} ${style.borderTopColor} ${style.boxShadow}`; });
      const control = await page.evaluate(() => {
        const probe = document.createElement('span');
        probe.style.color = 'var(--control-line)';
        document.body.append(probe);
        const color = getComputedStyle(probe).color;
        probe.remove();
        return `1px ${color} none`;
      });
      await expect(send).toBeDisabled();
      expect(await edge(send)).toBe(control);
      await field.fill('One\nTwo\nThree');
      await expect(send).toBeEnabled();
      await expect.poll(() => edge(send)).toBe(control);
      const grown = await box(field);
      expect(grown.height).toBeGreaterThan(empty.height + 30);
      expect(await field.evaluate((element) => element.scrollHeight <= element.clientHeight)).toBe(true);
      expect((await off()).bottom).toBe(0);
      await field.fill('');
      await expect.poll(async () => (await box(field)).height).toBe(empty.height);
    });

    test('initials keep clear of the edge of their circle', async ({ page }, info) => {
      const row = finished('faces', { owner: 'mw', owner_name: 'Mona Wm' });
      await mockTickets(page, [row]);
      await serve(page, row, job({}));
      await page.route('**/ui/api/v1/threads/faces/entries**', (route) => route.fulfill({ json: { entries: [{ id: 'c1', kind: 'comment', author: 'mw', author_name: 'Mona Wm', author_kind: 'person', body: 'Thanks.', created_at: at }], has_more: false, next_cursor: '' } }));
      await signIn(page, info);
      await openRequest(page, row.id);
      await expectRoom(sheet(page).locator('.comment-avatar', { hasText: 'MW' }).first());
      await expectRoom(page.locator('.ticket-face', { hasText: 'MW' }).first());
    });

    test('initials keep clear of the edge on a notebook page', async ({ page }) => {
      const mock = new LiveMock('# Renovation plan\n\nBuy tiles.');
      mock.join('c-1', { id: 'u-1', name: 'Mona Wm', kind: 'person' });
      await openEditor(page, 'Buy tiles.', mock);
      const face = page.locator('.live-face', { hasText: 'MW' }).first();
      await expect(face).toBeVisible();
      expect((await box(face)).width).toBe(24);
      await expectRoom(face);
    });

    test('people on a notebook page never squeeze its title', async ({ page }) => {
      const mock = new LiveMock('# Renovation plan\n\nBuy tiles.');
      mock.join('c-1', { id: 'u-1', name: 'Mona Wm', kind: 'person' });
      mock.join('c-2', { id: 'u-2', name: 'Will Mw', kind: 'person' });
      if (viewport === phone) await page.setViewportSize({ width: 360, height: 800 });
      await openEditor(page, 'Buy tiles.', mock);
      await expect(page.locator('.live-face', { hasText: 'WM' }).first()).toBeVisible();
      const heading = page.getByRole('heading', { level: 1, name: 'Renovation plan', exact: true });
      const title = await heading.evaluate((element) => {
        const range = document.createRange();
        range.selectNodeContents(element);
        return { lines: range.getClientRects().length, right: range.getBoundingClientRect().right, screen: innerWidth };
      });
      expect(title.lines).toBe(1);
      expect(title.right).toBeLessThanOrEqual(title.screen);
      const [back, assign, name] = [await box(page.getByRole('link', { name: 'Back to pages' })), await box(page.getByRole('button', { name: 'Assign', exact: true })), await box(heading)];
      // The buttons share one line. On a phone the title is under them, and otherwise it is between them.
      expect(Math.abs(back.y + back.height / 2 - assign.y - assign.height / 2)).toBeLessThanOrEqual(1);
      if (viewport === phone) expect(name.y).toBeGreaterThanOrEqual(assign.y + assign.height - 1);
      else expect(name.x + name.width).toBeLessThanOrEqual(assign.x);
    });

    test('a long notebook page title takes two lines before it is cut', async ({ page }) => {
      const title = 'Renovation plan for the ground floor kitchen, the hall, the stairs and the back garden, to finish before the end of next spring';
      await openEditor(page, 'Buy tiles.');
      await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages/plan.md', (route) => route.request().method() === 'GET'
        ? route.fulfill({ json: { page: { file: 'plan.md', title, hash: 'a'.repeat(64), size: 10, updated_at: at }, content: `# ${title}\n\nBuy tiles.` } }) : route.fallback());
      await page.reload();
      const heading = page.getByRole('heading', { level: 1, name: title, exact: true });
      await expect(heading).toBeVisible();
      await expect(heading).toHaveAttribute('title', title);
      const lines = await heading.evaluate((element) => element.clientHeight / parseFloat(getComputedStyle(element).lineHeight));
      if (viewport === phone) expect(Math.round(lines)).toBe(2);
      else expect(Math.round(lines)).toBeGreaterThanOrEqual(2);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    });
  });
}

// expectRoom checks that the widest line of a face's letters leaves at least 2px of the circle on both sides.
async function expectRoom(face: Locator) {
  await expect(face).toBeVisible();
  const room = await face.evaluate((element) => {
    const range = document.createRange();
    range.selectNodeContents(element);
    return (element.getBoundingClientRect().width - range.getBoundingClientRect().width) / 2;
  });
  expect(room).toBeGreaterThanOrEqual(2);
}
