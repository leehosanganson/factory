import { visitPage } from './navigation.js';
import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The server is mocked: this checks the words, the requests the page sends, and the
// layout. The mocked status reports the host of the link that was saved, as the server does.
type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string };

// reported replaces the host and service the mock returns after a save, to check how
// the page words a host the server reports as it was written, not normalised.
async function openNotifications(page: Page, reported?: { service: string; host: string }) {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  const posted: Record<string, string>[] = [];
  let saved: Status = { available: true, configured: false };
  await page.route('**/ui/api/v1/phone-alerts', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: saved });
    const body = JSON.parse(route.request().postData() || '{}') as Record<string, string>;
    posted.push(body);
    if (body.action === 'remove') saved = { available: true, configured: false };
    if (body.action === 'save') {
      const host = new URL(body.url!).hostname;
      saved = { available: true, configured: true, service: reported?.service ?? 'ntfy', host: reported?.host ?? host, saved_at: '2026-12-12T10:00:00Z' };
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

const ownServerLink = /^https:\/\/ntfy\.example\.com\/factory-[A-Za-z0-9_-]{22,}$/;

test('one tap with the public ntfy.sh default keeps the public warning in the card and the saved panel', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await expect(card.getByText('Anyone with the link can read these alerts, so they never name your request or notebook. They only say that work finished, needs your answer, or a dated note is due.')).toBeVisible();
  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  expect(posted[0]?.url).toMatch(/^https:\/\/ntfy\.sh\/factory-[A-Za-z0-9_-]{22,}$/);
  await expect(card.getByText('Alerts reach your phone anywhere it has internet. They go through the free public ntfy.sh service, so only someone with this link can read them, and they never name your request or notebook: they only say that work finished, needs your answer, or a dated note is due. For alerts that name the request, choose Change link and paste a Slack or Discord link.')).toBeVisible();
  await expect(card.getByText('Messages go through', { exact: false })).toHaveCount(0);
});

test('own server saves a random link on that host and says messages go through it', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  const form = card.getByRole('form', { name: 'Use my own ntfy server' });
  await expect(form.getByLabel('Server address')).toBeFocused();
  await expect(form).toContainText('Your own ntfy server is one you or your IT team run, instead of the public ntfy.sh service. Most people do not need one.');
  await form.getByLabel('Server address').fill('https://ntfy.example.com');
  await form.getByRole('button', { name: 'Save and send a test' }).click();

  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved. A test alert was sent. Check your phone or chat.' })).toBeVisible();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  expect(posted[0]?.action).toBe('save');
  expect(posted[0]?.url).toMatch(ownServerLink);
  expect(posted[1]).toEqual({ action: 'test' });
  await expect(card.getByText('Messages go through your own ntfy server (ntfy.example.com), not the public ntfy.sh service, so they name your request. Keep the link private.')).toBeVisible();
  await expect(card.getByText('Alerts go through the public ntfy.sh service', { exact: false })).toHaveCount(0);
});

test('an address that is not a plain server address gets a plain error and nothing is saved', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  const form = card.getByRole('form', { name: 'Use my own ntfy server' });
  const needsServer = 'Enter the address of your ntfy server. It starts with https://, like https://ntfy.example.com.';
  const onlyServer = 'Enter only the server address, like https://ntfy.example.com. Leave out anything after the address.';
  const cases: [string, string][] = [
    ['ntfy.example.com', needsServer],
    ['ftp://ntfy.example.com', needsServer],
    ['https://ntfy.example.com/my-topic', onlyServer],
    ['https://ntfy.example.com/?x=1', onlyServer],
    ['https://ntfy.example.com/#top', onlyServer],
    ['https://user:secret@ntfy.example.com', onlyServer],
  ];
  for (const [address, message] of cases) {
    await form.getByLabel('Server address').fill(address);
    await form.getByRole('button', { name: 'Save and send a test' }).click();
    await expect(form.locator('[data-message="error"]')).toHaveText(message);
  }
  expect(posted).toEqual([]);
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toHaveCount(0);
});

const publicWarning = 'Alerts reach your phone anywhere it has internet. They go through the free public ntfy.sh service, so only someone with this link can read them, and they never name your request or notebook: they only say that work finished, needs your answer, or a dated note is due. For alerts that name the request, choose Change link and paste a Slack or Discord link.';

