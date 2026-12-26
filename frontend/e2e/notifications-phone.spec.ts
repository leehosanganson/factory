import { visitNotifications } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, TestInfo } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import qrcode from 'qrcode-generator';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Chromium resolves factory.test to the local server, so the page is at a
// secure, non-loopback address that a phone could also open. The page is HTTPS.
test.use({ launchOptions: { ...(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE } : {}), args: ['--ignore-certificate-errors', '--host-resolver-rules=MAP factory.test 127.0.0.1'] } });

const iPhoneAgent = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1';
const phoneAlertsStatus = { available: true, configured: false };
const homeScreenHint = 'On iPhone or iPad, add Factory to your Home Screen first: tap Share, then Add to Home Screen.';

async function runtime() {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

function secureAddress(fixture: Runtime) {
  return fixture.url.replace('127.0.0.1', 'factory.test');
}

// openNotifications signs in at the given address and opens Notifications.
// The phone alerts endpoint is stubbed so the operator fallback always shows.
async function openNotifications(page: Page, address: string, token: string) {
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: phoneAlertsStatus });
    return route.fulfill({ json: { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-10T10:00:00Z' } });
  });
  await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { configurable: true, value: 'granted' }));
  await page.goto(address);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitNotifications(page);
}

// qrPath draws the cells of a QR code for text the same way the page does: the same encoder and error
// correction level, with a four-cell quiet zone. Equal paths mean the page encoded exactly that text.
function qrPath(text: string) {
  const code = qrcode(0, 'M');
  code.addData(text);
  code.make();
  let path = '';
  for (let row = 0; row < code.getModuleCount(); row += 1) {
    for (let col = 0; col < code.getModuleCount(); col += 1) {
      if (code.isDark(row, col)) path += `M${col + 4} ${row + 4}h1v1h-1z`;
    }
  }
  return path;
}

function shotDir(testInfo: TestInfo) {
  return process.env.PHONE_SHOTS_DIR || join(testInfo.outputDir, 'phone');
}

// checkAndShoot asserts the phone-width rules (no sideways scroll, 44px controls)
// and saves a screenshot of the whole viewport at 1280 and 390 pixels wide.
async function checkAndShoot(page: Page, testInfo: TestInfo, state: string) {
  const dir = shotDir(testInfo);
  await mkdir(dir, { recursive: true });
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await checkLayout(page, state, width);
    // Full page, so the helper line under the cards is not cut off at the fold.
    await page.screenshot({ path: join(dir, `${state}-${width}.png`), fullPage: true });
  }
}

async function checkLayout(page: Page, state: string, width: number) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow, `${state} at ${width}px scrolls sideways`).toBeLessThanOrEqual(0);
  if (width === 1280) {
    // The notification row spans the same content column as the page body, so their right edges line up.
    const notify = await page.locator('.notify').boundingBox();
    const heading = await page.locator('.notifications-page .page-content').boundingBox();
    expect(Math.abs((notify!.x + notify!.width) - (heading!.x + heading!.width)), `${state} notification row right edge`).toBeLessThanOrEqual(2);
  }
  const buttons = page.locator('.notify button');
  const count = await buttons.count();
  for (let i = 0; i < count; i += 1) {
    const box = await buttons.nth(i).boundingBox();
    const desktopRow = width === 1280 && await buttons.nth(i).evaluate(el => !!el.closest('.notify-row'));
    expect(box?.height ?? 0, `${state} button ${i} at ${width}px`).toBeGreaterThanOrEqual(desktopRow ? 30 : 44);
  }
}

