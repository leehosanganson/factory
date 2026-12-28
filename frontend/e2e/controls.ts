import type { Locator, Page } from '@playwright/test';

export function minimumButtonSize(page: Page) {
  return page.evaluate(() => window.innerWidth < 941 || matchMedia('(any-pointer: coarse)').matches ? 44 : 30);
}

export async function openAccount(page: Page) {
  const trigger = page.getByRole('button', { name: 'Your account', exact: true });
  if (await trigger.getAttribute('aria-expanded') !== 'true') await trigger.click();
}

export async function chooseProject(page: Page, project: string) {
  await page.getByRole('button', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: project, exact: true }).click();
}

// Keep assertions about submitted values on the backing form field.
export function nativeField(trigger: Locator) {
  return trigger.locator('..').locator('select');
}

export async function chooseOption(trigger: Locator, choice: string | { label: string }) {
  const label = typeof choice === 'string'
    ? await nativeField(trigger).evaluate((field: HTMLSelectElement, value) =>
      Array.from(field.options).find(option => option.value === value || option.label === value)?.label, choice)
    : choice.label;
  if (label === undefined) throw new Error('Missing option: ' + choice);
  await trigger.click();
  await trigger.page().getByRole('option', { name: label, exact: true }).click();
}
