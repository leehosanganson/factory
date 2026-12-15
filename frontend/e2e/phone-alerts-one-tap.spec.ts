import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// The one-tap setup runs at a loopback address, where a phone cannot reach the page.
// The server is mocked: this checks the words, the requests the page sends, and the
// layout, not the ntfy service itself.
const linkStatus = { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-10T10:00:00Z' };
const topicPattern = /^https:\/\/ntfy\.sh\/factory-[A-Za-z0-9_-]{22,}$/;

async function openNotifications(page: Page, onPost: (body: Record<string, string>) => { status?: number; json: object }, initial = { available: true, configured: false }) {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const posted: Record<string, string>[] = [];
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: initial });
    const body = JSON.parse(route.request().postData() || '{}');
    posted.push(body);
    const reply = onPost(body);
    return route.fulfill({ status: reply.status ?? 200, json: reply.json });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notifications');
  return { posted, token: fixture.token };
}

function phoneCard(page: Page): Locator {
  return page.locator('section.notify-choice', { has: page.getByRole('heading', { name: 'On your phone' }) });
}

function topicFrom(url: string | undefined) {
  return String(url).replace('https://ntfy.sh/', '');
}

// A setup that the server accepts: the first save stores the link and the test succeeds.
function acceptSetup(body: Record<string, string>) {
  if (body.action === 'remove') return { json: { available: true, configured: false } };
  return { json: linkStatus };
}

test('one tap saves a random ntfy link, sends a test, and shows the code to scan', async ({ page }) => {
  const { posted } = await openNotifications(page, acceptSetup);
  const card = phoneCard(page);
  await expect(card.getByRole('button', { name: 'Set up with ntfy.sh' })).toBeVisible();
  await expect(card).toContainText('Anyone with the link can read these alerts, so they never name your request or notebook. They only say that work finished, needs your answer, or a dated note is due.');
  await expect(card.locator('.phone-alerts-privacy')).not.toHaveClass(/calm/);

  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();

  await expect(card.getByText('Install the free ntfy app on your phone. Scan this code with your phone\'s camera, or copy the link, then add it in the app. A test message is waiting.')).toBeVisible();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await expect(card.getByRole('button', { name: 'Copy' })).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  expect(posted[0]?.action).toBe('save');
  expect(posted[0]?.url).toMatch(topicPattern);
  expect(posted[0]?.origin).toBe(new URL(page.url()).origin);
  expect(posted[1]).toEqual({ action: 'test' });
  await expect(card.getByText(posted[0]!.url!, { exact: true })).toBeVisible();
});

test('each setup gets a new random topic that is not reused', async ({ page }) => {
  const { posted } = await openNotifications(page, acceptSetup);
  const card = phoneCard(page);

  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await card.getByRole('button', { name: 'Turn off' }).click();
  await expect(card.getByRole('button', { name: 'Set up with ntfy.sh' })).toBeVisible();

  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();

  const first = topicFrom(posted.find((body) => body.action === 'save')?.url);
  const second = topicFrom(posted.filter((body) => body.action === 'save')[1]?.url);
  expect(first).toMatch(/^factory-[A-Za-z0-9_-]{22,}$/);
  expect(second).toMatch(/^factory-[A-Za-z0-9_-]{22,}$/);
  expect(second).not.toBe(first);
});

test('the topic is shown only after setup, not after a reload', async ({ page }) => {
  const status = { available: true, configured: false };
  const { posted } = await openNotifications(page, (body) => {
    if (body.action === 'save') Object.assign(status, linkStatus);
    return { json: { ...status } };
  }, status);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  const url = posted[0]!.url!;

  // The session cookie keeps the operator signed in across the reload. The sign-in form
  // shows only until that session is read, so wait for the dashboard rather than typing into it.
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Notifications', exact: true })).toBeVisible();
  await expect(page.getByText('Alerts are on: your phone (ntfy app).', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Change alerts' }).click();
  await expect(phoneCard(page).getByText('Phone alerts are on:', { exact: false })).toBeVisible();
  await expect(page.getByRole('img', { name: 'QR code for the ntfy app' })).toHaveCount(0);
  await expect(page.getByText(url, { exact: false })).toHaveCount(0);
});

test('the other ways stay reachable: the secure-address note, the paste form, and the how-to button', async ({ page }) => {
  const { posted } = await openNotifications(page, () => ({ json: linkStatus }));
  const card = phoneCard(page);
  await expect(card.getByText('This address only works on this computer, so a phone cannot reach it for notifications.', { exact: false })).toBeVisible();
  await expect(card.getByText('Other ways')).toBeVisible();
  await expect(card.getByRole('button', { name: 'How to set this up' })).toBeVisible();

  await page.getByRole('button', { name: 'Use a phone app instead' }).click();
  const form = page.getByRole('form', { name: 'Send alerts to your phone or chat' });
  await expect(form.getByLabel('Alert link')).toBeFocused();
  await form.getByLabel('Alert link').fill('https://hooks.slack.com/services/T000/B000/XXXX');
  await form.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  expect(posted[0]).toEqual({ action: 'save', url: 'https://hooks.slack.com/services/T000/B000/XXXX', origin: new URL(page.url()).origin, time_zone: await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone) });
});

test('a save that the server refuses says so and shows no code', async ({ page }) => {
  await openNotifications(page, () => ({ status: 500, json: { error: { code: 'phone_alerts_unavailable', message: 'Factory could not save the alert link.' } } }));
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'Factory could not save the alert link.' })).toBeVisible();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toHaveCount(0);
  await expect(card.getByRole('button', { name: 'Set up with ntfy.sh' })).toBeVisible();
});

test('the one-tap card before and after setup, at both widths and both colour schemes', async ({ page }, testInfo) => {
  const dir = process.env.PHONE_SHOTS_DIR || join(testInfo.outputDir, 'phone');
  await mkdir(dir, { recursive: true });
  await openNotifications(page, acceptSetup);
  const card = phoneCard(page);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await card.screenshot({ path: join(dir, `one-tap-before-${scheme}-${width}.png`) });
    }
  }
  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `after setup at ${width}px`).toBeLessThanOrEqual(0);
      await card.screenshot({ path: join(dir, `one-tap-after-${scheme}-${width}.png`) });
    }
  }
});