// The server may report the host as it was written. The saved panel must word it truthfully, and a bare IP
// address, which means nothing to a person, is not shown.
const savedPrivacy: [string, { service: string; host: string }, string][] = [
  ['upper-case NTFY.SH', { service: 'ntfy', host: 'NTFY.SH' }, publicWarning],
  ['ntfy.sh with a trailing dot', { service: 'ntfy', host: 'ntfy.sh.' }, publicWarning],
  ['a name under ntfy.sh', { service: 'ntfy', host: 'Push.NTFY.sh' }, publicWarning],
  ['a host outside ASCII that a browser turns into ntfy.sh', { service: 'ntfy', host: 'ｎｔｆｙ.sh' }, publicWarning],
  ['ntfy.sh.evil.com', { service: 'ntfy', host: 'ntfy.sh.evil.com' }, 'Messages go through your own ntfy server (ntfy.sh.evil.com), not the public ntfy.sh service, so they name your request. Keep the link private.'],
  ['a host with a port', { service: 'ntfy', host: 'ntfy.example.com:8443' }, 'Messages go through your own ntfy server (ntfy.example.com:8443), not the public ntfy.sh service, so they name your request. Keep the link private.'],
  ['a bare public IP address', { service: 'ntfy', host: '203.0.113.7:8080' }, 'Messages go through your own ntfy server on your network, not the public ntfy.sh service, so they name your request. Keep the link private.'],
  ['a private IPv6 address', { service: 'ntfy', host: 'fd00::1' }, 'Messages go through your own ntfy server on your network, not the public ntfy.sh service, so they name your request. Keep the link private. Your phone must be on the same network as this server, or reach it another way, to get alerts.'],
  ['a Slack webhook', { service: 'slack', host: 'hooks.slack.com' }, 'Messages go through Slack and name your request. Keep the link private.'],
  ['a Discord webhook', { service: 'discord', host: 'discord.com' }, 'Messages go through Discord and name your request. Keep the link private.'],
];

for (const [name, reported, expected] of savedPrivacy) {
  test(`the saved panel words the privacy line for ${name}`, async ({ page }) => {
    await openNotifications(page, reported);
    const card = phoneCard(page);
    await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
    await expect(card.getByText('Phone alerts are on:', { exact: false })).toBeVisible();
    await expect(card.locator('p.phone-alerts-privacy')).toHaveText(expected);
  });
}

test('an upper-case own-server address is accepted and saved in lower case', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('HTTPS://NTFY.Example.COM');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByText('Messages go through your own ntfy server (ntfy.example.com), not the public ntfy.sh service, so they name your request. Keep the link private.')).toBeVisible();
  expect(posted[0]?.url).toMatch(ownServerLink);
});

test('a trailing dot on ntfy.sh is the public service, so the public warning applies', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://ntfy.sh./');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByText(publicWarning)).toBeVisible();
  expect(posted[0]?.url).toMatch(/^https:\/\/ntfy\.sh\/factory-[A-Za-z0-9_-]{22,}$/);
});

test('the own-server form open state, empty and with each error, at both widths and both colour schemes', async ({ page }, testInfo) => {
  const dir = process.env.PHONE_SHOTS_DIR || join(testInfo.outputDir, 'phone');
  await mkdir(dir, { recursive: true });
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  const form = card.getByRole('form', { name: 'Use my own ntfy server' });
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await card.screenshot({ path: join(dir, `own-server-form-${scheme}-${width}.png`) });
    }
  }
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await form.getByLabel('Server address').fill('ftp://ntfy.example.com');
      await form.getByRole('button', { name: 'Save and send a test' }).click();
      await expect(form.locator('[data-message="error"]')).toHaveText('Enter the address of your ntfy server. It starts with https://, like https://ntfy.example.com.');
      await card.screenshot({ path: join(dir, `own-server-error-scheme-${scheme}-${width}.png`) });
      await form.getByLabel('Server address').fill('https://ntfy.example.com/my-topic');
      await form.getByRole('button', { name: 'Save and send a test' }).click();
      await expect(form.locator('[data-message="error"]')).toHaveText('Enter only the server address, like https://ntfy.example.com. Leave out anything after the address.');
      await card.screenshot({ path: join(dir, `own-server-error-path-${scheme}-${width}.png`) });
    }
  }
  expect(posted).toEqual([]);
});

