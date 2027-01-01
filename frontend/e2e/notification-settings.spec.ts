import { expandNotifications } from './navigation.js';
import { expect, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Notifications is a section of Settings, not a sidebar page. Inbox is the only feed in the sidebar, and its bell opens
// Settings › Notifications for every role. The old #notifications and #alerts addresses still open it.
type Role = 'operator' | 'submitter';

async function signIn(page: Page, role: Role, hash = '', permission = 'granted') {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.route('**/ui/api/v1/phone-alerts', route => route.fulfill({ json: { available: true, configured: false } }));
  await page.addInitScript(value => Object.defineProperty(Notification, 'permission', { configurable: true, value }), permission);
  await page.goto(fixture.url + hash);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

const heading = (page: Page) => page.getByRole('heading', { level: 1, name: 'Notifications', exact: true });
const section = (page: Page) => page.getByRole('region', { name: 'Notifications', exact: true }).first();

async function expectNotificationSettings(page: Page, role: Role) {
  await expect(heading(page)).toBeVisible();
  await expandNotifications(page);
  await expect(section(page).getByRole('button', { name: 'Turn on' })).toBeVisible();
  // Phone app alerts stay an operator choice, as they were on the old page.
  await expect(page.getByRole('button', { name: 'Use a phone app instead' })).toHaveCount(role === 'operator' ? 1 : 0);
  await expect(page.locator('[data-page="settings"]')).toHaveCount(1);
}

test('tab alerts can be chosen even when the browser blocks delivery', async ({ page }) => {
  await signIn(page, 'operator', '#settings/notifications', 'denied');
  await expect(page.getByText('Blocked by this browser', { exact: true })).toBeVisible();
  const review = page.getByRole('checkbox', { name: 'Ready to review' });
  await review.uncheck();
  await page.reload();
  await expect(review).not.toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Failed' })).toBeChecked();
});

const noSidewaysScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

for (const [width, height] of [[1440, 900], [390, 844]] as const) {
  for (const scheme of ['light', 'dark'] as const) {
    for (const role of ['operator', 'submitter'] as const) {
      test(`${role} at ${width}px, ${scheme}: no Notifications page link, and the Inbox bell opens Settings › Notifications`, async ({ page }) => {
        await page.setViewportSize({ width, height });
        await page.emulateMedia({ colorScheme: scheme });
        await signIn(page, role);
        await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
        const phone = width < 941;
        if (phone) {
          await expect(page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('link', { name: 'Notifications' })).toHaveCount(0);
          await page.getByRole('button', { name: 'More', exact: true }).click();
        }
        const pages = page.getByRole('navigation', { name: 'Pages' });
        await expect(pages.getByRole('link', { name: 'Inbox', exact: true })).toBeVisible();
        await expect(pages.getByRole('link', { name: 'Notifications' })).toHaveCount(0);
        await pages.getByRole('link', { name: 'Inbox', exact: true }).click();

        const bell = page.locator('[data-page="inbox"] .page-actions').getByRole('link', { name: 'Notification settings', exact: true });
        await expect(bell).toBeVisible();
        await expect(bell).toHaveAttribute('href', '#settings/notifications');
        const box = await bell.boundingBox();
        if (phone) expect(Math.min(box!.width, box!.height)).toBeGreaterThanOrEqual(44);
        await bell.click();
        await expect(page).toHaveURL(/#settings\/notifications$/);
        await expectNotificationSettings(page, role);
        expect(await noSidewaysScroll(page)).toBeLessThanOrEqual(0);
        // A submitter has no Settings link, so the Inbox they came from stays marked; an operator's Settings (More on a phone) is.
        if (phone) {
          const bar = page.getByRole('navigation', { name: 'Quick navigation' });
          const [marked, unmarked] = [bar.getByRole('link', { name: 'Inbox' }), bar.getByRole('button', { name: 'More', exact: true })];
          await expect(role === 'submitter' ? marked : unmarked).toHaveAttribute('aria-current', 'page');
          await expect(role === 'submitter' ? unmarked : marked).not.toHaveAttribute('aria-current');
        } else {
          await expect(page.locator('.sidebar a[aria-current="page"]')).toHaveText(role === 'submitter' ? 'Inbox' : 'Settings');
        }

        // The back arrow returns to where this role came from: Settings for an operator, the Inbox for a submitter.
        if (role === 'operator') {
          await page.getByRole('link', { name: 'Back to Settings' }).click();
          await expect(page.getByRole('heading', { level: 1, name: 'Settings', exact: true })).toBeVisible();
          await page.locator('.settings-list a[href="#settings/notifications"]').click();
          await expectNotificationSettings(page, role);
        } else {
          await page.getByRole('link', { name: 'Back to Inbox' }).click();
          await expect(page.getByRole('heading', { level: 1, name: 'Inbox', exact: true })).toBeVisible();
        }
      });
    }
  }
}

for (const role of ['operator', 'submitter'] as const) {
  for (const hash of ['#notifications', '#alerts']) {
    test(`the old ${hash} address opens Settings › Notifications for a ${role}`, async ({ page }) => {
      await signIn(page, role, hash);
      await expectNotificationSettings(page, role);
      // The address also works when typed while signed in.
      await page.evaluate(() => { location.hash = '#inbox-title'; });
      await expect(page.getByRole('heading', { level: 1, name: 'Inbox', exact: true })).toBeVisible();
      await page.evaluate((target) => { location.hash = target; }, hash);
      await expectNotificationSettings(page, role);
    });
  }
}

test('a submitter reaches only the Notifications section of Settings', async ({ page }) => {
  await signIn(page, 'submitter', '#settings/notifications');
  await expectNotificationSettings(page, 'submitter');
  for (const hash of ['#settings', '#settings/ai-model', '#users']) {
    await page.evaluate((target) => { location.hash = target; }, hash);
    await expect(page.getByRole('heading', { level: 1, name: hash === '#users' ? 'Users' : 'Board', exact: true })).toBeVisible();
    await expect(page.locator('[data-page="settings"]')).toHaveCount(0);
  }
});

test('the setup checklist links to Settings › Notifications', async ({ page }) => {
  await signIn(page, 'operator', '#setup');
  const checklist = page.getByRole('region', { name: 'Set up Factory', exact: true });
  await expect(checklist).toBeVisible();
  // With the required steps done, the list folds to one line; its summary opens the steps again.
  await expect(checklist.locator('summary')).toContainText('Required steps done');
  await expect(checklist.locator('details')).not.toHaveAttribute('open', '');
  await checklist.locator('summary').click();
  const link = checklist.getByRole('link', { name: 'Set up: Go to Notification settings', exact: true });
  await expect(link).toHaveAttribute('href', '#settings/notifications');
  await link.click();
  await expect(page).toHaveURL(/#settings\/notifications$/);
  await expectNotificationSettings(page, 'operator');
});

for (const role of ['operator', 'submitter'] as const) {
  test(`the command menu has no Notifications page for a ${role}`, async ({ page }) => {
    await signIn(page, role);
    await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    await page.keyboard.press('Control+k');
    await page.route('**/ui/api/v1/folder/notebooks/search?**', route => route.fulfill({ json: { results: [], truncated: false } }));
    await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [] } }));
    await page.route('**/ui/api/v1/threads?*scope=project*', route => route.fulfill({ json: { threads: [], has_more: false } }));
    const menu = page.getByRole('dialog', { name: 'Command menu' });
    await menu.getByRole('combobox').fill('notif');
    await expect(menu.getByRole('option', { name: 'Notifications', exact: true })).toHaveCount(0);
    await expect(menu.locator('[role="option"][data-navigation="true"]')).toHaveCount(0);
    await expect(menu.getByText('No matches', { exact: true })).toBeVisible();
  });
}
