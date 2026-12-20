import { expect, test } from './fixture.js';
import { chooseProject } from './controls.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { mockAISetup } from './ai-setup-mocks.js';

// A first run whose AI model setup is not finished. A draft's Send is disabled, and the operator finishes setup under
// the drafts without leaving the page, then sends the same draft. A submitter reads a sentence and sees no settings form.
async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function signIn(page: Page, token: string, url: string) {
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

async function addDraft(page: Page, task: string) {
  await page.getByRole('button', { name: 'New request' }).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Task', { exact: true }).fill(task);
  await expect(page.getByLabel('Task', { exact: true })).toHaveAccessibleDescription('Never paste passwords or API keys.');
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
}

const draft = (page: Page, task: string) => page.locator('.draft-ticket').filter({ hasText: task });

test('an operator finishes AI model setup under the draft, then sends it with the draft intact', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page);
  await signIn(page, token, url);
  await addDraft(page, 'Tidy the footer links');

  const send = draft(page, 'Tidy the footer links').getByRole('button', { name: 'Send', exact: true });
  await expect(send).toBeDisabled();
  await expect(draft(page, 'Tidy the footer links').getByText('AI model setup is not finished, so this request cannot be sent yet.')).toBeVisible();

  await page.getByRole('button', { name: 'Finish AI model setup here', exact: true }).click();
  const settings = page.getByRole('region', { name: 'AI model settings', exact: true });
  await expect(settings.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
  await expect(page.locator('.draft-task', { hasText: 'Tidy the footer links' })).toBeVisible();

  await settings.getByRole('button', { name: 'Use this model' }).click();
  await expect(send).toBeEnabled({ timeout: 15000 });
  await expect(page.locator('.draft-task', { hasText: 'Tidy the footer links' })).toBeVisible();
  const admitted = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/ui/api/v1/threads'));
  await send.click();
  expect((await admitted).postDataJSON()).toMatchObject({ task: 'Tidy the footer links', repository: 'fixture' });
  await expect(page.locator('.draft-task', { hasText: 'Tidy the footer links' })).toHaveCount(0);
});

test('a submitter reads that the operator must finish setup, with no settings form', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await mockAISetup(page);
  await signIn(page, submitterToken, url);
  await addDraft(page, 'Check the contact page');

  await expect(draft(page, 'Check the contact page').getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
  await expect(page.getByText('Your operator needs to finish AI model setup before requests can be sent. Your drafts stay as they are until then.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Finish AI model setup here', exact: true })).toHaveCount(0);
  await expect(page.getByLabel('AI service name', { exact: true })).toHaveCount(0);
});

test('a submitter whose draft was blocked can send it once the operator finishes setup, without reloading', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const setup = await mockAISetup(page);
  await signIn(page, submitterToken, url);
  await addDraft(page, 'Confirm the opening hours');
  const send = draft(page, 'Confirm the opening hours').getByRole('button', { name: 'Send', exact: true });
  await expect(send).toBeDisabled();

  setup.makeReady();
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(send).toBeEnabled({ timeout: 15000 });
  await expect(page.getByText('Your operator needs to finish AI model setup before requests can be sent.')).toHaveCount(0);
  await expect(page.locator('.draft-task', { hasText: 'Confirm the opening hours' })).toBeVisible();
});

test('when AI model setup is already done, the draft sends with no setup panel', async ({ page }) => {
  const { url, token } = await fixture();
  await mockAISetup(page, { ready: true });
  await signIn(page, token, url);
  await addDraft(page, 'Update the opening hours');

  await expect(draft(page, 'Update the opening hours').getByRole('button', { name: 'Send', exact: true })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Finish AI model setup here', exact: true })).toHaveCount(0);
  await expect(page.getByText('AI model setup is not finished')).toHaveCount(0);
});
