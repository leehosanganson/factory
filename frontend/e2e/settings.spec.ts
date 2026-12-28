import { expect, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { mockSettings, openSettingsPage } from './settings-mocks.js';
import { mockAISetup } from './ai-setup-mocks.js';
import { visitPage, visitSettings } from './navigation.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function openOverview(page: Page) {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { value: 'denied' }));
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: [{ online: true }, { online: false }] } }));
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
    'projects/access': { projects: [{ project: 'website', limited: false, members: [], revision: 0 }], people: [], limiting: { offered: false, reason: 'no_sandbox' } },
  };
  for (const [path, json] of Object.entries(data)) await page.route(`**/ui/api/v1/${path}`, route => route.fulfill({ json }));
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await visitPage(page, 'Settings');
  await expect(page.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
  await expect(page.locator('#setup-checklist')).toHaveCount(0);
  await expect(page.locator('.settings-profile')).toHaveCount(0);
  const state = page.locator('.settings-list .setting-state');
  await expect(page.locator('.settings-list li:not(:has(.setting-identity svg))')).toHaveCount(0);
  await expect(state).toHaveText(['2 members · 1 invite', '1 online', 'Sessions and runs', 'Blocked by this browser', '1 project', '2 repositories', 'Automatic', '1 project']);
  await expect(page.locator('.settings-list a[href="#settings/issues"]').getByRole('img', { name: 'On', exact: true })).toBeVisible();
  await expect(page.locator('.settings-list a[href="#github"]').getByRole('img', { name: 'On', exact: true })).toBeVisible();
}

test('Code keeps each source beside its project and both lists the same width', async ({ page }) => {
  await mockSettings(page, 'many');
  await openSettingsPage(page, '#settings/code');
  const list = page.locator('.project-directory').first();
  const name = (await list.locator('strong').first().boundingBox())!;
  const source = (await list.locator('.muted').first().boundingBox())!;
  expect.soft(source.x - name.x - name.width).toBeLessThanOrEqual(16);
  expect((await page.locator('.settings-list').boundingBox())!.width).toEqual((await list.boundingBox())!.width);
});

test('a failed model test is red in the list and on its page', async ({ page }) => {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const settings = { revision: 1, validation: 1, provider: 'anthropic', model: 'sonnet', status: 'failed', confirmed: false, failure_reason: 'timeout' };
  await page.route('**/ui/api/v1/harness', route => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'anthropic', model: 'sonnet' }] } }));
  await page.goto(url + '#settings');
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  const row = page.locator('.settings-list a[href="#users"]');
  await expect(row.locator('.setting-state')).toHaveText('Agent check failed');
  const colour = (element: Element) => getComputedStyle(element).color;
  const listed = await row.locator('.setting-state').evaluate(colour);
  await visitSettings(page, 'ai-model');
  await expect(page.locator('.model-state')).toHaveText('Failed');
  expect(await page.locator('.model-state').evaluate(colour)).toBe(listed);
});

