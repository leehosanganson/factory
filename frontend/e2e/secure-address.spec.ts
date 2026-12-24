import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const read = async () => JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;

// plain serves the dashboard at an http:// address, as a proxy without encryption does.
async function plain(page: Page, origin: string) {
  const { url } = await read();
  const sent: string[] = [];
  await page.route(`${origin}/**`, async route => {
    const request = route.request();
    if (request.method() !== 'GET') sent.push(request.url());
    const { pathname, search } = new URL(request.url());
    await route.fulfill({ response: await route.fetch({ url: new URL(pathname + search, url).href }) });
  });
  return sent;
}

test('an address without https asks for no password and links to the secure one', async ({ page }) => {
  await plain(page, 'http://factory.home');
  await page.goto('http://factory.home/ui');
  await expect(page.getByRole('heading', { name: 'This address is not secure' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Open https://factory.home' })).toHaveAttribute('href', 'https://factory.home/ui');
  await expect(page.locator('input')).toHaveCount(0);
});

test('an address with a port gives no link, because the secure port is unknown', async ({ page }) => {
  await plain(page, 'http://factory.home:8443');
  await page.goto('http://factory.home:8443/ui');
  await expect(page.getByText('Factory’s address starts with https://')).toBeVisible();
  await expect(page.locator('.entry-card a, input')).toHaveCount(0);
});

test('an invite opened without https is sent nowhere and keeps its link', async ({ page }) => {
  const sent = await plain(page, 'http://factory.home');
  await page.goto('http://factory.home/ui/invite#abc');
  await expect(page.getByRole('heading', { name: 'This address is not secure' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Open https://factory.home' })).toHaveAttribute('href', 'https://factory.home/ui/invite#abc');
  expect(sent).toEqual([]);
});

const refusals = [
  { status: 401, words: 'That access token was not accepted.' },
  { status: 400, words: 'The proxy in front of Factory changes its address. It must keep the Host header.' },
  { status: 503, words: 'Factory could not sign you in. Try again.' },
  { status: 0, words: 'Could not reach Factory. Check your connection, then try again.' },
];
for (const { status, words } of refusals) test(`a sign-in answered with ${status || 'nothing'} says what is wrong`, async ({ page }) => {
  await page.route('**/ui/login', route => status ? route.fulfill({ status, body: '' }) : route.abort());
  await page.goto((await read()).url);
  await page.getByLabel('Access token').fill('any value');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('.entry-card [data-message="error"]')).toHaveText(words);
});
