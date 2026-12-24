import { readFile } from 'node:fs/promises';
import { expect, test, type Page, type Route } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';

const titles = ['Opening plan', 'Suppliers', 'Recipes', 'Names', 'Menu', 'Orders', 'Old notes'];
const content = [
  '- [x] Sign the lease\n- [ ] Oven delivered and tested\n- [ ] Menu printed\n\nDoors open at 7:30. Mia is on the till, Ruth is on the ovens, and the first fifty people get a free bun.\n\n[Price list](https://example.org)',
  '| Mill | 25 kg | Days |\n| --- | ---: | ---: |\n| Hill Farm | £19 | 2 |\n| Stone & Co | £23 | 1 |\n| Bakers Direct | £17 | 4 |\n| Old Weir | £21 | 2 |',
  '500 g flour, 250 ml milk, 80 g butter, 7 g yeast.\n\nProve for an hour, roll thin, and be generous with the filling.',
  'The Early Loaf\n\nCrumb\n\nSeven Thirty', 'Rye loaf\n\nCinnamon buns', 'Three dozen rolls', 'Last year',
];
const pages = titles.map((title, i) => ({ title, file: `plan${i}.md`, hash: `hash${i}`, updated_at: new Date(2026, 1, 10 - i).toISOString() }));
const threads = ['Compare flour prices', 'Order the oven', 'Menu on the website', 'Taste test rye', 'Closed', 'Update prices', 'Fix the menu'].map((title, i) => ({
  id: String(i), title, state: ['working', 'needs_you', 'review', 'todo', 'done', 'done', 'working'][i], status: 'todo', project: i < 5 ? 'bakery' : 'acme/site',
  owner: i % 2 ? 'Mia' : undefined, assigned_agent: i % 2 ? undefined : 'Ruth', updated_at: pages[i].updated_at, created_at: pages[i].updated_at,
}));

type Scenario = 'notebook' | 'code' | 'empty' | 'failed' | 'away' | 'gone' | 'many' | 'partial' | 'error' | 'hidden';
async function open(page: Page, scenario: Scenario) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const names = ['bakery', 'acme/site', 'market', ...Array.from({ length: scenario === 'many' ? 27 : 0 }, (_, i) => `Kitchen ${i + 1}`)];
  const session = async (route: Route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: names, folder_projects: ['bakery', 'market'] } });
  };
  await page.route('**/ui/login', session);
  await page.route('**/ui/session', session);
  await page.route('**/ui/api/v1/goals**', route => route.fulfill({ json: { goals: scenario === 'empty' ? [] : [
    { id: '1', project: 'bakery', name: 'Open the shop', due_date: '2030-03-10', progress: { done: 2, total: 5 } },
    { id: '2', project: 'bakery', name: 'Last month', closed: true },
  ] } }));
  await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ status: scenario === 'error' ? 500 : 200,
    json: { threads: scenario === 'empty' ? [] : threads, has_more: scenario === 'partial' } }));
  const calls = { paths: [] as string[], running: 0, max: 0 };
  let fail = scenario === 'failed';
  let away = scenario === 'away';
  await page.route('**/ui/api/v1/folder/notebooks**', async route => {
    const path = new URL(route.request().url()).pathname.split('/notebooks')[1];
    if (!path) return route.fulfill({ json: { notebooks: [{ name: 'bakery', title: 'Bakery' }, { name: 'market', title: 'Market stall' }] } });
    calls.paths.push(path);
    calls.max = Math.max(calls.max, ++calls.running);
    try {
      if (path === '/bakery/pages') {
        if (away) { away = false; return await route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } }); }
        if (scenario === 'gone') return await route.fulfill({ status: 404, json: { error: { code: 'not_found' } } });
        return await route.fulfill({ json: { pages: scenario === 'empty' ? [] : pages.slice().reverse() } });
      }
      const index = pages.findIndex(item => path.endsWith('/' + item.file));
      if (index === 0 && fail) { fail = false; return await route.fulfill({ status: 500, json: {} }); }
      await new Promise(resolve => setTimeout(resolve, 100));
      await route.fulfill({ json: { page: pages[index], content: content[index] } });
    } finally { calls.running--; }
  });
  const alias = scenario === 'hidden' ? 'private' : scenario === 'code' ? 'acme%2Fsite' : 'bakery';
  await page.goto(runtime.url + '#project/folder/' + alias);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.mouse.move(0, 0);
  await expect(page.locator('h1')).toHaveText(scenario === 'hidden' ? 'Not available' : scenario === 'code' ? 'acme/site' : 'Bakery');
  return calls;
}

