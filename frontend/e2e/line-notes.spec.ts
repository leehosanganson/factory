import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { addNote, diff, savedNotes, openReview, requestID, result, review, showReview } from './review-mock.js';

const composer = '.comment-composer';
// The server marks only the newest approvable run, so a replaced run has nothing to approve.
const earlier = result({ pull_request: undefined });
const block = '“Use make run to start.”';
const twoNotes = [
  'Notes on lines of the change:', '',
  '- `README.md`, line 1: ``Use `make run` to start.``', '  Say which folder.',
  '- `src/greet.go`, removed line 11: `\tprint("hi")`', '  Keep this.', '', '  It is used.',
].join('\n');

test('a document note can be edited and removed', async ({ page }) => {
  await openReview(page);
  const greet = diff(page);
  await addNote(page, block, 'Once is enough.');
  await expect(greet.locator('.document-block + .line-note')).toHaveText(/^Once is enough\.Not sent yet/);
  await greet.getByRole('button', { name: 'Edit the note on “Use make run to start.”', exact: true }).last().click();
  const box = page.getByLabel('Note on “Use make run to start.”', { exact: true });
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('Once is enough.');
  await box.fill('Say it once.');
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(greet.locator('.line-note')).toHaveText(/^Say it once\./);
  expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);

  await greet.getByRole('button', { name: 'Remove the note on “Use make run to start.”', exact: true }).click();
  await expect(greet.locator('.line-note')).toHaveCount(0);
  await expect(review(page).getByRole('button', { name: 'Send back', exact: true })).toBeDisabled();
});

test('Escape saves the note and returns focus to the block', async ({ page }) => {
  await openReview(page);
  const add = diff(page).locator('.line-note-add');
  await add.focus();
  await page.keyboard.press('Enter');
  await page.keyboard.type('Kept on Escape');
  await page.keyboard.press('Escape');
  await expect(diff(page).locator('.line-note')).toContainText('Kept on Escape');
  await expect(add).toBeFocused();
});

test('Send back sends the typed text and every note as one message', async ({ page }) => {
  await savedNotes(page, [{ path: 'src/greet.go', side: 'old', line: 11, text: '\tprint("hi")', note: 'Keep this.\n\nIt is used.' }]);
  const mock = await openReview(page);
  await addNote(page, '“Use make run to start.”', 'Say which folder.', 'README.md');
  const send = page.locator(composer).locator('button[type="submit"]');
  await expect(send).toHaveText('Send back with 2 notes');
  await expect(page.locator(composer)).toContainText('Keep this.');
  await page.getByPlaceholder('Add a comment').fill('Close, but see my notes.');

  mock.refuseComment = true;
  await send.click();
  await expect.poll(() => mock.bodies.length).toBe(1);
  await expect(send).toBeEnabled();
  await expect(send).toHaveText('Send back with 2 notes');
  await expect(review(page).locator('.line-note')).toHaveCount(2);
  await expect(page.getByPlaceholder('Add a comment')).toHaveValue('Close, but see my notes.');

  mock.refuseComment = false;
  await send.click();
  await expect(send).toHaveText('Comment');
  await expect(page.locator('.line-note')).toHaveCount(0);
  await expect(page.getByPlaceholder('Add a comment')).toHaveValue('');
  const message = 'Close, but see my notes.\n\n' + twoNotes;
  expect(mock.bodies).toEqual([message, message]);
  expect(await page.evaluate(() => JSON.stringify(sessionStorage))).not.toContain('Say which folder');
});

test('notes go without typed text', async ({ page }) => {
  await savedNotes(page, [{ path: 'src/greet.go', line: 14, text: '', note: 'Drop this.' }]);
  const mock = await openReview(page);
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `src/greet.go`, line 14: (empty line)\n  Drop this.']);
});

const preview = async (page: Page, changes: { path: string; preview: string }[]) =>
  openReview(page, { jobs: [result({ changes: changes.map((change) => ({ added: 1, deleted: 1, ...change })) })] });