test('the one-tap card and the own-server saved panel, at both widths and both colour schemes', async ({ page }, testInfo) => {
  const dir = process.env.PHONE_SHOTS_DIR || join(testInfo.outputDir, 'phone');
  await mkdir(dir, { recursive: true });
  await openNotifications(page);
  const card = phoneCard(page);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await card.screenshot({ path: join(dir, `own-server-before-${scheme}-${width}.png`) });
    }
  }
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://ntfy.example.com');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `after own-server save at ${width}px`).toBeLessThanOrEqual(0);
      await card.screenshot({ path: join(dir, `own-server-after-${scheme}-${width}.png`) });
    }
  }
});

const privateNetworkLine = 'Your phone must be on the same network as this server, or reach it another way, to get alerts.';

test('a private-address own server says the phone must be on the same network', async ({ page }) => {
  const posted = await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://172.25.0.2');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  expect(posted[0]?.url).toMatch(/^https:\/\/172\.25\.0\.2\/factory-[A-Za-z0-9_-]{22,}$/);
  await expect(card.locator('p.phone-alerts-privacy')).toHaveText(`Messages go through your own ntfy server on your network, not the public ntfy.sh service, so they name your request. Keep the link private. ${privateNetworkLine}`);
});

test('a private named own server keeps its name and says the phone must be on the same network', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://ntfy.home.internal');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await expect(card.locator('p.phone-alerts-privacy')).toHaveText(`Messages go through your own ntfy server (ntfy.home.internal), not the public ntfy.sh service, so they name your request. Keep the link private. ${privateNetworkLine}`);
});

test('a public own-server hostname does not say the phone must be on the same network', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://ntfy.example.com');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await expect(card.getByText('Messages go through your own ntfy server (ntfy.example.com), not the public ntfy.sh service, so they name your request. Keep the link private.', { exact: true })).toBeVisible();
  await expect(card.getByText('same network', { exact: false })).toHaveCount(0);
});

test('after setup, Send a test is the filled primary button and the others are secondary', async ({ page }) => {
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'Set up with ntfy.sh' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  const primary = card.getByRole('button', { name: 'Send a test', exact: true });
  const change = card.getByRole('button', { name: 'Change link', exact: true });
  const off = card.getByRole('button', { name: 'Turn off', exact: true });
  await expect(primary).not.toHaveClass(/secondary/);
  await expect(change).toHaveClass(/secondary/);
  await expect(off).toHaveClass(/secondary/);
  // Read the fills until any colour transition settles, so a mid-fade frame does not fail the check.
  await expect(async () => {
    const fills = await card.locator('.phone-alerts-links button').evaluateAll((buttons) => buttons.map((b) => getComputedStyle(b).backgroundColor));
    expect(fills[0]).not.toBe(fills[1]);
    expect(fills[1]).toBe(fills[2]);
  }).toPass({ timeout: 5_000 });
  // The buttons come before the privacy note, so the next step is not pushed down by the warning.
  const buttonsBox = await card.locator('.phone-alerts-links').boundingBox();
  const privacyBox = await card.locator('p.phone-alerts-privacy').boundingBox();
  expect(buttonsBox && privacyBox && buttonsBox.y < privacyBox.y).toBe(true);
});

test('the own-server saved state, blurred, at both widths and both colour schemes', async ({ page }) => {
  const dir = process.env.PHONE_SHOTS_DIR || join(process.cwd(), '..', '.local', 'alert-clarity-shots');
  await mkdir(dir, { recursive: true });
  await openNotifications(page);
  const card = phoneCard(page);
  await card.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  await card.getByLabel('Server address').fill('https://172.25.0.2');
  await card.getByRole('button', { name: 'Save and send a test' }).click();
  await expect(card.getByRole('img', { name: 'QR code for the ntfy app' })).toBeVisible();
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 844 });
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `own-server saved at ${width}px`).toBeLessThanOrEqual(0);
      await card.screenshot({ path: join(dir, `own-server-private-${scheme}-${width}.png`) });
    }
  }
});
