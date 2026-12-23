import { expect, type Page } from '@playwright/test';

export async function visitPage(page: Page, name: string) {
  if (await page.evaluate(() => matchMedia('(width < 941px)').matches)) {
    await page.getByRole('button', { name: 'More', exact: true }).click();
  }
  await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name, exact: true }).click();
}

export async function visitSettings(page: Page, section: 'ai-model' | 'code' | 'code/link' | 'code/folder' | 'code/github' | 'teammates' | 'checks' | 'issues' | 'notifications') {
  await visitPage(page, 'Settings');
  if (section.startsWith('code/')) await page.locator('.settings-list a[href="#settings/code"]').click();
  await page.locator(`.settings-list a[href="#settings/${section}"]`).click();
}

// visitNotifications opens Settings › Notifications the way every role can: the bell on the Inbox.
export async function visitNotifications(page: Page, expand = true) {
  await visitPage(page, 'Inbox');
  await page.locator('[data-page="inbox"]').getByRole('link', { name: 'Notification settings', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Notifications', exact: true })).toBeVisible();
  if (expand) await expandNotifications(page);
}

export async function expandNotifications(page: Page) {
  const details = page.locator('.notify-row').getByRole('button', { name: 'Details' });
  await expect(details).toHaveCount(2);
  await details.first().click();
  await details.last().click();
}

// openBoardFilters shows the Requests board's filter and sort fields, which sit behind the Filter button in the page tools.
export async function openBoardFilters(page: Page) {
  const button = page.locator('.page-actions .filter-button');
  if (await button.getAttribute('aria-expanded') !== 'true') await button.click();
}
