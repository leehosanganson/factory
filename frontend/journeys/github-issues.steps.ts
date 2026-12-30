import { expect, type Page } from '@playwright/test';
import { Given, Then, When } from './shared.js';

// Only the GitHub boundary is a fixture. Create idle tickets on the journey's Controller.
async function issues(page: Page, refused: boolean) {
  const reports = ['Keep filters after reload', 'Show totals in exports', 'Sort dates newest first'].map((title, index) => ({
    id: 100 - index, number: 42 - index, repository: 'octo/local', title, state: 'open', body: 'A report to read.',
  }));
  if (refused) {
    const status = { available: true, connected: true, projects: [] };
    await page.context().route('**/ui/api/v1/github', route => route.fulfill({ json: status }));
    await page.context().route('**/ui/api/v1/github/token', route => {
      expect(route.request().method()).toBe('POST');
      refused = false;
      return route.fulfill({ json: status });
    });
  }
  await page.route('**/projects/*/github-issues*', async route => {
    if (refused && route.request().method() === 'POST') return route.fulfill({ status: 502, json: { error: { code: 'github_token_refused', message: 'GitHub refused the token.' } } });
    if (route.request().method() === 'GET') return route.fulfill({ json: { issues: reports, repository: 'octo/local', has_more: false } });
    const issue = reports.find(item => item.number === route.request().postDataJSON().number)!;
    const response = await route.fetch({ url: new URL('/ui/api/v1/threads', route.request().url()).href,
      headers: { ...route.request().headers(), 'Idempotency-Key': `journey-${issue.number}` },
      postData: { repository: 'local', task: issue.title, start: false, backlog: true } });
    expect(response.ok()).toBeTruthy();
    await route.fulfill({ json: { ticket: (await response.json()).thread.id } });
  });
}
Given('a project with open GitHub issues', ({ page }) => issues(page, false));
Given('a project whose GitHub token is refused', ({ page }) => issues(page, true));
When('I open GitHub issues from Backlog', async ({ page }) => {
  await page.getByRole('button', { name: 'Backlog 0' }).click();
  await page.getByRole('button', { name: 'Bring from GitHub' }).click();
});
When('I read the first issue and select two issues', async ({ page }) => {
  await page.getByRole('button', { name: 'Keep filters after reload' }).click();
  await expect(page.getByText('A report to read.')).toBeVisible();
  await expect(page.getByText('0 selected')).toBeVisible();
  await page.getByLabel('Select #42').check();
  await page.getByLabel('Select #41').check();
  await expect(page.locator('.github-picker footer').getByText('2 selected')).toBeVisible();
});
When('I add the selected issues to Backlog', async ({ page }) => {
  await page.getByRole('dialog', { name: 'GitHub issues' }).getByRole('button', { name: 'Add to Backlog' }).click();
});
Then('both GitHub tickets are unassigned in Backlog', async ({ page }) => {
  await expect(page.getByRole('dialog', { name: 'GitHub issues' })).toHaveCount(0);
  const list = page.locator('[data-lane="backlog"] .ticket-stack');
  await expect(list.getByText('Keep filters after reload')).toBeVisible();
  await expect(list.getByText('Show totals in exports')).toBeVisible();
  await expect(list.getByText('Sort dates newest first')).toHaveCount(0);
  await expect(list.getByRole('button', { name: /Assignee: No one/ })).toHaveCount(2);
});
When('I replace the refused token and retry', async ({ page }) => {
  const opened = page.context().waitForEvent('page');
  await page.getByRole('button', { name: 'Replace token' }).click();
  const settings = await opened;
  const field = settings.getByLabel('GitHub token', { exact: true });
  await expect(field).toBeVisible();
  if (process.env.FACTORY_ISSUE_PICTURES) await settings.screenshot({ path: `../bin/pictures/replace${settings.viewportSize()?.width}.png`, animations: 'disabled' });
  await field.fill('journey-placeholder');
  await settings.getByRole('button', { name: 'Connect', exact: true }).click();
  await expect(settings.getByText(/Connected to GitHub. Next/)).toBeVisible();
  await settings.close();
  const picker = page.getByRole('dialog', { name: 'GitHub issues' });
  await picker.getByText('Try again').click();
  await expect(picker.locator('footer').getByText('2 selected')).toBeVisible();
  await expect(picker.getByLabel('Select #42')).toBeChecked();
  await expect(picker.getByLabel('Select #41')).toBeChecked();
  await picker.getByRole('button', { name: 'Add to Backlog' }).click();
});
Then('I see the refused token and can replace it', async ({ page }) => {
  await expect(page.locator('.github-picker [data-message="error"]')).toHaveText('GitHub refused the token.');
  await expect(page.getByRole('button', { name: 'Replace token' })).toBeVisible();
  await expect(page.getByText('No open issues')).toHaveCount(0);
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: `../bin/pictures/refusal${page.viewportSize()?.width}.png`, animations: 'disabled' });
});
