import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expect, test } from './fixture.js';
import { openProjects, project } from './projects-mock.js';
import type { Locator } from '@playwright/test';

test('Factory keeps its tab icon and mark from sign-in to the sidebar', async ({ page }, info) => {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8'));
  await page.goto(runtime.url);
  for (const [type, path] of [['image/svg+xml', '/ui/assets/favicon.svg'], ['image/png', '/ui/assets/favicon.png']]) {
    const icon = page.locator(`link[rel="icon"][type="${type}"]`);
    await expect(icon).toHaveAttribute('href', path);
    await icon.evaluate(async link => {
      const image = new Image();
      image.src = (link as HTMLLinkElement).href;
      await image.decode();
    });
  }
  // The tab icon follows the browser's theme.
  const colours: string[] = [];
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    colours.push(await page.evaluate(async () => {
      const image = new Image();
      image.src = '/ui/assets/favicon.svg';
      await image.decode();
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 32;
      const context = canvas.getContext('2d')!;
      context.drawImage(image, 0, 0);
      return context.getImageData(6, 20, 1, 1).data.join();
    }));
  }
  expect(colours).toEqual(['44,64,197,255', '162,186,254,255']);
  async function checkMark(name: string) {
    const brand = page.getByRole('link', { name, exact: true });
    await expect(brand).toBeVisible();
    await expect(brand).toHaveText('Factory');
    await expect(page).toHaveTitle('Factory');
    expect(await brand.evaluate(node => getComputedStyle(node, '::before').maskImage)).toContain('/ui/assets/favicon.svg');
  }
  await checkMark('Factory');
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await checkMark('Factory home');
});

test('only sign-in has the line below the logo', async ({ page }, info) => {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8'));
  await page.goto(runtime.url);
  const line = page.getByText('Where amazing things start', { exact: true });
  await expect(line).toBeVisible();
  const logo = await page.getByRole('link', { name: 'Factory' }).boundingBox();
  expect((await line.boundingBox())!.y).toBeGreaterThanOrEqual(logo!.y + logo!.height);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(line).toHaveCount(0);
});

async function left(item: Locator) {
  await expect(item).toBeVisible();
  return item.evaluate(node => node.getBoundingClientRect().left);
}

for (const width of [1440, 390]) {
  test(`list marks and page bar edges line up at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const notice = { id: 1, thread_id: 'oven', status: 'done', title: 'Order the oven', created_at: new Date().toISOString() };
    await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: [notice] } }));
    await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery'])] });
    await page.getByRole('button', { name: 'Show rows' }).click();
    const edge = await left(page.locator('#everything-title'));
    const mark = await left(page.locator('.every-row .every-mark svg').first());
    const name = await left(page.locator('.every-row .every-title').first());
    await page.evaluate(() => { location.hash = '#inbox-title'; });
    expect.soft(await left(page.locator('.notice-row .row-mark svg'))).toBe(mark);
    expect.soft(await left(page.getByText('Order the oven'))).toBe(name);
    await page.evaluate(() => { location.hash = '#project/p1'; });
    expect.soft(await left(page.locator('.project-requests .project-mark svg'))).toBe(mark);
    expect.soft(await left(page.locator('.page-head .picture-button .project-tile'))).toBe(edge);
    await page.evaluate(() => { location.hash = '#settings/code'; });
    expect.soft(await left(page.locator('.page-head > .icon-action svg'))).toBe(edge);
    await page.evaluate(() => { location.hash = '#request/missing/page'; });
    expect(await left(page.locator('.request-top .request-back svg'))).toBe(edge);
  });
}

test('an empty project waits for its notes before offering a ticket', async ({ page }) => {
  await openProjects(page, { projects: [project('p2', 'Kitchen', ['names'])], address: '#settings' });
  let release!: () => void;
  const hold = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/notebooks/names/pages*', async route => { await hold; await route.fallback(); });
  const tickets = page.waitForResponse('**/ui/api/v1/threads?**');
  await page.evaluate(() => { location.hash = '#project/p2'; });
  await tickets;
  await expect(page.locator('.project-desk .loading-rows')).toHaveCount(1);
  await expect(page.locator('.project-desk .loading-rows')).toBeVisible();
  await expect(page.locator('.project-desk').getByRole('button', { name: 'New ticket' })).toHaveCount(0);
  release();
  await expect(page.getByText('No tickets or notes yet.')).toBeVisible();
});
