import { expect, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { mockAISetup } from './ai-setup-mocks.js';
import { visitPage } from './navigation.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function openOverview(page: Page) {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await mockAISetup(page, { ready: true, repositories: ['website'] });
  const projects = ['website', 'docs'].map(alias => ({ alias, repository: `octo/${alias}`, base_branch: 'main' }));
  const teammates = ['Jo Park', 'Riley Chen'].map((name, i) => ({ name, username: name.split(' ')[0].toLowerCase(), principal_id: `mate-${i}`, enabled: true }));
  const data = {
    harness: { settings: { revision: 1, validation: 1, provider: 'anthropic', model: 'sonnet', status: 'passed', confirmed: true }, worker_online: true, execution_ready: true, worker_models: [] },
    github: { available: true, connected: true, login: 'octo-operator', projects },
    teammates: { teammates },
    invites: { invites: [{ id: 'pending', name: 'Sam Ortiz', expires_at: new Date(Date.now() + 86400000).toISOString() }] },
    intake: { sources: [{ ...projects[0], label: 'factory', enabled: true, last_error: '' }] },
    'projects/website/checks': { preset: 'automatic' },
  };
  for (const [path, json] of Object.entries(data)) await page.route(`**/ui/api/v1/${path}`, route => route.fulfill({ json }));
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await visitPage(page, 'Settings');
  await expect(page.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
  await expect(page.locator('#setup-checklist')).toHaveCount(0);
  await expect(page.locator('.settings-list span')).toHaveText([
    'Ready · Anthropic / sonnet', 'Connected as octo-operator · 2 repositories', '2 active · 1 invite pending', '1 project · Automatic', 'On for 1 project', 'Browser and phone alerts',
  ]);
}

test('Settings shows current status and opens just the chosen section', async ({ page }) => {
  await openOverview(page);
  for (const [section, name, heading] of [
    ['ai-model', 'AI model', 'AI model settings'], ['code', 'Code', 'GitHub connection'], ['teammates', 'Teammates', 'Teammate accounts'],
    ['checks', 'Project checks', 'How Factory checks projects'], ['issues', 'Issue intake', 'Start work from GitHub issues'],
  ]) {
    await page.locator(`a[href="#settings/${section}"]`).click();
    await expect(page).toHaveURL(new RegExp(`#settings/${section}$`));
    await expect(page.locator('h1')).toHaveText([name]);
    await expect(page.getByRole('heading', { name: heading, level: 2 })).toBeVisible();
    await expect(page.locator('.settings-list')).toHaveCount(0);
    if (section === 'teammates') {
      await expect(page.locator('.team-avatar')).toHaveText(['JP', 'RC']);
      await expect(page.getByLabel('Username to sign in with')).toBeHidden();
      await page.getByText('Add with a starting password').click();
      await expect(page.getByLabel('Username to sign in with')).toBeVisible();
    }
    await page.getByRole('link', { name: 'Back to Settings' }).click();
    await expect(page).toHaveURL(/#settings$/);
    await expect(page.locator('.settings-list')).toBeVisible();
  }
  await page.goBack();
  await expect(page.locator('#issue-intake-title')).toBeVisible();
  await page.goForward();
  await expect(page.locator('.settings-list')).toBeVisible();
});

test('Back to Settings stays on one line at desktop and phone widths', async ({ page }) => {
  await openOverview(page);
  await page.locator('a[href="#settings/teammates"]').click();
  const back = page.getByRole('link', { name: 'Back to Settings' });
  await expect(back).toBeVisible();
  for (const width of [1280, 390, 320]) {
    await page.setViewportSize({ width, height: 844 });
    expect(await back.evaluate(el => el.getBoundingClientRect().height)).toBeLessThanOrEqual(44);
  }
});

test('Settings rows fit a phone and offer full-width tap targets', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openOverview(page);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  for (const link of await page.locator('.settings-list a').all()) {
    expect(await link.evaluate(el => el.clientHeight >= 44 && el.clientWidth === el.parentElement!.clientWidth)).toBe(true);
  }
});
