import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import process from 'node:process';
import type { Runtime } from './runtime.js';

// Chrome fetches service workers outside the page, so the test server's own
// certificate needs the browser-wide flag. Playwright's lighter headless shell
// does not show notifications, so this test uses full Chromium.
const executable = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;
test.use({ ...(executable ? {} : { channel: 'chromium' }), launchOptions: { ...(executable ? { executablePath: executable } : {}), args: ['--ignore-certificate-errors'] } });

// The real service worker is served at /ui/sw.js and shows a pushed message.
test('the service worker shows a pushed notification', async ({ page, context }) => {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  await context.grantPermissions(['notifications'], { origin: new URL(fixture.url).origin });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  const client = await context.newCDPSession(page);
  const registered = new Promise<string>((resolve) => {
    client.on('ServiceWorker.workerRegistrationUpdated', (event: { registrations: { registrationId: string; scopeURL: string }[] }) => {
      const found = event.registrations.find((registration) => registration.scopeURL.endsWith('/ui/'));
      if (found) resolve(found.registrationId);
    });
  });
  await client.send('ServiceWorker.enable');
  // The page is at /, outside the worker's scope, as the dashboard often is.
  await page.evaluate(async () => {
    const registration = await navigator.serviceWorker.register('/ui/sw.js', { scope: '/ui/' });
    const pending = registration.installing || registration.waiting;
    if (!registration.active && pending) await new Promise<void>((resolve) => { pending.addEventListener('statechange', () => { if (pending.state === 'activated') resolve(); }); });
  });
  const registrationId = await registered;
  await client.send('ServiceWorker.deliverPushMessage', { origin: new URL(fixture.url).origin, registrationId, data: JSON.stringify({ title: '"Fix the opening hours" is finished', body: 'Check the result before you use it.', url: '/ui/', tag: 'thread-1' }) });
  await expect.poll(() => page.evaluate(async () => {
    const registration = await navigator.serviceWorker.getRegistration('/ui/');
    return (await registration?.getNotifications() ?? []).map((note) => `${note.title} | ${note.body} | ${note.tag}`);
  })).toEqual(['"Fix the opening hours" is finished | Check the result before you use it. | thread-1']);
});
