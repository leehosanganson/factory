import { expect, test } from '@playwright/test';
import type { Page, TestInfo } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// Chromium resolves factory.test to the local server, so the page is at a
// secure, non-loopback address that a phone could also open. The page is HTTPS.
test.use({ launchOptions: { ...(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE } : {}), args: ['--host-resolver-rules=MAP factory.test 127.0.0.1'] } });

const iPhoneAgent ='Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1';
const phoneAlertsStatus = { available: true, configured: false };

async function runtime() {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// openRequests signs in at the given address and waits for the Requests board.
// The phone alerts endpoint is stubbed so the operator fallback always shows.
async function openRequests(page: Page, address: string, token: string) {
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: phoneAlertsStatus });
    return route.fulfill({ json: { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-10T10:00:00Z' } });
  });
  await page.goto(address);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

// checkLayout asserts the phone-width rules (no sideways scroll, 44px controls)
// and saves a screenshot of the state at 1280 and 390 pixels wide.
async function checkAndShoot(page: Page, testInfo: TestInfo, state: string) {
  const dir = process.env.PHONE_SHOTS_DIR || join(testInfo.outputDir, 'phone');
  await mkdir(dir, { recursive: true });
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow, `${state} at ${width}px scrolls sideways`).toBeLessThanOrEqual(0);
    const buttons = page.locator('.notify button');
    const count = await buttons.count();
    for (let i = 0; i < count; i += 1) {
      const box = await buttons.nth(i).boundingBox();
      expect(box?.height ?? 0, `${state} button ${i} at ${width}px`).toBeGreaterThanOrEqual(44);
    }
    await page.screenshot({ path: join(dir, `${state}-${width}.png`), fullPage: false });
  }
}

test.describe('notifications on this computer (localhost)', () => {
  test('the default address says it only works on this computer and offers the phone app', async ({ page }, testInfo) => {
    const fixture = await runtime();
    await openRequests(page, fixture.url, fixture.token);
    await expect(page.getByRole('heading', { name: 'On this computer' })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'On your phone' })).toBeVisible();
    await expect(page.getByText('This address only works on this computer. To get notifications on your phone, open Factory from the phone at a secure address your phone trusts, or use a phone app instead.')).toBeVisible();
    await expect(page.getByRole('link', { name: 'How to set this up' })).toHaveAttribute('href', /#notifications-on-your-phone$/);
    await expect(page.getByRole('button', { name: 'Copy address' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Notify me when work finishes' })).toBeVisible();
    await checkAndShoot(page, testInfo, 'localhost');
  });

  test('the phone app fallback still opens its form and saves a link', async ({ page }, testInfo) => {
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
    await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();

    await page.getByRole('button', { name: 'Use a phone app instead (ntfy, Slack or Discord)' }).click();
    const form = page.getByRole('form', { name: 'Send alerts to your phone or chat' });
    await expect(form.getByLabel('Alert link')).toBeFocused();
    await expect(form.getByRole('listitem')).toHaveCount(3);
    await form.getByLabel('Alert link').fill('https://ntfy.sh/my-hard-to-guess-topic');
    await form.getByRole('button', { name: 'Save and send a test' }).click();
    await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
    expect(posted[0]).toEqual({ action: 'save', url: 'https://ntfy.sh/my-hard-to-guess-topic', origin: new URL(page.url()).origin });
    await checkAndShoot(page, testInfo, 'phone-app-fallback');
  });
});

test.describe('notifications from a secure address that is not this computer', () => {
  test('a phone can open this address, so the page says what to do there', async ({ page }, testInfo) => {
    const fixture = await runtime();
    const address = fixture.url.replace('127.0.0.1', 'factory.test');
    await openRequests(page, address, fixture.token);
    const phoneAddress = `${new URL(page.url()).origin}/ui/`;
    await expect(page.getByText('Open this page on your phone, sign in, then press Notify me when work finishes.')).toBeVisible();
    await expect(page.getByText(phoneAddress, { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Copy address' })).toBeVisible();
    await expect(page.getByText('This address only works on this computer.', { exact: false })).toHaveCount(0);
    await expect(page.getByText('On iPhone or iPad, add Factory to your Home Screen first', { exact: false })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Use a phone app instead (ntfy, Slack or Discord)' })).toBeVisible();
    await checkAndShoot(page, testInfo, 'secure-address');
  });

  test.describe('from an iPhone', () => {
    test.use({ userAgent: iPhoneAgent, viewport: { width: 390, height: 844 } });

    test('the Home Screen step is shown before the phone steps', async ({ page }, testInfo) => {
      const fixture = await runtime();
      const address = fixture.url.replace('127.0.0.1', 'factory.test');
      await openRequests(page, address, fixture.token);
      await expect(page.getByText('On iPhone or iPad, add Factory to your Home Screen first: tap Share, then Add to Home Screen.', { exact: false })).toBeVisible();
      await expect(page.getByText('Open this page on your phone, sign in, then press Notify me when work finishes.')).toBeVisible();
      await checkAndShoot(page, testInfo, 'iphone');
    });
  });
});
