import { expect, reopen, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function signIn(page: Page, role: 'operator' | 'submitter') {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

for (const [count, width] of [[1, 1280], [7, 1280], [30, 1280], [30, 390]]) {
  test(`the menu lists all of ${count} projects in name order, and keeps the open one in sight, at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    const names = Array.from({ length: count }, (_, i) => 'Site ' + String(i + 1).padStart(2, '0'));
    await signIn(page, 'operator');
    await page.route('**/ui/session', async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), repositories: ['local', ...names.slice().reverse()] } });
    });
    await reopen(page);
    const menu = page.getByRole('complementary', { name: 'Workspace navigation' });
    const nav = menu.getByRole('navigation', { name: 'Projects' });
    const openMenu = async () => { if (width < 941) await page.getByRole('button', { name: 'More', exact: true }).click(); };
    const openProject = async (name: string) => {
      await page.evaluate(value => { location.hash = '#project/folder/' + encodeURIComponent(value); }, name);
      await expect(page.locator('h1')).toHaveText(name);
    };
    await openMenu();
    await expect(nav.getByRole('link')).toHaveText(names);
    await expect(nav.getByRole('button', { name: 'New project' })).toBeInViewport({ ratio: 1 });
    if (count > 1) {
      const last = nav.getByRole('link', { name: names[count - 1], exact: true });
      const marks = nav.locator('.project-stamp');
      const colours = await marks.evaluateAll(items => items.map(item => getComputedStyle(item).backgroundColor));
      expect(new Set(colours).size).toBe(Math.min(count, 10));
      const fades = () => nav.locator('.project-nav-list').evaluate(list => [list.hasAttribute('data-above'), list.hasAttribute('data-below')]);
      // The names fade only at an edge that hides more of them.
      await expect.poll(fades).toEqual([false, count === 30]);
      if (count === 30) await expect(last).not.toBeInViewport();
      if (width < 941) await page.getByRole('button', { name: 'Close menu' }).click();
      // A project opened from elsewhere comes into sight, on a phone when its menu opens.
      await openProject(names[count - 1]);
      await openMenu();
      // The names scroll by themselves: the pages above and the account below stay where they are.
      await expect(last).toHaveAttribute('aria-current', 'page');
      await expect(last.locator('.project-stamp')).toHaveCSS('background-color', colours[count - 1]);
      await expect(last).toHaveCSS('box-shadow', 'none');
      await expect(last).toBeInViewport({ ratio: 1 });
      await expect.poll(fades).toEqual([count === 30, false]);
      if (width >= 941) expect((await page.locator('#new-request').boundingBox())?.height).toBe(30);
      await expect(menu.getByRole('link', { name: 'Inbox' })).toBeInViewport({ ratio: 1 });
      await expect(menu.getByRole('button', { name: 'Your account' })).toBeInViewport({ ratio: 1 });
    }
    if (width >= 941) {
      await openProject(names[0]);
      await expect(nav.getByRole('link', { name: names[0], exact: true })).toBeInViewport({ ratio: 1 });
    }
  });
}

for (const role of ['operator', 'submitter'] as const) {
  test(`${role} sees only their pages in the desktop sidebar`, async ({ page }) => {
    await signIn(page, role);
    const sidebar = page.getByRole('complementary', { name: 'Workspace navigation' });
    const pages = sidebar.getByRole('navigation', { name: 'Pages' });
    await expect(pages.getByRole('link')).toHaveText(role === 'operator'
      ? ['Inbox', 'Board', 'Assets', 'Calendar', 'Goals', 'Schedules']
      : ['Inbox', 'Board', 'Assets', 'Calendar', 'Goals']);
    // Settings stands at the foot, beside the account, and only an operator has it.
    await expect(sidebar.getByRole('link', { name: 'Settings', exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
    // Each word has its own picture, and the words of pages and projects start on one line.
    for (const link of await pages.getByRole('link').all()) await expect(link.locator('.nav-icon svg')).toHaveCount(1);
    expect(new Set(await pages.locator('path').evaluateAll(paths => paths.map(path => path.getAttribute('d')))).size).toBe(await pages.getByRole('link').count());
    await expect(page.getByRole('button', { name: 'Menu' })).toHaveCount(0);
    await expect(pages.getByRole('link', { name: 'Board' })).toHaveAttribute('aria-current', 'page');
    await pages.getByRole('link', { name: 'Goals' }).click();
    await expect(pages.getByRole('link', { name: 'Goals' })).toHaveAttribute('aria-current', 'page');
    await sidebar.getByRole('button', { name: 'New ticket' }).click();
    await expect(page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Ticket title', { exact: true })).toBeFocused();
  });
}

test('the command menu filters and runs a page with the keyboard', async ({ page }) => {
  await signIn(page, 'operator');
  await page.keyboard.press('Control+k');
  const menu = page.getByRole('dialog', { name: 'Command menu' });
  const search = menu.getByRole('combobox');
  await expect(search).toBeFocused();
  await search.fill('oa');
  await expect(menu.getByRole('option')).toHaveText(['Board', 'Goals', 'Keyboard shortcuts?']);
  await search.press('ArrowDown');
  await search.press('Enter');
  await expect(menu).toBeHidden();
  await expect(page).toHaveURL(/#goals$/);
});

test('typing k and ? leaves text alone; the command chord and help key work', async ({ page }) => {
  await signIn(page, 'operator');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const field = page.getByLabel('Search tickets');
  await field.pressSequentially('k?');
  await expect(field).toHaveValue('k?');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await field.press('Meta+k');
  await expect(page.getByRole('dialog', { name: 'Command menu' })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('heading', { name: 'Board', exact: true }).click();
  await page.keyboard.press('?');
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toContainText('Command menu Ctrl / ⌘ K');
});

test('the account popover dismisses outside and opens keyboard help', async ({ page }) => {
  await signIn(page, 'operator');
  const trigger = page.getByRole('button', { name: 'Your account' });
  await trigger.click();
  await page.getByRole('heading', { name: 'Board', exact: true }).click();
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  await trigger.click();
  await page.getByRole('button', { name: 'Keyboard shortcuts' }).click();
  const help = page.getByRole('dialog', { name: 'Keyboard shortcuts' });
  await expect(help).toContainText('New ticket C');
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
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link')).toHaveText(['Inbox', 'Board', 'Assets', 'Calendar', 'Goals']);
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
  // The bar shows pictures alone; their names are for screen readers and for a pointer that rests on one.
  await expect(bar.getByRole('link', { name: 'Board', exact: true })).toHaveAttribute('aria-current', 'page');
  expect(await bar.evaluate(element => (element as HTMLElement).innerText.trim())).toBe('');
  await expect(menu).toHaveAttribute('aria-expanded', 'false');
  await menu.click();
  await expect(drawer.getByRole('link', { name: 'Factory home' })).toBeFocused();
  await expect(page.locator('button[aria-controls="page-menu"]')).toHaveAttribute('aria-expanded', 'true');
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
  await bar.getByRole('button', { name: 'New ticket' }).click();
  await expect(page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Ticket title', { exact: true })).toBeFocused();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('This week opens from the Board and leads back', async ({ page }) => {
  await signIn(page, 'operator');
  const pages = page.getByRole('navigation', { name: 'Pages' });
  await page.locator('[data-page="requests"] .page-head').getByRole('link', { name: 'This week' }).click();
  await expect(page.locator('[data-page="requests"]')).toHaveCount(0);
  await expect(pages.locator('[aria-current="page"]')).toHaveText('Inbox');
  await page.getByRole('link', { name: 'Back to the Board' }).click();
  await expect(page.locator('[data-page="requests"]')).toBeVisible();
});
