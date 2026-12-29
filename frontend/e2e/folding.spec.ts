import { expect, test, type Page } from './fixture.js';
import { awkwardReview, expectNothingBroken, longTitle } from './awkward-samples.js';
import { openReview, requestID } from './review-mock.js';
import { project } from './projects-mock.js';

// Case                                     | Check
// Phone, upright, sideways, desktop, turn   | crowded ticket, both themes
// Many long projects, labels, Inbox count   | crowded ticket, both themes
// Focus and draft inside, one criterion     | pop-up editor
// Empty, older response, no edit permission | reader
// Reduced motion, focused comment, reload   | crowded ticket
// Failed storage, restart, two browsers     | blocked storage and unit/folding.test.ts
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
async function fullPage(page: Page) {
  await page.evaluate(hash => { location.hash = hash; }, `#request/${requestID}/page`);
  await expect(page.locator('.request-top')).toBeVisible();
  await expect(page.locator('.ticket-facts')).toBeVisible();
}

for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) test.describe(`${width}`, () => {
  test.use({ viewport: { width, height }, hasTouch: width < 1200, reducedMotion: 'reduce' });
  test('crowded ticket', async ({ page }) => {
    const projects = Array.from({ length: 40 }, (_, i) => project(`p${i}`, `${i} ${longTitle}`));
    await page.route('**/ui/api/v1/project-groups', route => route.fulfill({ json: { projects, editable: true } }));
    await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: [{ id: 1, thread_id: 'other', status: 'comment', title: 'Market', created_at: '2026-12-21T10:00:00Z' }] } }));
    const full = awkwardReview();
    await openReview(page, { ...full, thread: { ...full.thread, position: 1 } });
    await fullPage(page);
    await expect(page.getByText('Looks good on my phone.')).toBeVisible();
    async function pictures(state: string) {
      if (!process.env.FOLD_PICTURES) return;
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
        await page.screenshot({ path: `${process.env.FOLD_PICTURES}-${state}-${width}-${colorScheme}.png` });
      }
    }
    await pictures('open');
    const left = button(page, 'Fold sidebar'), right = button(page, 'Fold ticket column');
    if (width < 941) {
      await expect(left).toBeHidden();
      await expect(right).toBeHidden();
      await page.setViewportSize({ width: 1180, height: 820 });
      await expect(right).toBeVisible();
      return;
    }
    await expect(left).toBeVisible();
    const press = (target: typeof left) => width < 1200 ? target.tap() : target.click();
    const start = await left.boundingBox();
    if (width < 1200) expect(Math.min(start!.width, start!.height)).toBeGreaterThanOrEqual(44);
    await press(left);
    const openLeft = button(page, 'Open sidebar');
    await expect(openLeft).toBeVisible();
    expect(await openLeft.boundingBox()).toEqual(start);
    await expect(page.locator('.sidebar')).toHaveCSS('width', '52px');
    await pictures('strip');
    const inbox = page.getByRole('link', { name: 'Inbox', exact: true });
    await expect(inbox).toHaveAccessibleDescription('1 unread');
    await expect(inbox.locator('.count-badge')).toBeInViewport();
    await inbox.hover();
    await expect(inbox.getByRole('tooltip')).toContainText('Inbox');
    await page.locator('.project-nav-list a').last().focus();
    await expect(page.locator('.project-nav-list a').last()).toBeInViewport();
    await expect(button(page, 'Your account')).toBeInViewport();
    const comment = page.locator('#thread-comment');
    await comment.fill('Keep this');
    const position = await right.boundingBox();
    await press(right);
    const openRight = button(page, 'Open ticket column');
    await expect(openRight).toBeVisible();
    expect(await openRight.boundingBox()).toEqual(position);
    await expect(comment).toBeFocused();
    await expect(comment).toHaveValue('Keep this');
    await expect(page.locator('.ticket-body')).toHaveCSS('width', '736px');
    await expect(page.locator('.ticket-facts')).toBeVisible();
    await expect(page.locator('.success-criteria')).toBeHidden();
    await expectNothingBroken(page, '.thread-result');
    await pictures('both');
    await page.reload();
    await expect(openLeft).toBeVisible();
    await expect(openRight).toBeVisible();
    await page.setViewportSize({ width: 820, height: 1180 });
    await expect(openRight).toBeHidden();
    await expect(page.locator('.success-criteria')).toBeVisible();
    await page.setViewportSize({ width, height });
    await expect(openRight).toBeVisible();
    await button(page, 'Success criteria 10 of 30').click();
    await expect(page.locator('.success-criteria')).toBeInViewport();
    await openLeft.press('Enter');
    await expect(left).toBeFocused();
  });
});

test.describe('wide', () => {
  test.use({ viewport: { width: 1440, height: 900 } });
  test('pop-up editor survives folding and the decision stays', async ({ page }) => {
    await openReview(page, { criteria: [{ id: 'a', text: 'First', checked: true, revision: 1 }] });
    await button(page, 'Add criterion').click();
    const field = page.getByRole('textbox', { name: 'Criterion' });
    await field.fill('Second');
    await button(page, 'Fold ticket column').click();
    await expect(button(page, 'Open ticket column')).toBeFocused();
    await expect(button(page, 'Approve')).toBeInViewport();
    await button(page, 'Success criteria 1 of 1').click();
    await expect(field).toHaveValue('Second');
  });
  test('folding while reading keeps the same message in place with motion on', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await openReview(page, awkwardReview());
    await fullPage(page);
    const message = page.getByText('Looks good on my phone.');
    await message.evaluate(node => window.scrollBy(0, node.getBoundingClientRect().top - 70));
    const top = (await message.boundingBox())!.y;
    for (const name of ['Fold sidebar', 'Fold ticket column', 'Open ticket column', 'Open sidebar']) {
      await button(page, name).click();
      await page.locator('.ticket-talk').evaluate(async node => {
        await Promise.allSettled(node.getAnimations().map(animation => animation.finished));
      });
      expect(Math.abs((await message.boundingBox())!.y - top), name).toBeLessThan(2);
    }
  });
  test('reader with no criteria or dates', async ({ page }) => {
    await openReview(page, { readOnly: true });
    await button(page, 'Fold ticket column').press('Enter');
    await expect(page.locator('.ticket-state')).toBeVisible();
    await expect(button(page, 'Add ticket fields')).toBeHidden();
    await expect(page.locator('.criteria-open')).toBeHidden();
  });
  test('blocked storage still works from pop-up to full page', async ({ page }) => {
    await page.addInitScript(() => Object.defineProperty(window, 'localStorage', { get() { throw Error('Denied'); } }));
    await openReview(page);
    await button(page, 'Fold ticket column').click();
    await fullPage(page);
    await expect(button(page, 'Open ticket column')).toBeVisible();
    await button(page, 'Fold sidebar').click();
    await expect(button(page, 'Open sidebar')).toBeVisible();
    await page.reload();
    await expect(button(page, 'Fold sidebar')).toBeVisible();
    await expect(button(page, 'Fold ticket column')).toBeVisible();
  });
});
