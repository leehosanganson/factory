import type { Page } from '@playwright/test';

export async function visitPage(page: Page, name: string) {
  if (await page.evaluate(() => matchMedia('(width < 941px)').matches)) {
    await page.getByRole('button', { name: 'Menu', exact: true }).click();
  }
  await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name, exact: true }).click();
}

export async function visitSettings(page: Page, section: 'ai-model' | 'code' | 'teammates' | 'checks' | 'issues') {
  await visitPage(page, 'Settings');
  await page.locator(`.settings-list a[href="#settings/${section}"]`).click();
}

// openBoardFilters shows the Requests board's filter and sort fields, which sit behind the Filter button in the page tools.
export async function openBoardFilters(page: Page) {
  const button = page.locator('.page-actions .filter-button');
  if (await button.getAttribute('aria-expanded') !== 'true') await button.click();
}
