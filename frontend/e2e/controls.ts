import type { Locator, Page } from '@playwright/test';

export async function openAccount(page: Page) {
  const trigger = page.getByRole('button', { name: 'Your account', exact: true });
  if (await trigger.getAttribute('aria-expanded') !== 'true') await trigger.click();
}

// refuseBoardEvents closes the board's event stream, so the board keeps its 5-second timed refresh. The real stream
// knows nothing about the lists a spec makes up, and an open stream never lets the network go idle.
export async function refuseBoardEvents(page: Page) {
  await page.route('**/ui/api/v1/threads/events', (route) => route.fulfill({ status: 404 }));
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