test('a missing last newline is not counted as a block and takes no note', async ({ page }) => {
  const mock = await preview(page, [{ path: 'a.md', preview: '@@ -1 +1 @@\n-two\n\\ No newline at end of file\n+three\n\\ No newline at end of file\n' }]);
  await expect(diff(page, 'a.md').locator('.line-note-add')).toHaveCount(1);
  await addNote(page, '“three”', 'Count to four.', 'a.md');
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `a.md`, line 1: `three`\n  Count to four.']);
});

test('deleted document blocks take notes by their old number', async ({ page }) => {
  const mock = await preview(page, [{ path: 'old.md', preview: '@@ -1 +0,0 @@\n-two\n' }]);
  await review(page).locator('.changed-files summary').click();
  await addNote(page, 'removed “two”', 'Keep this file.', 'old.md');
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `old.md`, removed line 1: `two`\n  Keep this file.']);
});

test('backticks and Windows line ends do not break the quoted words', async ({ page }) => {
  const mock = await preview(page, [{ path: 'a`b.md', preview: '@@ -1 +1 @@\n-old\r\n+`` x ` y\r\n' }]);
  await diff(page, 'a`b.md').locator('.line-note-add').click();
  await page.locator('.line-note-box textarea').fill('Too many marks.');
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- ``a`b.md``, line 1: ``` `` x ` y ```\n  Too many marks.']);
});

test('notes on the same line of two files stay apart', async ({ page }) => {
  const mock = await preview(page, [{ path: 'a.md', preview: '@@ -1 +1 @@\n-a\n+b\n' }, { path: 'c.md', preview: '@@ -1 +1 @@\n-c\n+d\n' }]);
  await addNote(page, '“b”', 'First file.', 'a.md');
  await addNote(page, '“d”', 'Second file.', 'c.md');
  await expect(diff(page, 'a.md').locator('.line-note')).toContainText('First file.');
  await expect(diff(page, 'c.md').locator('.line-note')).toContainText('Second file.');
  await page.getByRole('button', { name: 'Send back with 2 notes', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `a.md`, line 1: `b`\n  First file.\n- `c.md`, line 1: `d`\n  Second file.']);
});

test('with browser storage blocked, notes still work and are sent', async ({ page }) => {
  await page.addInitScript(() => {
    const refuse = () => { throw new DOMException('Blocked', 'SecurityError'); };
    Storage.prototype.getItem = refuse;
    Storage.prototype.setItem = refuse;
    Storage.prototype.removeItem = refuse;
  });
  const mock = await openReview(page);
  await addNote(page, block, 'Once is enough.');
  await expect(diff(page).locator('.line-note')).toContainText('Once is enough.');
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies.length).toBe(1);
  expect(mock.bodies[0]).toContain('Once is enough.');
  await expect(page.locator('.line-note')).toHaveCount(0);
});

test('a message over the limit says so and is not cut or sent', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, block, 'x'.repeat(3000));
  const box = page.getByPlaceholder('Add a comment');
  await box.fill('y'.repeat(1000));
  const send = page.getByRole('button', { name: 'Send back with 1 note', exact: true });
  await expect(send).toBeDisabled();
  await expect(page.locator(composer).locator('.error')).toHaveText(/^The message is 4,\d{3} characters with your note\. The most is 4,000, so shorten it by \d+ to send it\.$/);
  await expect(review(page).locator('.line-note')).toContainText('x'.repeat(3000));
  await box.fill('y'.repeat(800));
  await expect(send).toBeEnabled();
  await send.click();
  await expect.poll(() => mock.bodies.length).toBe(1);
  expect(mock.bodies[0]).toContain('x'.repeat(3000));
  expect(mock.bodies[0].length).toBeLessThanOrEqual(4000);
});