test.describe('notifications on this computer (localhost)', () => {
  test('the default address says it only works on this computer and offers the phone app', async ({ page }, testInfo) => {
    const fixture = await runtime();
    await openNotifications(page, fixture.url, fixture.token);
    await expect(page.getByRole('heading', { name: 'On this device' })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'On your phone' })).toBeVisible();
    await expect(page.getByText('This address only works on this computer, so a phone cannot reach it for notifications.', { exact: false }).first()).toBeVisible();
    await expect(page.getByRole('button', { name: 'How to set this up' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Copy address' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
    await checkAndShoot(page, testInfo, 'localhost');
  });

  test('saving a link shows the saved panel in the phone card, and turning it off brings setup back', async ({ page }) => {
    const fixture = await runtime();
    let configured = false;
    await page.route('**/ui/api/v1/phone-alerts', (route) => {
      if (route.request().method() !== 'POST') return route.fulfill({ json: { ...phoneAlertsStatus, configured } });
      const body = JSON.parse(route.request().postData() || '{}');
      if (body.action === 'save') configured = true;
      if (body.action === 'remove') configured = false;
      return route.fulfill({ json: { available: true, configured, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-10T10:00:00Z' } });
    });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await visitNotifications(page);
    const phoneCard = page.locator('section.notify-choice', { has: page.getByRole('heading', { name: 'On your phone' }) });
    const setupButton = page.getByRole('button', { name: 'Use a phone app instead' });

    await setupButton.click();
    await page.getByLabel('Alert link').fill('https://ntfy.sh/shared-state-topic');
    await page.getByRole('button', { name: 'Save and send a test' }).click();
    await expect(phoneCard.getByText('Phone alerts are on:', { exact: false })).toBeVisible();
    await expect(setupButton).toHaveCount(0);
    await expect(page.locator('.phone-alerts-saved')).toBeFocused();
    // At a phone width the buttons and the saved status line are at least 8px apart.
    await page.setViewportSize({ width: 390, height: 844 });
    // Both boxes are read again until the page has settled at the new width.
    await expect(async () => {
      const links = await phoneCard.locator('.phone-alerts-links').boundingBox();
      const status = await phoneCard.locator('[data-message="note"]').boundingBox();
      expect(status!.y - (links!.y + links!.height)).toBeGreaterThanOrEqual(8);
    }).toPass({ timeout: 5_000 });

    await phoneCard.getByRole('button', { name: 'Turn off' }).click();
    await expect(setupButton).toBeVisible();
    await expect(setupButton).toBeFocused();
    await expect(phoneCard.getByText('Phone alerts are on:', { exact: false })).toHaveCount(0);
  });

  test('the phone app fallback opens its form and saves a link as before', async ({ page }, testInfo) => {
    const fixture = await runtime();
    const posted: Record<string, string>[] = [];
    await page.route('**/ui/api/v1/phone-alerts', (route) => {
      if (route.request().method() !== 'POST') return route.fulfill({ json: phoneAlertsStatus });
      const body = JSON.parse(route.request().postData() || '{}');
      posted.push(body);
      return route.fulfill({ json: { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-10T10:00:00Z' } });
    });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await visitNotifications(page);

    await page.getByRole('button', { name: 'Use a phone app instead' }).click();
    const form = page.getByRole('form', { name: 'Send alerts to your phone or chat' });
    await expect(form.getByLabel('Alert link')).toBeFocused();
    await expect(form.getByRole('listitem')).toHaveCount(3);
    await form.getByLabel('Alert link').fill('https://ntfy.sh/my-hard-to-guess-topic');

    // The form is open and not yet saved: the whole notifications area is captured, so both are visible.
    const dir = shotDir(testInfo);
    await mkdir(dir, { recursive: true });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await checkLayout(page, 'phone-app-form', width);
      await page.locator('.notify').screenshot({ path: join(dir, `phone-app-form-${width}.png`) });
    }

    await form.getByRole('button', { name: 'Save and send a test' }).click();
    await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
    expect(posted[0]).toEqual({ action: 'save', url: 'https://ntfy.sh/my-hard-to-guess-topic', origin: new URL(page.url()).origin, time_zone: await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone) });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await checkLayout(page, 'phone-app-saved', width);
      await page.locator('.notify').screenshot({ path: join(dir, `phone-app-saved-${width}.png`) });
    }
  });
});

test.describe('notifications from a secure address that is not this computer', () => {
  test('a phone can open this address, so the page says what to do there', async ({ page }, testInfo) => {
    const fixture = await runtime();
    await openNotifications(page, secureAddress(fixture), fixture.token);
    const phoneAddress = `${new URL(page.url()).origin}/ui/`;
    await expect(page.getByText("Scan this code with your phone's camera to open Factory. Sign in, open the Inbox and press its Notification settings button, then press Turn on.")).toBeVisible();
    await expect(page.getByText(phoneAddress, { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Copy address' })).toBeVisible();
    await expect(page.getByText('This address only works on this computer.', { exact: false })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Use a phone app instead' })).toBeVisible();
    await checkAndShoot(page, testInfo, 'secure-address');
  });

  test('the phone card shows a QR code of the address alone, with the address and Copy address as the fallback', async ({ page, context }, testInfo) => {
    const fixture = await runtime();
    await openNotifications(page, secureAddress(fixture), fixture.token);
    const origin = new URL(page.url()).origin;
    const phoneAddress = `${origin}/ui/`;
    await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
    const card = page.locator('section.notify-choice', { has: page.getByRole('heading', { name: 'On your phone' }) });
    await expect(card.getByText("Scan this code with your phone's camera to open Factory. Sign in, open the Inbox and press its Notification settings button, then press Turn on.", { exact: true })).toBeVisible();
    const code = card.getByRole('img', { name: 'QR code that opens Factory on your phone' });
    await expect(code).toBeVisible();

    // The drawn cells match the code for the address and nothing else, so no token or secret is in it.
    expect(await code.locator('path').getAttribute('d')).toBe(qrPath(phoneAddress));
    expect(phoneAddress).not.toContain(fixture.token);

    await expect(card.getByText('Or open this address on your phone:', { exact: true })).toBeVisible();
    await expect(card.getByText(phoneAddress, { exact: true })).toBeVisible();
    await card.getByRole('button', { name: 'Copy address' }).click();
    await expect(card.getByRole('button', { name: 'Copied' })).toBeVisible();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(phoneAddress);

    await page.setViewportSize({ width: 360, height: 780 });
    await checkLayout(page, 'secure-address-qr', 360);
    const box = await code.boundingBox();
    expect(box && box.width >= 160 && box.x >= 0 && box.x + box.width <= 360).toBe(true);

    // Two pictures of the card for review: 1280 light and 390 dark.
    const dir = process.env.PHONE_QR_SHOTS_DIR || join(testInfo.outputDir, 'phone-qr');
    await mkdir(dir, { recursive: true });
    for (const [width, colorScheme] of [[1280, 'light'], [390, 'dark']] as const) {
      await page.emulateMedia({ colorScheme });
      await page.setViewportSize({ width, height: 844 });
      await card.screenshot({ path: join(dir, `phone-qr-${colorScheme}-${width}.png`) });
    }
  });

  test('a secure address with a browser that has no push says the browser is the cause', async ({ page }, testInfo) => {
    await page.addInitScript(() => { delete (window as unknown as { PushManager?: unknown }).PushManager; });
    const fixture = await runtime();
    await openNotifications(page, secureAddress(fixture), fixture.token);
    // Notification exists but push does not, so alerts still work while this tab is open, and the page says so.
    await expect(page.getByText('Alerts show only while this tab is open in this browser.')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
    await expect(page.getByText('This address cannot send notifications', { exact: false })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Copy address' })).toHaveCount(0);
    await checkAndShoot(page, testInfo, 'no-push');
  });

  test.describe('from an iPhone', () => {
    test.use({ userAgent: iPhoneAgent, viewport: { width: 390, height: 844 } });

    test('the phone is the device in hand, so one card shows the Home Screen step and no phone address', async ({ page }, testInfo) => {
      // Without PushManager this iPhone tab cannot register push, so the Home Screen step is the next thing to do.
      await page.addInitScript(() => { delete (window as unknown as { PushManager?: unknown }).PushManager; });
      const fixture = await runtime();
      await openNotifications(page, secureAddress(fixture), fixture.token);
      await expect(page.getByRole('heading', { name: 'Notifications', exact: true })).toBeVisible();
      await expect(page.getByRole('heading', { name: 'On this device' })).toHaveCount(0);
      await expect(page.getByRole('heading', { name: 'On your phone' })).toBeVisible();
      await expect(page.getByText(homeScreenHint, { exact: false })).toHaveCount(1);
      await expect(page.getByRole('button', { name: 'Copy address' })).toHaveCount(0);
      await expect(page.getByText(`${new URL(page.url()).origin}/ui/`, { exact: true })).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Use a phone app instead' })).toBeVisible();
      await checkAndShoot(page, testInfo, 'iphone');
    });
  });
});
