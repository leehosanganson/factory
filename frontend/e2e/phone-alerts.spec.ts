import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string; last_failure?: string; last_failure_at?: string };

// The server is mocked: this checks the words and the requests the page sends.
async function openNotifications(page: Page, initial: Status, onPost: (body: Record<string, string>) => { status?: number; json: object }) {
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
  const loaded = page.waitForResponse('**/ui/api/v1/phone-alerts');
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notifications');
  await loaded;
  return posted;
}

// Screenshots of the saved panel are taken only when this is set.
const shots = process.env.DATED_REMINDERS_SHOT_DIR;
const reminderLine = 'Factory also reminds your phone on the day a notebook line is dated, at 8:00 in the morning or at the time you add. To date a line, type @ and the date (year-month-day), like @2026-12-18. To choose the time, add it after a space, like @2026-12-18 14:30.';

test.use({ timezoneId: 'Australia/Sydney' });

const on: Status = { available: true, configured: true, service: 'ntfy', host: 'ntfy.sh', saved_at: '2026-12-08T10:00:00Z' };

test('an operator saves a phone alert link, gets a test, and can turn it off', async ({ page }, testInfo) => {
  const posted = await openNotifications(page, { available: true, configured: false }, (body) => {
    if (body.action === 'remove') return { json: { available: true, configured: false } };
    return { json: on };
  });
  await page.getByRole('button', { name: 'Use a phone app instead' }).click();
  const form = page.getByRole('form', { name: 'Send alerts to your phone or chat' });
  await expect(form.getByLabel('Alert link')).toBeFocused();
  await expect(form).toContainText('ntfy is a free app that shows Factory\'s messages on your phone.');
  await expect(form.getByRole('listitem')).toHaveCount(3);
  await expect(form).toContainText('Keep the link private.');
  await page.screenshot({ path: testInfo.outputPath('phone-alerts-form.png'), fullPage: false });
  await form.getByLabel('Alert link').fill('https://ntfy.sh/my-hard-to-guess-topic');
  await form.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  await expect(page.getByText('Phone alerts are on: when one of your requests finishes, Factory sends a message to your phone or chat app, even when no Factory tab is open.')).toBeVisible();
  await expect(page.getByText(reminderLine, { exact: true })).toBeVisible();
  expect(posted[0]).toEqual({ action: 'save', url: 'https://ntfy.sh/my-hard-to-guess-topic', origin: new URL(page.url()).origin, time_zone: 'Australia/Sydney' });
  expect(posted[1]).toEqual({ action: 'test' });
  await page.screenshot({ path: testInfo.outputPath('phone-alerts-on.png'), fullPage: false });
  if (shots) {
    await checkScreen(page, 'reminder-line', { tap: false, scope: '.notify-choice[aria-labelledby="notify-computer"]', dir: shots, dark: true });
    await cropScreen(page, page.locator('.phone-alerts-saved'), 'reminder-line', { dir: shots, dark: true });
  }

  await page.getByRole('button', { name: 'Turn off', exact: true }).last().click();
  await expect(page.getByRole('status').filter({ hasText: 'Phone alerts are off.' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Use a phone app instead' })).toBeVisible();
});

test('a link that does not work is explained in plain words', async ({ page }) => {
  await openNotifications(page, { ...on, service: 'slack', host: 'hooks.slack.com', last_failure: 'The alert service did not accept the message (HTTP 404).', last_failure_at: '2026-12-08T11:00:00Z' }, (body) => {
    if (body.action === 'test') return { status: 502, json: { error: { code: 'phone_alert_failed', message: 'Factory could not reach the alert service.' } } };
    return { status: 400, json: { error: { code: 'invalid_alert_link', message: 'Paste a full link that starts with https:// or http://.' } } };
  });
  await expect(page.getByText('Factory sends a message to your phone or chat app', { exact: false })).toBeVisible();
  await expect(page.getByText(/The last alert was not sent \(.+\): The alert service did not accept the message \(HTTP 404\)\. Check the link, then use Send a test\./)).toBeVisible();
  await page.getByRole('button', { name: 'Send a test' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'The test alert was not sent: Factory could not reach the alert service.' })).toBeVisible();
  await page.getByRole('button', { name: 'Change link' }).click();
  await page.getByLabel('Alert link').fill('http://example.com/hook');
  await page.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'Paste a full link that starts with https:// or http://.' })).toBeVisible();
  await expect(page.getByRole('form', { name: 'Send alerts to your phone or chat' })).toBeVisible();
});

test('phone alerts stay hidden when the server cannot store a link', async ({ page }) => {
  await openNotifications(page, { available: false, configured: false }, () => ({ json: {} }));
  await expect(page.getByRole('button', { name: 'Use a phone app instead' })).toHaveCount(0);
});
