import { expect, reopen, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function signIn(page: Page, role: 'operator' | 'submitter') {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

for (const role of ['operator', 'submitter'] as const) {
  test(`${role} sees only their pages in the desktop sidebar`, async ({ page }) => {
    await signIn(page, role);
    const sidebar = page.getByRole('complementary', { name: 'Workspace navigation' });
    const pages = sidebar.getByRole('navigation', { name: 'Pages' });
    await expect(pages.getByRole('link')).toHaveText(role === 'operator'
      ? ['Requests', 'Inbox', 'Notebooks', 'Goals', 'This week', 'Tasks and schedules', 'Settings', 'Notifications']
      : ['Requests', 'Inbox', 'Notebooks', 'Goals', 'This week', 'Notifications']);
    await expect(page.getByRole('button', { name: 'Menu' })).toHaveCount(0);
    await expect(pages.getByRole('link', { name: 'Requests' })).toHaveAttribute('aria-current', 'page');
    await pages.getByRole('link', { name: 'Goals' }).click();
    await expect(pages.getByRole('link', { name: 'Goals' })).toHaveAttribute('aria-current', 'page');
    await sidebar.getByRole('button', { name: 'New request' }).click();
    await expect(page.getByRole('dialog', { name: 'New request' }).getByLabel('Task', { exact: true })).toBeFocused();
  });
}

test('the command menu filters and runs a page with the keyboard', async ({ page }) => {
  await signIn(page, 'operator');
  await page.keyboard.press('Control+k');
  const menu = page.getByRole('dialog', { name: 'Command menu' });
  const search = menu.getByRole('combobox');
  await expect(search).toBeFocused();
  await search.fill('not');
  await expect(menu.getByRole('option')).toHaveText(['Notebooks', 'Notifications']);
  await search.press('ArrowDown');
  await search.press('Enter');
  await expect(menu).toBeHidden();
  await expect(page).toHaveURL(/#notifications$/);
});

test('typing k and ? leaves text alone; the command chord and help key work', async ({ page }) => {
  await signIn(page, 'operator');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const field = page.getByLabel('Search requests');
  await field.pressSequentially('k?');
  await expect(field).toHaveValue('k?');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await field.press('Meta+k');
  await expect(page.getByRole('dialog', { name: 'Command menu' })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('heading', { name: 'Requests', exact: true }).click();
  await page.keyboard.press('?');
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toContainText('Command menu Ctrl / ⌘ K');
});

test('the account popover dismisses outside and opens keyboard help', async ({ page }) => {
  await signIn(page, 'operator');
  const trigger = page.getByRole('button', { name: 'Your account' });
  await trigger.click();
  await page.getByRole('heading', { name: 'Requests', exact: true }).click();
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  await trigger.click();
  await page.getByRole('button', { name: 'Keyboard shortcuts' }).click();
  const help = page.getByRole('dialog', { name: 'Keyboard shortcuts' });
  await expect(help).toContainText('New request C');
  await expect(help).toContainText('Undo last action Z');
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();
});

test('a password teammate has submitter pages and an Account link', async ({ page }) => {
  await signIn(page, 'submitter');
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), password_login: true } });
  });
  await reopen(page);
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link')).toHaveText(['Requests', 'Inbox', 'Notebooks', 'Goals', 'This week', 'Notifications']);
  await page.getByRole('button', { name: 'Your account' }).click();
  await expect(page.getByRole('link', { name: 'Account settings' })).toBeFocused();
  await expect(page.getByRole('link', { name: 'Account settings' })).toHaveAttribute('href', '#account');
});

test('phone menu restores focus, dismisses on backdrop taps and navigates without overflow', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page, 'operator');
  const bar = page.getByRole('navigation', { name: 'Quick navigation' });
  const menu = bar.getByRole('button', { name: 'More', exact: true });
  const drawer = page.getByRole('dialog', { name: 'Menu' });
  await expect(bar).toContainText('Requests');
  await expect(menu).toHaveAttribute('aria-expanded', 'false');
  await menu.click();
  await expect(drawer.getByRole('link', { name: 'Factory home' })).toBeFocused();
  await expect(page.getByRole('button', { name: 'More', exact: true, includeHidden: true })).toHaveAttribute('aria-expanded', 'true');
  const account = drawer.getByRole('button', { name: 'Your account' });
  await account.click();
  await expect(drawer.getByRole('radiogroup', { name: 'Theme' })).toBeVisible();
  for (const target of [account, drawer.getByRole('button', { name: 'Keyboard shortcuts' }), drawer.getByRole('button', { name: 'Sign out' }), ...await drawer.getByRole('radio').all()]) {
    expect((await target.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  }
  await page.keyboard.press('Escape');
  await expect(account).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(drawer).toBeHidden();
  await expect(menu).toBeFocused();
  await menu.click();
  await page.mouse.click(380, 400);
  await expect(menu).toBeFocused();
  await menu.click();
  await drawer.getByRole('link', { name: 'Settings' }).click();
  await expect(drawer).toBeHidden();
  await expect(page.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
  await expect(menu).toHaveAttribute('aria-current', 'page');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await bar.getByRole('button', { name: 'New request' }).click();
  await expect(page.getByRole('dialog', { name: 'New request' }).getByLabel('Task', { exact: true })).toBeFocused();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});
