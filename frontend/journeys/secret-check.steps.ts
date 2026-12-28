import { expect } from '@playwright/test';
import { review, Then, When } from './shared.js';

Then('Factory stops the work and names the file and line of the sample secret', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket).toContainText('Possible secret. Work not sent.');
  const finding = ticket.getByRole('list', { name: 'Possible secrets' }).getByRole('listitem');
  await expect(finding).toContainText('GitHub token');
  await expect(finding).toContainText('settings.txt, line 2');
});

When('I confirm sending the sample to GitLab', async ({ page }) => {
  await page.getByRole('dialog', { name: 'Send to GitLab anyway?' }).getByRole('button', { name: 'Send anyway' }).click();
});

Then('GitLab refuses the first attempt', async ({ page }) => {
  await expect(review(page).getByText('GitLab refused it', { exact: true })).toBeVisible();
});
