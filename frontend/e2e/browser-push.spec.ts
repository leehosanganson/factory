import { visitNotifications } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const publicKey = 'BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U';

async function runtime() {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function signIn(page: Page) {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  // Let the initial alert preferences load before enabling notifications. Otherwise the new setting can fold the controls away.
  const preferences = page.waitForResponse('**/ui/api/v1/phone-alerts');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitNotifications(page, false);
  await page.getByRole('region', { name: /On this device|Browser alerts/ }).getByRole('button', { name: 'Details' }).click();
  await preferences;
}

// The browser's push service cannot be reached from a test, so the page gets a
// stand-in registration that records what it is asked to do.
async function fakePush(page: Page) {
  await page.addInitScript(() => {
    const calls: string[] = [];
    let current: object | null = null;
    const subscription = {
      endpoint: 'https://fcm.googleapis.com/fcm/send/test-browser',
      options: { applicationServerKey: null as ArrayBuffer | null },
      toJSON: () => ({ endpoint: 'https://fcm.googleapis.com/fcm/send/test-browser', keys: { p256dh: 'p256dh-key', auth: 'auth-key' } }),
      unsubscribe: async () => { calls.push('unsubscribe'); current = null; return true; },
    };
    const registration = { pushManager: {
      getSubscription: async () => current,
      subscribe: async (options: { applicationServerKey: Uint8Array }) => { calls.push('subscribe'); subscription.options.applicationServerKey = options.applicationServerKey.buffer as ArrayBuffer; current = subscription; return subscription; },
    } };
    Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: {
      register: async (url: string, options: { scope: string }) => { calls.push(`register ${url} ${options.scope}`); return registration; },
      ready: Promise.resolve(registration),
      getRegistration: async () => registration,
    } });
    Object.defineProperty(window, 'PushManager', { configurable: true, value: function PushManager() {} });
    class FakeNotification {
      static permission: NotificationPermission = 'default';
      static async requestPermission() { FakeNotification.permission = 'granted'; return FakeNotification.permission; }
    }
    Object.defineProperty(window, 'Notification', { configurable: true, value: FakeNotification });
    Object.assign(window, { pushCalls: calls });
  });
}

test('turning notifications on also reaches this browser when Factory is closed', async ({ page }, testInfo) => {
  await fakePush(page);
  const posted: Record<string, unknown>[] = [];
  await page.route('**/ui/api/v1/browser-push', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { available: true, public_key: publicKey } });
    const body = JSON.parse(route.request().postData() || '{}');
    posted.push(body);
    return route.fulfill({ json: { available: true, public_key: publicKey, subscribed: body.action !== 'unsubscribe' } });
  });
  await signIn(page);
  await page.getByRole('button', { name: 'Notify me when work finishes' }).click();
  await expect(page.getByText('Notifications are on for this browser: you get one when a request finishes, even when Factory is closed.')).toBeVisible();
  expect(posted[0]).toEqual({ action: 'subscribe', origin: new URL(page.url()).origin, subscription: { endpoint: 'https://fcm.googleapis.com/fcm/send/test-browser', keys: { p256dh: 'p256dh-key', auth: 'auth-key' } } });
  // The first registration is the one every visit makes for the offline page.
  expect(await page.evaluate(() => (window as unknown as { pushCalls: string[] }).pushCalls)).toEqual(['register /ui/sw.js /ui/', 'register /ui/sw.js /ui/', 'subscribe']);

  await page.getByRole('button', { name: 'Send a test' }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'A test notification was sent to this browser.' })).toBeVisible();
  expect(posted[1]).toEqual({ action: 'test', endpoint: 'https://fcm.googleapis.com/fcm/send/test-browser' });
  await page.screenshot({ path: testInfo.outputPath('browser-push-on.png') });

  await page.getByRole('button', { name: 'Turn off' }).first().click();
  await expect(page.getByRole('button', { name: 'Notify me when work finishes' })).toBeVisible();
  expect(posted[2]).toEqual({ action: 'unsubscribe', endpoint: 'https://fcm.googleapis.com/fcm/send/test-browser' });
});

test('a server without browser push keeps notifications to open tabs and says so', async ({ page }) => {
  await fakePush(page);
  await page.route('**/ui/api/v1/browser-push', (route) => route.fulfill({ json: { available: false } }));
  await signIn(page);
  await page.getByRole('button', { name: 'Notify me when work finishes' }).click();
  await expect(page.getByText('You will get a notification when a request finishes or needs you, while Factory is open in a tab.')).toBeVisible();
});

test('a refused push subscription is explained in plain words', async ({ page }) => {
  await fakePush(page);
  await page.route('**/ui/api/v1/browser-push', (route) => route.request().method() !== 'POST'
    ? route.fulfill({ json: { available: true, public_key: publicKey } })
    : route.fulfill({ status: 400, json: { error: { code: 'invalid_push_subscription', message: "This browser's notification service is not supported. Use a recent Chrome, Edge, Firefox or Safari." } } }));
  await signIn(page);
  await page.getByRole('button', { name: 'Notify me when work finishes' }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: "Notifications when Factory is closed could not be turned on: This browser's notification service is not supported." })).toBeVisible();
});

test('an iPhone that has not added Factory to the Home Screen is told how', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'userAgent', { configurable: true, get: () => 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1' });
    for (const name of ['Notification', 'PushManager']) Reflect.deleteProperty(window, name);
  });
  await signIn(page);
  // This page is on localhost, which the phone cannot reach, so the address is the first thing to fix.
  await expect(page.getByText('This address only works on this computer', { exact: false }).first()).toBeVisible();
  await expect(page.getByText('On iPhone or iPad, add Factory to your Home Screen first', { exact: false })).toHaveCount(0);
});

test('turning off stops this browser even when the server cannot be told', async ({ page }) => {
  await fakePush(page);
  await page.route('**/ui/api/v1/browser-push', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { available: true, public_key: publicKey } });
    const body = JSON.parse(route.request().postData() || '{}');
    if (body.action === 'unsubscribe') return route.fulfill({ status: 500, json: { error: { message: 'Server error.' } } });
    return route.fulfill({ json: { available: true, public_key: publicKey, subscribed: true } });
  });
  await signIn(page);
  await page.getByRole('button', { name: 'Notify me when work finishes' }).click();
  await expect(page.getByText('Notifications are on for this browser: you get one when a request finishes, even when Factory is closed.')).toBeVisible();
  await page.getByRole('button', { name: 'Turn off' }).first().click();
  await expect(page.getByRole('button', { name: 'Notify me when work finishes' })).toBeVisible();
  await expect.poll(() => page.evaluate(() => (window as unknown as { pushCalls: string[] }).pushCalls)).toEqual(['register /ui/sw.js /ui/', 'register /ui/sw.js /ui/', 'subscribe', 'unsubscribe']);
});
