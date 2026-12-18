import { expect, test } from '@playwright/test';
import type { Page, Route, TestInfo } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const sessionURL = '**/ui/session';
const opening = 'Opening Factory…';

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// Records whether the sign-in token field ever enters the page, so a flash that disappears before an assertion still fails.
async function recordSignInFlash(page: Page) {
  await page.addInitScript(() => {
    const note = () => { if (document.getElementById('token')) (window as unknown as { __sawSignIn: boolean }).__sawSignIn = true; };
    new MutationObserver(note).observe(document, { subtree: true, childList: true });
  });
}

test('a signed-in reload shows the opening line, never the sign-in form, then the dashboard', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await recordSignInFlash(page);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('region', { name: 'Your requests', exact: true })).toBeVisible();

  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  let markHeld!: () => void;
  const held = new Promise<void>((resolve) => { markHeld = resolve; });
  // Reloading the open page just after interception is switched on sometimes failed the page navigation itself with
  // net::ERR_TOO_MANY_RETRIES (about 1 run in 10 with 4 workers). Leaving the page first and opening it again is the
  // same signed-in page load without that race.
  await page.goto('about:blank');
  await page.route(sessionURL, async (route: Route) => {
    markHeld();
    await gate;
    await route.continue();
  }, { times: 1 });
  await page.goto(fixture.url);
  await held;

  await expect(page.getByText(opening)).toBeVisible();
  await expect(page.getByLabel('Access token')).toHaveCount(0);
  release();
  await expect(page.getByRole('region', { name: 'Your requests', exact: true })).toBeVisible();
  await expect(page.getByLabel('Access token')).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __sawSignIn?: boolean }).__sawSignIn ?? false)).toBe(false);
});

test('a signed-out visitor still gets the sign-in form', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await page.goto(fixture.url);
  await expect(page.getByLabel('Access token')).toBeVisible();
  await expect(page.getByText(opening)).toHaveCount(0);
});

test('a failed session read shows the sign-in form instead of hanging', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await page.route(sessionURL, (route: Route) => route.abort('failed'), { times: 1 });
  await page.goto(fixture.url);
  await expect(page.getByLabel('Access token')).toBeVisible();
  await expect(page.getByText(opening)).toHaveCount(0);
});

test('a server error on the session read shows the sign-in form instead of hanging', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await page.route(sessionURL, (route: Route) => route.fulfill({ status: 500, body: 'internal error' }), { times: 1 });
  await page.goto(fixture.url);
  await expect(page.getByLabel('Access token')).toBeVisible();
  await expect(page.getByText(opening)).toHaveCount(0);
});
