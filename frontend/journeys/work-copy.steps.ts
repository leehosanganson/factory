import { expect, type Page } from '@playwright/test';
import { closeTicket, review, Then } from './shared.js';

Then('the ticket says no files were changed', async ({ page }) => {
  await expect(review(page).getByText('No files were changed.', { exact: true })).toBeVisible();
  await expect(review(page).getByRole('link', { name: /Merge request|Pull request|Download the changed files/ })).toHaveCount(0);
});

async function download(page: Page) {
  const ready = page.waitForEvent('download');
  await review(page).getByRole('link', { name: 'Download the changed files (.zip)' }).click();
  const file = await ready;
  expect(await file.failure()).toBeNull();
  return file.path();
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

Then('I can restore the same files after losing the workspace', async ({ page, factory }) => {
  const expected = factory.loseWorkspaces();
  const restored = factory.restoreBundle(await download(page));
  expect(expected).toContain(restored);
});
