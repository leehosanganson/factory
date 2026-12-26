import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import process from 'node:process';
import { colour } from './colours.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Chrome fetches service workers outside the page, so the test server's own
// certificate needs the browser-wide flag, as in service-worker.spec.ts.
const executable = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;
test.use({ serviceWorkers: 'allow', ...(executable ? {} : { channel: 'chromium' }), launchOptions: { ...(executable ? { executablePath: executable } : {}), args: ['--ignore-certificate-errors'] } });

async function runtime() {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// The app registers its service worker on every visit; this waits until it runs
// and has stored the page it shows when Factory's server cannot be reached.
async function workerReady(page: Page) {
  await expect.poll(() => page.evaluate(async () => {
    const registration = await navigator.serviceWorker.getRegistration('/ui/');
    return Boolean(registration?.active) && Boolean(await caches.match('/ui/assets/offline.html'));
  }), { timeout: 15_000 }).toBe(true);
}

const storedFiles = (page: Page) => page.evaluate(async () => {
  const files: string[] = [];
  for (const name of await caches.keys()) {
    for (const request of await (await caches.open(name)).keys()) files.push(new URL(request.url).pathname);
  }
  return files.sort();
});

test('the installed app shows a "can\'t reach Factory" page while offline and recovers when the connection returns', async ({ page, context }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await workerReady(page);
  // Only the offline page and its own files are stored: no app page, sign-in page or API reply.
  expect(await storedFiles(page)).toEqual(['/ui/assets/InterVariable.woff2', '/ui/assets/favicon.png', '/ui/assets/favicon.svg', '/ui/assets/offline.css', '/ui/assets/offline.html', '/ui/assets/offline.js']);

  const paper = await colour(page, 'paper');
  await context.setOffline(true);
  // The installed app opens at /ui/, its start URL and the worker's scope.
  await page.goto(new URL('/ui/', fixture.url).href);
  await expect(page.getByRole('heading', { name: 'Can’t reach Factory' })).toBeVisible();
  await expect(page.getByText('Factory’s server can’t be reached right now')).toBeVisible();
  await expect(page.getByText('Your work is safe on the server. Check your internet connection, then try again.')).toBeVisible();
  // No app data is shown from a stored copy.
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toHaveCount(0);
  // The page's styles load from the stored copy, so it matches the app rather than the browser's defaults.
  expect(await page.locator('body').evaluate((body) => getComputedStyle(body).backgroundColor)).toBe(paper);

  // Try again while still offline asks the server again and shows the same page.
  const retry = page.getByRole('button', { name: 'Try again' });
  expect((await retry.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await retry.click();
  await page.waitForLoadState('load');
  await expect(page.getByRole('heading', { name: 'Can’t reach Factory' })).toBeVisible();

  // Coming back online reloads by itself and opens the app again.
  await context.setOffline(false);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Can’t reach Factory' })).toHaveCount(0);
  expect(await storedFiles(page)).toEqual(['/ui/assets/InterVariable.woff2', '/ui/assets/favicon.png', '/ui/assets/favicon.svg', '/ui/assets/offline.css', '/ui/assets/offline.html', '/ui/assets/offline.js']);
});

test('Try again opens the app once Factory can be reached', async ({ page, context }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await workerReady(page);
  // The page does not hear the browser's online event, so only the button brings the app back.
  await page.addInitScript(() => {
    const listen = window.addEventListener;
    window.addEventListener = function (this: Window, ...args: Parameters<Window['addEventListener']>) { if (args[0] !== 'online') listen.apply(this, args); } as Window['addEventListener'];
  });
  await context.setOffline(true);
  await page.goto(new URL('/ui/', fixture.url).href);
  await expect(page.getByRole('heading', { name: 'Can’t reach Factory' })).toBeVisible();
  await context.setOffline(false);
  await expect(page.getByRole('heading', { name: 'Can’t reach Factory' })).toBeVisible();
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
});
