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
