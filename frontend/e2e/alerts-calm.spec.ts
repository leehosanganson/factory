import { expandNotifications, visitNotifications } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Alerts that already work fold into two rows on Notifications, and Change opens the full choices.
// When nothing is set up, or a saved alert has a problem, the full choices show as before. The server's
// phone alert and browser push routes are mocked, so no message is sent anywhere.
type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string; last_failure?: string; last_failure_at?: string };

const off: Status = { available: true, configured: false };
const publicWarning = 'Anyone with the link can read these alerts, so they never name your ticket or notebook. They only say that work finished, needs your answer, or a dated note is due.';

// browserOn makes this browser one that turned alerts on earlier: notifications are allowed and the
// choice is stored. The server has no browser push, so nothing is registered.
async function browserOn(page: Page) {
  await page.addInitScript(() => {
    class AllowedNotification {
      static permission: NotificationPermission = 'granted';
      static async requestPermission() { return AllowedNotification.permission; }
    }
    Object.defineProperty(window, 'Notification', { configurable: true, value: AllowedNotification });
    try { window.localStorage.setItem('factory.alerts', 'on'); } catch { /* the test then fails on the line it expects */ }
  });
}

async function openNotifications(page: Page, initial: Status) {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  let saved = initial;
  await page.route('**/ui/api/v1/browser-push', (route) => route.fulfill({ json: { available: false } }));
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: saved });
    const body = JSON.parse(route.request().postData() || '{}') as Record<string, string>;
    if (body.action === 'save') saved = { available: true, configured: true, service: 'ntfy', host: new URL(body.url!).hostname, saved_at: '2026-12-15T10:00:00Z' };
    if (body.action === 'remove') saved = off;
    return route.fulfill({ json: saved });
  });
  const loaded = page.waitForResponse('**/ui/api/v1/phone-alerts');
  await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { configurable: true, value: 'granted' }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitNotifications(page, false);
  await loaded;
}

function phoneCard(page: Page): Locator {
  return page.locator('section.notify-choice', { has: page.getByRole('heading', { name: 'On your phone' }) });
}

function changeAlerts(page: Page) {
  return phoneCard(page).getByRole('button', { name: /^(Set up|Change)$/ });
}

async function noSidewaysScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
}

test('with nothing set up, the full choices show and stay open after a setup', async ({ page }) => {
  await openNotifications(page, off);
  await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'On your phone' })).toBeVisible();
  await expandNotifications(page);
  await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
  await expect(changeAlerts(page)).toHaveCount(0);

  // A setup that succeeds keeps its code on screen; the block does not fold under the person.
  await phoneCard(page).getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(phoneCard(page).getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await expect(changeAlerts(page)).toHaveCount(0);
});

test('a saved phone link shows two rows, and Change opens every control', async ({ page }) => {
  await openNotifications(page, { available: true, configured: true, service: 'slack', host: 'hooks.slack.com', saved_at: '2026-12-15T10:00:00Z' });
  const line = page.getByText('On · Slack', { exact: true });
  await expect(line).toBeVisible();
  await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'On your phone' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send a test' })).toHaveCount(0);

  // Two rows, not the two blocks that took about 450px.
  for (const width of [1280, 360]) {
    await page.setViewportSize({ width, height: 844 });
    const heights = await page.locator('.notify-row').evaluateAll(rows => rows.map(row => row.getBoundingClientRect().height));
    expect(heights).toHaveLength(2);
    await expect(page.getByRole('group', { name: 'Tab alerts' })).toBeVisible();
    expect(heights[0] + heights[1], `collapsed alerts at ${width}px`).toBeLessThanOrEqual(width === 1280 ? 90 : 140);
    expect((await changeAlerts(page).boundingBox())!.height).toBeGreaterThanOrEqual(width === 1280 ? 30 : 44);
    await noSidewaysScroll(page);
  }
  await page.setViewportSize({ width: 1280, height: 844 });

  await expandNotifications(page);
  await expect(changeAlerts(page)).toHaveCount(0);
  await expect(phoneCard(page).getByRole('button', { name: 'Hide' })).toBeFocused();
  await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
  const card = phoneCard(page);
  await expect(card.getByText('Phone alerts are on:', { exact: false })).toBeVisible();
  for (const name of ['Send a test', 'Change link', 'Turn off']) await expect(card.getByRole('button', { name, exact: true })).toBeVisible();
  await expect(card.getByText('Messages go through Slack and name your ticket. Keep the link private.')).toBeVisible();
});

