import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// The server is mocked: this checks the words, the requests the page sends, and the
// layout. The mocked status reports the service and host of the link that was saved, as the server does.
type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string };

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
    if (body.action === 'remove') saved = { available: true, configured: false };
    if (body.action === 'save') {
      const url = new URL(body.url!);
      const host = url.hostname.toLowerCase();
      const service = host === 'hooks.slack.com' ? 'slack' : url.pathname.startsWith('/api/webhooks/') && (host === 'discord.com' || host === 'discordapp.com') ? 'discord' : 'ntfy';
      saved = { available: true, configured: true, service, host, saved_at: '2026-12-12T10:00:00Z' };
    }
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

const slackLink = 'https://hooks.slack.com/services/T000/B000/XXXXXXXXXXXXXXXX';
const discordLink = 'https://discord.com/api/webhooks/123456789012345678/abcDEF_ghiJKL-mnoPQR';
const hintText = 'This is not a Slack or Discord link. Slack links start with https://hooks.slack.com/ and Discord links start with https://discord.com/api/webhooks/. Factory saves any other https link as a private alert link for the ntfy app.';
const slackStep = 'In Slack, add the Incoming Webhooks app to a channel, then copy its Webhook URL (the address that lets Factory post messages to that channel). It starts with https://hooks.slack.com/.';
const discordStep = 'In Discord, open the channel\'s settings, choose Integrations, then Webhooks, create one and press Copy Webhook URL (the address that lets Factory post messages to that channel). It starts with https://discord.com/api/webhooks/.';
const keepPrivate = 'Keep the link private. Anyone who has it can post to that channel. Factory stores it encrypted and does not show it again.';

test('the Slack form opens with its lead, its step, the privacy line, and focus on the field', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Slack', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Slack' });
  await expect(form.getByLabel('Slack link')).toBeFocused();
  await expect(form.getByText('Alerts name your request or notebook, and reach you anywhere you use Slack.', { exact: true })).toBeVisible();
  await expect(form.getByText(slackStep, { exact: true })).toBeVisible();
  await expect(form.getByText(keepPrivate, { exact: true })).toBeVisible();
  await expect(form).not.toContainText('Discord:');
});

test('the Discord form opens with its own step and label', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Discord', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Discord' });
  await expect(form.getByLabel('Discord link')).toBeFocused();
  await expect(form.getByText('Alerts name your request or notebook, and reach you anywhere you use Discord.', { exact: true })).toBeVisible();
  await expect(form.getByText(discordStep, { exact: true })).toBeVisible();
  await expect(form.getByText(keepPrivate, { exact: true })).toBeVisible();
});

test('Cancel closes the form and returns focus to the choice that opened it', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  const button = card.getByRole('button', { name: 'Discord', exact: true });
  await button.click();
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  await card.getByRole('form', { name: 'Send alerts to Discord' }).getByRole('button', { name: 'Cancel' }).click();
  await expect(card.getByRole('form', { name: 'Send alerts to Discord' })).toHaveCount(0);
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-expanded', 'false');
  expect(posted).toEqual([]);
});

test('only one form is open at a time', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Slack', exact: true }).click();
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await expect(card.getByRole('form', { name: 'Send alerts to Slack' })).toHaveCount(0);
  await expect(card.getByRole('form', { name: 'Use my own ntfy server' })).toBeVisible();
  await expect(card.locator('form')).toHaveCount(1);
  await expect(card.getByText('Quick setup through the public ntfy.sh service')).toHaveCount(0);
});

test('an empty webhook field gets a plain message and nothing is saved', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Slack', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Slack' });
  await form.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(form.getByRole('alert')).toHaveText('Paste the link Slack gave you. It starts with https://hooks.slack.com/.');
  await expect(form.getByLabel('Slack link')).toBeFocused();
  expect(posted).toEqual([]);
});

test('a Slack webhook link is saved through the same endpoint, then a test is sent, and the panel names Slack', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Slack', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Slack' });
  await form.getByLabel('Slack link').fill(slackLink);
  await expect(page.locator('#chat-webhook-hint')).toBeEmpty();
  await form.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  expect(posted[0]).toEqual({ action: 'save', url: slackLink, origin: new URL(page.url()).origin, time_zone: await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone) });
  expect(posted[1]).toEqual({ action: 'test' });
  await expect(card.getByText('Messages go through Slack and name your request. Keep the link private.', { exact: true })).toBeVisible();
});

test('a Discord webhook link is saved through the same endpoint and the panel names Discord', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Discord', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Discord' });
  await form.getByLabel('Discord link').fill(discordLink);
  await expect(page.locator('#chat-webhook-hint')).toBeEmpty();
  await form.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  expect(posted[0]).toEqual({ action: 'save', url: discordLink, origin: new URL(page.url()).origin, time_zone: await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone) });
  expect(posted[1]).toEqual({ action: 'test' });
  await expect(card.getByText('Messages go through Discord and name your request. Keep the link private.', { exact: true })).toBeVisible();
});

test('a link that is neither a Slack nor a Discord webhook gets the hint, and the hint clears when a webhook is pasted', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Discord', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Discord' });
  await form.getByLabel('Discord link').fill('https://chat.example.com/hooks/abc');
  await expect(form.getByText(hintText)).toBeVisible();
  await form.getByLabel('Discord link').fill('https://discordapp.com/api/webhooks/1/abc');
  await expect(form.getByText(hintText)).toHaveCount(0);
});

test('the Slack form, open and with the hint, at both widths and both colour schemes', async ({ page }) => {
  const dir = process.env.PHONE_SHOTS_DIR || join(process.cwd(), '..', '.local', 'alerts-chat-shots');
  await mkdir(dir, { recursive: true });
  await openNotifications(page);
  const card = phoneCard(page);
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await card.screenshot({ path: join(dir, `chat-closed-light-${width}.png`) });
  }
  await card.getByRole('button', { name: 'Slack', exact: true }).click();
  const form = card.getByRole('form', { name: 'Send alerts to Slack' });
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `chat form at ${width}px`).toBeLessThanOrEqual(0);
      await card.screenshot({ path: join(dir, `chat-form-${scheme}-${width}.png`) });
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await form.getByLabel('Slack link').fill('https://chat.example.com/hooks/abc');
  await expect(form.getByText(hintText)).toBeVisible();
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await card.screenshot({ path: join(dir, `chat-hint-light-${width}.png`) });
  }
});
