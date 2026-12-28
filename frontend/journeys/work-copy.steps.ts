import { expect, type Page } from '@playwright/test';
import { closeTicket, review, Then } from './shared.js';

async function download(page: Page) {
  const ready = page.waitForEvent('download');
  await review(page).getByRole('link', { name: 'Download the changed files (.zip)' }).click();
  expect(await (await ready).failure()).toBeNull();
}

Then('I can download the work from the failed run', async ({ page }) => {
  await expect(review(page)).toContainText('Unfinished');
  await download(page);
  await closeTicket(page);
});

Then('I can download the work that GitLab refused', async ({ page }) => {
  await expect(review(page)).toContainText('GitLab refused it');
  await download(page);
});

Then('I see that GitLab refused the same work twice', async ({ page }) => {
  await expect(review(page)).toContainText('GitLab refused it twice');
});
