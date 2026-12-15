import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';
import { checkScreen, cropScreen } from './notebook-screens.js';

// At a loopback address the phone card offers the choices whose alerts name the request first, and the
// public ntfy.sh quick setup after them, with its warning shown before it is chosen. The server is mocked:
// this checks the order, the words and the layout, and no message is sent anywhere.
type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string };

const shots = process.env.PHONE_SHOTS_DIR || join(process.cwd(), '..', '.local', 'private-alerts-shots');

async function openNotifications(page: Page) {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const posted: Record<string, string>[] = [];
  let saved: Status = { available: true, configured: false };
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: saved });
    const body = JSON.parse(route.request().postData() || '{}') as Record<string, string>;
    posted.push(body);
    if (body.action === 'save') saved = { available: true, configured: true, service: 'ntfy', host: new URL(body.url!).hostname, saved_at: '2026-12-14T10:00:00Z' };
    return route.fulfill({ json: saved });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await visitPage(page, 'Notifications');
  return posted;
}

function phoneCard(page: Page): Locator {
  return page.locator('section.notify-choice', { has: page.getByRole('heading', { name: 'On your phone' }) });
}

const lead = 'Choose where Factory sends alerts when your requests finish. Alerts sent to Slack, Discord or your own ntfy server name your request.';
const publicTitle = 'Quick setup through the public ntfy.sh service';
const publicWarning = 'Anyone with the link can read these alerts, so they never name your request or notebook. They only say that work finished, needs your answer, or a dated note is due.';
const publicHow = 'Factory makes a hard-to-guess link, saves it, and shows a code to scan with the free ntfy app.';

test('the private choices come first and the public ntfy.sh setup comes after its warning', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await expect(card.getByText(lead, { exact: true })).toBeVisible();
  const names = await card.getByRole('button').allTextContents();
  expect(names.slice(0, 4)).toEqual(['Slack', 'Discord', 'My own ntfy server', 'Set up with ntfy.sh']);
  for (const name of ['Slack', 'Discord', 'My own ntfy server']) {
    await expect(card.getByRole('button', { name, exact: true })).toHaveAttribute('aria-expanded', 'false');
  }

  // The warning is on screen before the public choice is pressed, and sits above its button.
  const title = card.getByText(publicTitle, { exact: true });
  const warning = card.getByText(publicWarning, { exact: true });
  const quick = card.getByRole('button', { name: 'Set up with ntfy.sh', exact: true });
  await expect(title).toBeVisible();
  await expect(warning).toBeVisible();
  await expect(warning).toHaveClass(/phone-alerts-privacy/);
  await expect(warning).not.toHaveClass(/calm/);
  await expect(card.getByText(publicHow, { exact: true })).toBeVisible();
  await expect(quick).toHaveClass(/secondary/);
  const slackBox = await card.getByRole('button', { name: 'Slack', exact: true }).boundingBox();
  const titleBox = await title.boundingBox();
  const warningBox = await warning.boundingBox();
  const quickBox = await quick.boundingBox();
  expect(slackBox && titleBox && slackBox.y < titleBox.y).toBe(true);
  expect(warningBox && quickBox && warningBox.y < quickBox.y).toBe(true);
  expect(posted).toEqual([]);
});

test('the card closed and with each choice open, at 1280 light and 390 dark', async ({ page }) => {
  test.setTimeout(90_000);
  await openNotifications(page);
  const card = phoneCard(page);
  const scope = '.notify-choice[aria-labelledby="notify-computer"]';
  await checkScreen(page, 'alerts-closed', { tap: false, scope, dir: shots, dark: true });
  await cropScreen(page, card, 'alerts-closed', { dir: shots, dark: true });
  for (const [name, form, state] of [['Slack', 'Send alerts to Slack', 'alerts-slack'], ['Discord', 'Send alerts to Discord', 'alerts-discord'], ['My own ntfy server', 'Use my own ntfy server', 'alerts-own-server']] as const) {
    await card.getByRole('button', { name, exact: true }).click();
    await expect(card.getByRole('form', { name: form })).toBeVisible();
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    await checkScreen(page, state, { tap: false, scope, dir: shots, dark: true });
    await cropScreen(page, card, state, { dir: shots, dark: true });
  }
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByRole('button', { name: 'Set up with ntfy.sh', exact: true }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await checkScreen(page, 'alerts-ntfy-sh', { tap: false, scope, dir: shots, dark: true });
  await cropScreen(page, card, 'alerts-ntfy-sh', { dir: shots, dark: true });
});
