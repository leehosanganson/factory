import { expect } from '@playwright/test';
import { review, Then, When } from './shared.js';

When('I pick the asset {string}', async ({ page }, title: string) => {
  await page.getByRole('option', { name: title }).click();
});

Then('the note links to the ticket {string}', async ({ page }, title: string) => {
  await page.keyboard.press('Enter');
  await expect.poll(() => page.evaluate(() => window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);
  await page.getByRole('textbox', { name: 'Page text' }).getByRole('link', { name: title }).click();
  await expect(review(page).getByRole('heading', { name: title })).toBeVisible();
});

Then('the ticket lists the note {string}', async ({ page }, title: string) => {
  await expect(review(page).getByRole('region', { name: 'Linked from' }).getByRole('link', { name: new RegExp(title) })).toBeVisible();
});

Then('I can follow Linked from back to {string}', async ({ page }, title: string) => {
  const source = review(page).getByRole('region', { name: 'Linked from' }).getByRole('link', { name: new RegExp(title) });
  await expect(source).toHaveAttribute('href', /^#notebook\//);
  const address = new URL((await source.getAttribute('href'))!, page.url());
  await source.click();
  await expect(review(page)).not.toBeVisible();
  await expect(page).toHaveURL(address.href);
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
});

Then('the reply opens the note {string}', async ({ page }, title: string) => {
  await review(page).locator('.task-reply').getByRole('link', { name: title }).click({ timeout: 45_000 });
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
});

When('I start a comment with that ID', async ({ page, paper }) => {
  await review(page).getByRole('textbox', { name: 'Add a comment' }).fill('See @' + paper.id);
});

When('I post the comment', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Comment', exact: true }).click();
});

Then('the comment links to the decision {string}', async ({ page }, title: string) => {
  await review(page).locator('a.asset-chip').filter({ hasText: title }).click();
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Type: Decision' })).toBeVisible();
});
