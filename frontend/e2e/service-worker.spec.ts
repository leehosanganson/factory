import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import process from 'node:process';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Chrome fetches service workers outside the page, so the test server's own
// certificate needs the browser-wide flag. Playwright's lighter headless shell
// does not show notifications, so this test uses full Chromium.
const executable = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;
test.use({ serviceWorkers: 'allow', ...(executable ? {} : { channel: 'chromium' }), launchOptions: { ...(executable ? { executablePath: executable } : {}), args: ['--ignore-certificate-errors'] } });

// The real service worker is served at /ui/sw.js and shows a pushed message.
test('the service worker shows a pushed notification', async ({ page, context }) => {
  const runtimeFile = dashboardRuntimeFile(test.info());
  const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
  await context.grantPermissions(['notifications'], { origin: new URL(fixture.url).origin });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  const client = await context.newCDPSession(page);
  const registered = new Promise<string>((resolve) => {
    client.on('ServiceWorker.workerRegistrationUpdated', (event: { registrations: { registrationId: string; scopeURL: string }[] }) => {
      const found = event.registrations.find((registration) => registration.scopeURL.endsWith('/ui/'));
      if (found) resolve(found.registrationId);
    });
  });
  await client.send('ServiceWorker.enable');
  // The page registers the worker for /ui/, as the dashboard does.
  await page.evaluate(async () => {
    const registration = await navigator.serviceWorker.register('/ui/sw.js', { scope: '/ui/' });
    const pending = registration.installing || registration.waiting;
    if (!registration.active && pending) await new Promise<void>((resolve) => { pending.addEventListener('statechange', () => { if (pending.state === 'activated') resolve(); }); });
  });
  const registrationId = await registered;
  // A push can be dropped while the worker is still starting, so it is sent again until it shows; the shared tag keeps one notification.
  await expect(async () => {
    await client.send('ServiceWorker.deliverPushMessage', { origin: new URL(fixture.url).origin, registrationId, data: JSON.stringify({ title: '"Fix the opening hours" is finished', body: 'Check the result before you use it.', url: '/ui/', tag: 'thread-1' }) });
    await expect.poll(() => page.evaluate(async () => {
      const registration = await navigator.serviceWorker.getRegistration('/ui/');
      return (await registration?.getNotifications() ?? []).map((note) => `${note.title} | ${note.body} | ${note.tag}`);
    }), { timeout: 2_000 }).toEqual(['"Fix the opening hours" is finished | Check the result before you use it. | thread-1']);
  }).toPass({ timeout: 15_000 });
});
