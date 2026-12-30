import { expect, test } from './fixture.js';
import { awkwardReview, awkwardRows, expectNothingBroken } from './awkward-samples.js';
import { openReview, review } from './review-mock.js';
import { card, mockTickets, signIn } from './tickets-mock.js';

// SHOTS=<folder> saves the pictures for a visual review.
const shots = process.env.SHOTS;
const sizes = [['phone', 390, 844], ['iPad upright', 820, 1180], ['iPad sideways', 1180, 820], ['computer', 1440, 900]] as const;

for (const [name, width, height] of sizes) test.describe(name, () => {
  test.use({ viewport: { width, height }, ...(width < 1200 ? { hasTouch: true } : {}) });
  for (const colorScheme of ['light', 'dark'] as const) {
    test(`the Board holds awkward tickets, ${colorScheme}`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      await mockTickets(page, awkwardRows());
      await signIn(page, info);
      await expect(card(page, 'plain')).toBeVisible();
      await expect(card(page, 'work').locator('.live-step')).toHaveText(/^Running a command for \d+ days$/);
      await expectNothingBroken(page, '.ticket-lane');
      if (shots) await page.screenshot({ path: `${shots}/board-${width}-${colorScheme}.png` });
    });
    test(`a ticket holds a long, awkward history, ${colorScheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      await openReview(page, awkwardReview(true));
      await expect(review(page).getByText('Looks good on my phone.')).toBeVisible();
      await expectNothingBroken(page, '.thread-result');
      if (shots) {
        await page.setViewportSize({ width, height: 2300 });
        await review(page).getByRole('region', { name: 'Changed' }).evaluate(el => el.scrollIntoView({ block: 'center' }));
        await page.screenshot({ path: `${shots}/ticket-${width}-${colorScheme}.png` });
      }
    });
  }
});