test('this browser and a phone link are named in separate rows', async ({ page }) => {
  await browserOn(page);
  await openNotifications(page, { available: true, configured: true, service: 'discord', host: 'discord.com', saved_at: '2026-12-15T10:00:00Z' });
  await expect(page.getByText('On in this browser', { exact: true })).toBeVisible();
  await expect(page.getByText('On · Discord', { exact: true })).toBeVisible();
  await expandNotifications(page);
  await expect(page.getByText('You will get a notification when a ticket finishes or needs you, while Factory is open in a tab.')).toBeVisible();
  await expect(phoneCard(page).getByRole('button', { name: 'Change link' })).toBeVisible();
});

test('this browser alone is named, and turning it off keeps the choices open', async ({ page }) => {
  await browserOn(page);
  await openNotifications(page, off);
  await expect(page.getByText('On in this browser', { exact: true })).toBeVisible();
  await expect(changeAlerts(page)).toBeVisible();
  // Turning the browser off from the open choices keeps them open, so the person sees the result.
  await expandNotifications(page);
  await page.getByRole('button', { name: 'Turn off' }).click();
  await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
  await expect(changeAlerts(page)).toHaveCount(0);
});

test('a saved link whose last alert failed shows the full choices with the problem', async ({ page }) => {
  await openNotifications(page, { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-15T10:00:00Z', last_failure: 'The alert service did not accept the message (HTTP 404).', last_failure_at: '2026-12-15T11:00:00Z' });
  await expect(phoneCard(page).getByText('Last alert failed')).toBeVisible();
  await expandNotifications(page);
  await expect(phoneCard(page).getByText(/The last alert was not sent/)).toBeVisible();
  await expect(changeAlerts(page)).toHaveCount(0);
});

test('an ntfy link saved before shows as the ntfy app', async ({ page }) => {
  await openNotifications(page, { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-15T10:00:00Z' });
  await expect(page.getByText('On · ntfy app', { exact: true })).toBeVisible();
});

test('the link privacy warning sits right above the Alert link field and describes it', async ({ page }) => {
  await openNotifications(page, off);
  await expandNotifications(page);
  await page.getByRole('button', { name: 'Use a phone app instead' }).click();
  const form = page.getByRole('form', { name: 'Send alerts to your phone or chat' });
  const field = form.getByLabel('Alert link');
  await expect(field).toBeFocused();
  await expect(field).toHaveAttribute('aria-describedby', /(^| )phone-alert-link-privacy( |$)/);
  await expect(field).toHaveAccessibleDescription(/Keep the link private\. Anyone who knows it can read the messages/);
  const warning = form.locator('#phone-alert-link-privacy');
  await expect(warning).toContainText('except on ntfy.sh, where messages only say that work finished');
  for (const width of [1280, 360]) {
    await page.setViewportSize({ width, height: 844 });
    // The page lays out again for the new width, so the three boxes are read together once it has settled.
    await expect(async () => {
      const [label, box, input] = await page.evaluate(() => ['label[for="phone-alert-link"]', '#phone-alert-link-privacy', '#phone-alert-link']
        .map((selector) => { const r = document.querySelector(selector)!.getBoundingClientRect(); return { top: r.top, bottom: r.bottom }; }));
      // Label, then the warning, then the field, with no other content between them.
      expect(label!.bottom, `label above warning at ${width}px`).toBeLessThanOrEqual(box!.top);
      expect(box!.bottom, `warning above field at ${width}px`).toBeLessThanOrEqual(input!.top);
      expect(input!.top - box!.bottom, `warning next to field at ${width}px`).toBeLessThanOrEqual(16);
    }).toPass();
    await noSidewaysScroll(page);
  }
});

test('the public ntfy.sh warning describes the button that chooses it', async ({ page }) => {
  await openNotifications(page, off);
  await expandNotifications(page);
  const quick = phoneCard(page).getByRole('button', { name: 'Set up with ntfy.sh' });
  await expect(quick).toHaveAccessibleDescription(publicWarning);
});

test.describe('on a narrow touch screen that is not recognised as a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

  test('the browser block is about this device, not this computer', async ({ page }) => {
    await openNotifications(page, off);
    await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'On this computer' })).toHaveCount(0);
    await noSidewaysScroll(page);
  });
});
