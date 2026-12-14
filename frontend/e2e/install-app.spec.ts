import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Teammates use Factory as the web app their team's server hosts. Browsers that can
// install it fire beforeinstallprompt; Factory then offers one "Install Factory"
// control. iPhone and iPad have no prompt, so Factory says how to add it instead.
const iPhoneAgent = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1';
const iPhoneLine = 'To install, tap Share, then Add to Home Screen.';

type InstallWindow = Window & { installPrompts: number; answerInstall: (outcome: 'accepted' | 'dismissed') => void };

async function runtime() {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

async function openSignIn(page: Page) {
  await page.goto((await runtime()).url);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
}

async function openSignedIn(page: Page) {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

// offerInstall fires the event a browser sends when Factory can be installed. Its
// prompt counts calls, and the person's answer waits until answerInstall is called.
async function offerInstall(page: Page) {
  await page.evaluate(() => {
    const target = window as unknown as InstallWindow;
    target.installPrompts = 0;
    const event = new Event('beforeinstallprompt', { cancelable: true }) as Event & { prompt: () => Promise<void>; userChoice: Promise<{ outcome: string; platform: string }> };
    event.prompt = async () => { target.installPrompts += 1; };
    event.userChoice = new Promise((resolve) => { target.answerInstall = (outcome) => resolve({ outcome, platform: 'web' }); });
    window.dispatchEvent(event);
  });
}

const installButton = (page: Page) => page.getByRole('button', { name: 'Install Factory' });
const prompts = (page: Page) => page.evaluate(() => (window as unknown as InstallWindow).installPrompts);

test.describe('in a browser that can install Factory', () => {
  test('the sign-in screen offers no install control until the browser offers to install', async ({ page }) => {
    await openSignIn(page);
    await page.waitForLoadState('load');
    await expect(installButton(page)).toHaveCount(0);
    await expect(page.getByText(iPhoneLine)).toHaveCount(0);
  });

  test('installing from the sign-in screen opens the browser prompt and hides the control once accepted', async ({ page }) => {
    await openSignIn(page);
    await offerInstall(page);
    await installButton(page).click();
    await expect.poll(() => prompts(page)).toBe(1);
    // The browser's own prompt is open; the control stays until the person answers.
    await expect(installButton(page)).toBeVisible();
    await page.evaluate(() => (window as unknown as InstallWindow).answerInstall('accepted'));
    await expect(installButton(page)).toHaveCount(0);
  });

  test('the control hides when Factory is installed some other way', async ({ page }) => {
    await openSignIn(page);
    await offerInstall(page);
    await expect(installButton(page)).toBeVisible();
    await page.evaluate(() => window.dispatchEvent(new Event('appinstalled')));
    await expect(installButton(page)).toHaveCount(0);
  });

  test('the signed-in app offers to install beside Sign out', async ({ page }) => {
    await openSignedIn(page);
    await expect(installButton(page)).toHaveCount(0);
    await offerInstall(page);
    const topbar = page.locator('header.topbar');
    await expect(topbar.getByRole('button', { name: 'Install Factory' })).toBeVisible();
    await expect(topbar.getByRole('button', { name: 'Sign out' })).toBeVisible();
    await installButton(page).click();
    await expect.poll(() => prompts(page)).toBe(1);
    await page.evaluate(() => (window as unknown as InstallWindow).answerInstall('accepted'));
    await expect(installButton(page)).toHaveCount(0);
  });

  test('the signed-in control hides after the app is installed', async ({ page }) => {
    await openSignedIn(page);
    await offerInstall(page);
    await expect(installButton(page)).toBeVisible();
    await page.evaluate(() => window.dispatchEvent(new Event('appinstalled')));
    await expect(installButton(page)).toHaveCount(0);
  });

  test('the installed app, opened in its own window, does not offer to install itself', async ({ page }) => {
    await page.addInitScript(() => {
      const original = window.matchMedia.bind(window);
      window.matchMedia = (query: string) => query === '(display-mode: standalone)' ? { ...original(query), matches: true, media: query } : original(query);
    });
    await openSignIn(page);
    await offerInstall(page);
    // Two frames give the page time to draw a control if it were going to.
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await expect(installButton(page)).toHaveCount(0);
  });
});

test.describe('on an iPhone', () => {
  test.use({ userAgent: iPhoneAgent, viewport: { width: 390, height: 844 } });

  test('the sign-in screen says how to add Factory to the Home Screen', async ({ page }) => {
    await openSignIn(page);
    await expect(page.getByText(iPhoneLine, { exact: true })).toBeVisible();
    await expect(installButton(page)).toHaveCount(0);
  });

  test('the signed-in app shows the same line from its Install Factory control', async ({ page }) => {
    await openSignedIn(page);
    await expect(page.getByText(iPhoneLine, { exact: true })).toBeHidden();
    await page.locator('header.topbar').getByText('Install Factory', { exact: true }).click();
    await expect(page.getByText(iPhoneLine, { exact: true })).toBeVisible();
  });

  test('Factory opened from the Home Screen does not ask to be added again', async ({ page }) => {
    await page.addInitScript(() => { Object.defineProperty(navigator, 'standalone', { value: true }); });
    await openSignIn(page);
    await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible();
    await expect(page.getByText(iPhoneLine)).toHaveCount(0);
  });
});