for (const width of [1280, 390]) test.describe(`project at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });
  test('newest six pages, goals and open requests from this project only', async ({ page }) => {
    const calls = await open(page, 'notebook');
    await expect(page.locator('.project-caption a')).toHaveText(titles.slice(0, 6));
    await expect(page.getByText('Sign the lease', { exact: false })).toBeVisible();
    await expect(page.locator('[inert]').getByText('Price list')).toBeVisible();
    const goals = page.getByRole('region', { name: 'Open goals' });
    await expect(goals.getByRole('link')).toHaveText('Open the shop');
    await expect(goals.getByRole('progressbar')).toHaveAttribute('value', '2');
    await expect(goals).toContainText('2030');
    const requests = page.getByRole('region', { name: 'Open requests' });
    if (width === 390) {
      await expect(requests.getByRole('link')).toHaveCount(3);
      await page.getByRole('button', { name: 'Show all' }).click();
    }
    await expect(requests.getByRole('link')).toHaveText(threads.slice(0, 4).map(item => item.title));
    await expectNoHorizontalScroll(page);
    expect(calls.paths).not.toContain('/bakery/pages/plan5.md');
    await page.getByRole('link', { name: 'Open notebook' }).scrollIntoViewIfNeeded();
    await expect(page.getByText('Three dozen rolls')).toBeVisible();
    expect(calls.max).toBeLessThanOrEqual(3);
    expect(calls.paths.every(path => path.startsWith('/bakery/pages'))).toBe(true);
    await page.getByRole('link', { name: 'Opening plan' }).click();
    await expect(page).toHaveURL(/#notebook\/bakery\/plan0.md$/);
  });
  test('Back reuses unchanged page text, but checks the list again', async ({ page }) => {
    const calls = await open(page, 'notebook');
    await expect(page.getByText(/Sign the lease/)).toBeVisible();
    await page.evaluate(() => { location.hash = 'goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(page.getByText(/Sign the lease/)).toBeVisible();
    expect(calls.paths.filter(path => path === '/bakery/pages')).toHaveLength(2);
    expect(calls.paths.filter(path => path.endsWith('/plan0.md'))).toHaveLength(1);
  });
  for (const scenario of ['empty', 'failed', 'away', 'gone', 'code', 'partial', 'error', 'hidden', 'many'] as const) {
    test(scenario, async ({ page }) => {
      const calls = await open(page, scenario);
      const main = page.getByRole('main');
      if (scenario === 'code') {
        await expect(main.getByRole('link', { name: 'Update prices' })).toHaveAttribute('href', '#request/5');
        await expect(main.getByRole('link', { name: 'Fix the menu' })).toBeVisible();
        await expect(main.getByText('Open the shop')).toHaveCount(0);
        expect(calls.paths).toEqual([]);
      } else if (scenario === 'empty') {
        await expect(main.getByText('No pages yet.')).toBeVisible();
        await expect(main.getByRole('link', { name: 'Open notebook' })).toHaveAttribute('href', '#notebook/bakery');
      } else if (scenario === 'failed' || scenario === 'away') {
        await expect(main.getByText('Order the oven')).toBeVisible();
        if (scenario === 'failed') {
          await expect(main.getByRole('link', { name: 'Opening plan' })).toBeVisible();
          await main.getByRole('link', { name: 'Suppliers' }).scrollIntoViewIfNeeded();
          await expect(main.getByText('Hill Farm')).toBeVisible();
        }
        await main.getByRole('button', { name: /Retry/ }).click();
        await expect(main.getByText(/Sign the lease/)).toBeVisible();
      } else if (scenario === 'gone') {
        await expect(main.getByText('Not available')).toBeVisible();
        await expect(main.getByText('Order the oven')).toBeVisible();
      } else if (scenario === 'hidden') {
        expect(calls.paths).toEqual([]);
        await expect(main).not.toContainText('private');
      } else if (scenario === 'many') {
        await expect(main.getByText(/Sign the lease/)).toBeVisible();
        if (width === 390) await page.getByRole('button', { name: 'More', exact: true }).click();
        await expect(page.getByRole('navigation', { name: 'Projects' }).getByRole('link')).toHaveCount(6);
        expect(calls.paths.every(path => path.startsWith('/bakery/pages'))).toBe(true);
      } else {
        await expect(main.getByText(/requests could not be loaded/i)).toBeVisible();
        await expect(main.getByText(/Sign the lease/)).toBeVisible();
        if (scenario === 'partial') await expect(main.getByText('Order the oven')).toBeVisible();
      }
      await expectNoHorizontalScroll(page);
    });
  }
});