test('notes survive a closed ticket, another screen and a reload', async ({ page }) => {
  await openReview(page);
  await diff(page).getByRole('button', { name: 'Add a note to “Use make run to start.”', exact: true }).click();
  // The box is still open: what is typed is already kept.
  await page.getByLabel('Note on “Use make run to start.”', { exact: true }).fill('Say good morning');
  const kept = diff(page).locator('.line-note', { hasText: 'Say good morning' });
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(review(page)).toHaveCount(0);
  await page.evaluate(() => { window.location.hash = '#goals'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Goals', exact: true })).toBeVisible();
  await showReview(page);
  await expect(kept).toBeVisible();
  await page.reload();
  await expect(kept).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send back with 1 note', exact: true })).toBeEnabled();
});

test('a newer run keeps old notes beside Send back, not on its own lines', async ({ page }) => {
  await savedNotes(page, [{ path: 'src/greet.go', line: 12, text: '\tprint("again")', note: 'Once is enough.' }]);
  const mock = await openReview(page);
  await addNote(page, '“Use make run to start.”', 'Say which folder.', 'README.md');
  mock.jobs = [earlier, result({ id: 'run-2' })];
  await page.reload();
  await expect(diff(page).first()).toContainText('Use make run');
  await expect(page.locator('.changed-files .line-note')).toHaveCount(0);
  const old = page.getByRole('group', { name: 'Unsent notes on an earlier result' });
  await expect(old).toContainText('src/greet.go, line 12');
  await expect(old).toContainText('print("again")');
  await expect(old).toContainText('Once is enough.');
  // They can still be changed, removed and sent.
  await old.getByRole('button', { name: 'Remove the note on line 1', exact: true }).click();
  await old.getByRole('button', { name: 'Edit the note on line 12', exact: true }).click();
  const box = page.getByLabel('Note on line 12', { exact: true });
  await box.fill('');
  await box.fill('One line is enough.');
  await old.getByRole('button', { name: 'Done', exact: true }).click();
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `src/greet.go`, line 12 of an earlier result: `\tprint("again")`\n  One line is enough.']);
  await expect(old).toHaveCount(0);
});

test('while the agent works, notes wait and do not go with a comment', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, block, 'Once is enough.');
  mock.thread = { ...mock.thread, status: 'in_progress' };
  mock.jobs = [earlier, result({ id: 'run-2', status: 'running', changes: undefined, pull_request: undefined, verification: undefined, reply: undefined })];
  await page.reload();
  await expect(page.locator(composer)).toContainText('1 note is not sent. You can send it when you can send the result back.');
  await page.getByPlaceholder('Add a comment').fill('Thanks.');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Thanks.']);
  await expect(page.getByRole('group', { name: 'Unsent notes on an earlier result' })).toContainText('Once is enough.');
});

test('signing out clears unsent notes', async ({ page }) => {
  await openReview(page);
  await addNote(page, block, 'Private words');
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await page.locator('.account-trigger').click();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  expect(await page.evaluate(() => JSON.stringify(sessionStorage))).not.toContain('Private words');
});

for (const ownerMine of [false, true]) {
  test(`${ownerMine ? 'an owner who did not ask' : 'an onlooker'} sees the change without note controls`, async ({ page }) => {
    await openReview(page, { readOnly: true, thread: { owner: 'alice', owner_name: 'Alice', owner_mine: ownerMine } });
    await expect(diff(page)).toBeVisible();
    await expect(page.locator('.line-note-add, .tap-hint')).toHaveCount(0);
    await diff(page).locator('.document-block').first().click();
    await expect(page.locator('.line-note-box')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Send back/ })).toHaveCount(0);
  });
}

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a tap on a paragraph opens the note box', async ({ page }) => {
    await openReview(page);
    const row = diff(page).locator('.document-block');
    await row.tap();
    const box = page.getByLabel('Note on “Use make run to start.”', { exact: true });
    await expect(box).toBeFocused();
    await box.fill('Once is enough.');
    for (const button of [page.getByRole('button', { name: 'Done', exact: true }), page.getByRole('button', { name: 'Remove note', exact: true })]) {
      const size = (await button.boundingBox())!;
      expect(Math.min(size.width, size.height)).toBeGreaterThanOrEqual(44);
    }
    await page.getByRole('button', { name: 'Done', exact: true }).tap();
    await expect(diff(page).locator('.line-note')).toContainText('Once is enough.');
    await expect(page.locator(`[data-current-thread="${requestID}"]`)).toBeAttached();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  });
});
