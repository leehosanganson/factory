import type { Page } from '@playwright/test';

export async function visitPage(page: Page, name: string) {
  if (await page.evaluate(() => matchMedia('(width < 941px)').matches)) {
    await page.getByRole('button', { name: 'Menu', exact: true }).click();
  }
  await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name, exact: true }).click();
}
