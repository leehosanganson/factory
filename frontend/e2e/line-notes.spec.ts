import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import { addNote, diff, greetPreview, openReview, requestID, result, review, showReview } from './review-mock.js';

const composer = '.comment-composer';
const newerPreview = greetPreview.replace('again', 'later');
// The server marks only the newest approvable run, so a replaced run has nothing to approve.
const earlier = result({ pull_request: undefined });
const twoNotes = [
  'Notes on lines of the change:', '',
  '- `README.md`, line 1: ``Use `make run` to start.``', '  Say which folder.',
  '- `src/greet.go`, removed line 11: `\tprint("hi")`', '  Keep this.', '', '  It is used.',
].join('\n');

test('notes sit under their line, by the right file\'s number, and can be changed and removed', async ({ page }) => {
  await openReview(page);
  const greet = diff(page);
  // Unchanged and added lines count in the new file, removed ones in the old file; headers take no note.
  await expect(greet.locator('.line-note-add')).toHaveCount(6);
  for (const line of ['line 10', 'removed line 11', 'line 11', 'line 12', 'line 13', 'line 14']) {
    await expect(greet.getByRole('button', { name: 'Add a note to ' + line, exact: true })).toBeAttached();
  }
  await expect(greet.locator('.diff-hunk .line-note-add')).toHaveCount(0);

  const added = greet.locator('.diff-line', { hasText: 'again' });
  const add = added.getByRole('button');
  await expect(add).toHaveCSS('opacity', '0');
  await added.hover();
  await expect(add).toHaveCSS('opacity', '1');
  await addNote(page, 'line 12', 'Once is enough.');
  await expect(added.locator('+ .line-note')).toContainText('Once is enough.');

  await greet.getByRole('button', { name: 'Edit the note on line 12', exact: true }).last().click();
  const box = page.getByLabel('Note on line 12', { exact: true });
  await expect(box).toBeFocused();
  await expect(box).toHaveValue('Once is enough.');
  await box.fill('Say it once.');
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(greet.locator('.line-note')).toHaveText(/^Say it once\./);
  expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);

  await greet.getByRole('button', { name: 'Remove the note on line 12', exact: true }).click();
  await expect(greet.locator('.line-note')).toHaveCount(0);
  await expect(review(page).getByRole('button', { name: 'Send back', exact: true })).toBeDisabled();
});

test('one Tab stop for each file, arrow keys for its lines, and Escape closes only the box', async ({ page }) => {
  await openReview(page);
  const greet = diff(page);
  await expect(greet.locator('.line-note-add[tabindex="0"]')).toHaveCount(1);
  await greet.locator('xpath=preceding-sibling::summary').focus();
  await page.keyboard.press('Tab');
  await expect(greet.getByRole('button', { name: 'Add a note to line 10', exact: true })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(greet.getByRole('button', { name: 'Add a note to removed line 11', exact: true })).toBeFocused();
  await page.keyboard.press('End');
  await expect(greet.getByRole('button', { name: 'Add a note to line 14', exact: true })).toBeFocused();
  await page.keyboard.press('Home');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Note on line 11', { exact: true })).toBeFocused();
  await page.keyboard.type('Kept on Escape');
  await page.keyboard.press('Escape');
  await expect(page.getByLabel('Note on line 11', { exact: true })).toHaveCount(0);
  await expect(greet.locator('.line-note')).toContainText('Kept on Escape');
  await expect(greet.getByRole('button', { name: 'Edit the note on line 11', exact: true }).first()).toBeFocused();
  // The next Tab after the line's own controls leaves this file.
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  expect(await greet.evaluate((element) => element.contains(document.activeElement))).toBe(false);
});

test('Send back sends the typed text and every note as one message', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, 'removed line 11', 'Keep this.\n\nIt is used.');
  await addNote(page, 'line 1', 'Say which folder.', 'README.md');
  const send = page.locator(composer).locator('button[type="submit"]');
  await expect(send).toHaveText('Send back with 2 notes');
  await expect(page.locator(composer)).toContainText('2 notes on lines go with it.');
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
  const mock = await openReview(page);
  await addNote(page, 'line 14', 'Drop this.');
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `src/greet.go`, line 14: (empty line)\n  Drop this.']);
});

test('a message over the limit says so and is not cut or sent', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, 'line 12', 'x'.repeat(3000));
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
  await diff(page).getByRole('button', { name: 'Add a note to line 11', exact: true }).click();
  // The box is still open: what is typed is already kept.
  await page.getByLabel('Note on line 11', { exact: true }).fill('Say good morning');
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
  const mock = await openReview(page);
  await addNote(page, 'line 12', 'Once is enough.');
  await addNote(page, 'line 1', 'Say which folder.', 'README.md');
  mock.jobs = [earlier, result({ id: 'run-2', changes: [{ path: 'src/greet.go', added: 2, deleted: 1, preview: newerPreview }] })];
  await page.reload();
  await expect(diff(page).first()).toContainText('later');
  await expect(page.locator('.diff-preview .line-note')).toHaveCount(0);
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
  await addNote(page, 'line 12', 'Once is enough.');
  mock.thread = { ...mock.thread, status: 'in_progress' };
  mock.jobs = [earlier, result({ id: 'run-2', status: 'running', changes: undefined, pull_request: undefined, verification: undefined, reply: undefined })];
  await page.reload();
  await expect(page.locator(composer)).toContainText('1 note on a line is not sent. You can send it when you can send the result back.');
  await page.getByPlaceholder('Add a comment').fill('Thanks.');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Thanks.']);
  await expect(page.getByRole('group', { name: 'Unsent notes on an earlier result' })).toContainText('Once is enough.');
});

test('signing out clears unsent notes', async ({ page }) => {
  await openReview(page);
  await addNote(page, 'line 12', 'Private words');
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
    await diff(page).locator('.diff-line').first().click();
    await expect(page.locator('.line-note-box')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Send back/ })).toHaveCount(0);
  });
}

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a tap on a line opens the note box', async ({ page }) => {
    await openReview(page);
    await expect(page.getByText('Tap a line to add a note.', { exact: true })).toBeVisible();
    await diff(page).locator('.diff-line', { hasText: 'again' }).tap();
    const box = page.getByLabel('Note on line 12', { exact: true });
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
