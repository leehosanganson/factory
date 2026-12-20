import type { Page } from '@playwright/test';

export async function openAccount(page: Page) {
  const trigger = page.getByRole('button', { name: 'Your account', exact: true });
  if (await trigger.getAttribute('aria-expanded') !== 'true') await trigger.click();
}

export async function chooseProject(page: Page, project: string) {
  await page.getByRole('button', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: project, exact: true }).click();
}