test('Notebook-only settings lead to code setup without counting notebooks as projects', async ({ page }) => {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await mockAISetup(page, { repositories: ['notes'] });
  await page.route('**/ui/api/v1/folder/notebooks', route => route.fulfill({ json: { notebooks: [{ name: 'notes' }] } }));
  await page.route('**/ui/api/v1/github', route => route.fulfill({ json: { available: true, connected: false, projects: [] } }));
  await page.route('**/ui/api/v1/git/projects', route => route.fulfill({ json: { available: true, projects: [] } }));
  await page.route('**/ui/api/v1/intake', route => route.fulfill({ json: { sources: [] } }));
  await page.goto(url + '#settings');
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.locator('.settings-list a[href="#settings/code"]')).toContainText('Notes only');
  await expect(page.locator('.settings-list a[href="#settings/checks"]')).toContainText('Notes only');
  await expect(page.locator('#setup-checklist details')).not.toHaveAttribute('open', '');
  await page.locator('#setup-checklist summary').click();
  await expect(page.locator('.setup-step-name', { hasText: 'Notes' })).toBeVisible();
  await page.locator('#setup-checklist summary').click();
  await expect(page.locator('.settings-list a[href="#users"]').locator('.setting-state')).toHaveAttribute('data-tone', 'todo');
  await page.getByRole('link', { name: /^GitHub Connect/ }).click();
  await expect(page).toHaveURL(/#github$/);
  await expect(page.getByRole('heading', { level: 1, name: 'GitHub' })).toBeInViewport();
  await page.getByRole('link', { name: 'Back to Code' }).click();
  await page.getByRole('link', { name: 'Back to Settings' }).click();
  await page.locator('.settings-list a[href="#settings/checks"]').click();
  await expect(page.getByText('Notes: notes')).toBeVisible();
  await page.getByRole('link', { name: 'Add a project' }).click();
  await expect(page).toHaveURL(/#settings\/code$/);
  await page.getByRole('link', { name: /GitHub/ }).press('Enter');
  await expect(page.getByRole('heading', { level: 1, name: 'GitHub' })).toBeFocused();
  await page.getByRole('link', { name: 'Back to Code' }).click();
  await page.getByRole('link', { name: 'Back to Settings' }).click();
  await page.locator('.settings-list a[href="#settings/issues"]').click();
  await expect(page.getByRole('link', { name: 'Connect GitHub' })).toHaveAttribute('href', '#github');
});

test('Settings shows current status and opens just the chosen section', async ({ page }) => {
  await openOverview(page);
  for (const [section, name] of [
    ['users', 'Users'], ['settings/activity', 'Activity'], ['settings/code', 'Code'], ['settings/checks', 'Project checks'], ['settings/issues', 'Issue intake'],
  ]) {
    await page.locator(`.settings-list a[href="#${section}"]`).click();
    await expect(page).toHaveURL(new RegExp(`#${section}$`));
    await expect(page.locator('h1')).toHaveText([name]);
    await expect(page.getByRole('heading', { name, level: 1 })).toBeFocused();
    await expect(page.locator('.settings-list')).toHaveCount(section === 'settings/code' ? 1 : 0);
    if (section === 'users') {
      await expect(page.getByRole('list', { name: 'People', exact: true }).locator('.team-avatar')).toHaveText(['JP', 'RC']);
      await expect(page.getByRole('list', { name: 'Open invites', exact: true }).locator('.team-avatar')).toHaveText(['SO']);
      await expect(page.getByLabel('Username to sign in with')).toBeHidden();
      await page.getByRole('button', { name: 'Add person', exact: true }).click();
      await page.getByRole('button', { name: 'Use username' }).click();
      await expect(page.getByLabel('Username to sign in with')).toBeFocused();
      await page.keyboard.press('Escape');
    }
    await page.getByRole('link', { name: 'Back to Settings' }).click();
    await expect(page).toHaveURL(/#settings$/);
    await expect(page.locator('.settings-list')).toHaveCount(2);
  }
  await page.goBack();
  await expect(page.getByRole('heading', { level: 1, name: 'Issue intake' })).toBeVisible();
  await page.goForward();
  await expect(page.locator('.settings-list')).toHaveCount(2);
});

test('Back to Settings stays on one line at desktop and phone widths', async ({ page }) => {
  await openOverview(page);
  await page.locator('a[href="#users"]').click();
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

test('Code opens one source at a time with keyboard focus', async ({ page }) => {
  await openOverview(page);
  await page.locator('a[href="#settings/code"]').click();
  await expect(page.locator('.project-directory li')).toHaveText(['websiteGitHub']);
  for (const [path, title] of [['link', 'Public link'], ['folder', 'Projects folder'], ['github', 'GitHub']]) {
    await page.locator(`a[href="#settings/code/${path}"]`).press('Enter');
    await expect(page.getByRole('heading', { level: 1, name: title })).toBeFocused();
    await expect(page.locator('.settings-page .github-settings')).toHaveCount(1);
    await page.getByRole('link', { name: 'Back to Code' }).click();
    await expect(page.getByRole('heading', { level: 1, name: 'Code' })).toBeFocused();
  }
});

test('GitHub and AI load failures leave usable settings', async ({ page }) => {
  await openOverview(page);
  for (const path of ['github', 'harness']) await page.route('**/ui/api/v1/' + path, route => route.fulfill({ status: 500 }));
  await page.evaluate(() => { location.hash = '#agents/-'; });
  const retry = page.getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  await page.route('**/ui/api/v1/harness', route => route.fulfill({ json: { settings: {}, worker_online: true, worker_models: [] } }));
  await retry.click();
  await expect(page.getByText('AI service', { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Back to Users' }).click();
  await page.getByRole('link', { name: 'Back to Settings' }).click();
  await expect(retry).toHaveCount(1);
  for (const name of ['GitHub', 'Issue intake']) await expect(page.getByRole('link', { name: name + ' Status unavailable' })).toBeVisible();
});

test('an unsupported browser is not described as off', async ({ page }) => {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.addInitScript(() => Reflect.deleteProperty(window, 'Notification'));
  await page.goto(url + '#settings');
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.getByRole('link', { name: 'Notifications Not supported in this browser' }).click();
  await expect(page.getByText('Not supported in this browser')).toBeVisible();
});


for (const status of [404, 503]) test(`GitHub not installed (${status}) is not a read failure`, async ({ page }) => {
  await openOverview(page);
  await page.route('**/ui/api/v1/github', route => route.fulfill({ status, json: { error: { code: 'github_unavailable' } } }));
  await page.evaluate(() => { location.hash = '#setup'; });
  await expect(page.locator('.setup-step-detail', { hasText: 'Not turned on' })).toHaveCount(1);
  await expect(page.locator('.settings-list a[href="#github"], .settings-list a[href="#settings/issues"]')).toHaveCount(0);
  await expect(page.getByText('Status unavailable')).toHaveCount(0);
  await page.locator('.settings-list a[href="#settings/code"]').click();
  await expect(page.getByRole('link', { name: 'GitHub Not available on this server' })).toBeVisible();
});

test('a network failure offers one retry for the directory', async ({ page }) => {
  await openOverview(page);
  await page.route('**/ui/api/v1/github', route => route.abort(), { times: 1 });
  await page.evaluate(() => { location.hash = '#setup'; });
  const retry = page.getByRole('button', { name: 'Try again' });
  await expect(retry).toHaveCount(1);
  await expect(page.locator('.settings-list a[href="#github"]')).toContainText('Status unavailable');
  await retry.click();
  await expect(page.locator('.settings-list a[href="#github"]')).toContainText('2 repositories');
  await expect(retry).toHaveCount(0);
});

test('direct Settings addresses focus their headings', async ({ page }) => {
  await openOverview(page);
  for (const [hash, name] of [['github', 'GitHub'], ['add-project', 'Code'], ['setup', 'Set up Factory'], ['agents', 'Users'], ['ai-model', 'Model'], ['users', 'Users']]) {
    await page.goto(page.url().split('#')[0] + '#' + hash);
    await page.reload();
    await expect(page.getByRole('heading', { name, exact: true })).toBeFocused();
    if (hash === 'agents') {
      await expect(page.getByRole('link', { name: 'Back to Settings' })).toHaveAttribute('href', '#settings');
      await page.getByRole('button', { name: 'Your account' }).click();
      await expect(page.getByRole('link', { name: 'Users', exact: true })).toHaveAttribute('aria-current', 'page');
    }
  }
});

test('a failed read of phone alerts offers retry instead of Off', async ({ page }) => {
  await openOverview(page);
  await page.route('**/ui/api/v1/phone-alerts', route => route.fulfill({ status: 500 }));
  await page.locator('a[href="#settings/notifications"]').click();
  await expect(page.getByText(/could not load phone alerts/)).toBeVisible();
  await expect(page.getByText('Off', { exact: true })).toHaveCount(0);
  await page.route('**/ui/api/v1/phone-alerts', route => route.fulfill({ json: { available: true, configured: false } }));
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('button', { name: 'Set up' })).toBeVisible();
});

test('an insecure address is not a browser limitation', async ({ page }) => {
  await openOverview(page);
  await page.addInitScript(() => Object.defineProperty(window, 'isSecureContext', { value: false }));
  await page.reload();
  await page.getByRole('link', { name: 'Notifications Needs a secure address' }).click();
  await expect(page.getByText('Needs a secure address')).toBeVisible();
  await expect(page.getByText('Not supported in this browser')).toHaveCount(0);
});

test('testing a model again keeps the button label while waiting', async ({ page }) => {
  await openOverview(page);
  await visitSettings(page, 'ai-model');
  const testAgain = page.getByRole('button', { name: 'Test again' });
  await expect(testAgain).toBeVisible();
  await page.route('**/ui/api/v1/harness', route => route.request().method() === 'POST' ? undefined : route.fallback());
  await testAgain.click();
  await expect(page.locator('.model-state')).toHaveText('Testing');
  await expect(testAgain).toBeDisabled();
});

test('the Settings profile opens Account for a password login', async ({ page }) => {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    const session = await response.json();
    await route.fulfill({ response, json: { ...session, password_login: !!session.authenticated, account_name: 'Taylor Lee' } });
  });
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.reload();
  await visitPage(page, 'Settings');
  await expect(page.locator('.settings-profile')).toContainText('Taylor Lee');
  await expect(page.locator('.settings-profile')).toContainText('Admin');
  await expect(page.locator('.settings-profile [data-face]')).toHaveText('TL');
  await page.locator('.settings-profile a').click();
  await expect(page.getByRole('heading', { name: 'Account', exact: true })).toBeVisible();
});
