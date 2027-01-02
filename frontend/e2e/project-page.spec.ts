import { readFile } from 'node:fs/promises';
import { expect, test, type Page, type Route } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';

const titles = ['Opening plan', 'Suppliers', 'Recipes', 'Names', 'Menu', 'Orders', 'Old notes'];
const content = [
  '- [x] Sign the lease\n- [ ] Oven delivered and tested\n- [ ] Menu printed\n\nDoors open at 7:30. Mia is on the till, Ruth is on the ovens, and the first fifty people get a free bun.\n\n[Price list](https://example.org)\n\nRye loaf £4 · Cinnamon bun £2\n\nCoffee and a bun £4',
  '| Mill | 25 kg | Days |\n| --- | ---: | ---: |\n| Hill Farm | £19 | 2 |\n| Stone & Co | £23 | 1 |\n| Bakers Direct | £17 | 4 |\n| Old Weir | £21 | 2 |',
  '500 g flour, 250 ml milk, 80 g butter, 7 g yeast.\n\nProve for an hour, roll thin, and be generous with the filling.',
  'The Early Loaf\n\nCrumb\n\nSeven Thirty', 'Rye loaf\n\nCinnamon buns', 'Three dozen rolls', 'Last year',
];
const pages = titles.map((title, i) => ({ title, file: `plan${i}.md`, hash: `hash${i}`, updated_at: new Date(2026, 1, 10 - i).toISOString() }));
const threads = ['Compare flour prices', 'Order the oven', 'Menu on the website', 'Taste test rye', 'Closed', 'Update prices', 'Fix the menu'].map((title, i) => ({
  id: String(i), title, state: ['working', 'needs_you', 'review', 'todo', 'done', 'done', 'working'][i], status: 'todo', project: i < 5 ? 'bakery' : 'acme/site',
  owner: i % 2 ? 'Mia' : undefined, assigned_agent: i % 2 ? undefined : 'claude', run_agent: 'Toast', updated_at: pages[i].updated_at, created_at: pages[i].updated_at,
}));

type Scenario = 'notebook' | 'code' | 'empty' | 'failed' | 'away' | 'gone' | 'many' | 'partial' | 'error' | 'hidden';
async function open(page: Page, scenario: Scenario, setup?: () => Promise<void>, expected?: string) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const names = ['bakery', 'acme/site', 'market', ...Array.from({ length: scenario === 'many' ? 27 : 0 }, (_, i) => `Kitchen ${i + 1}`)];
  const session = async (route: Route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: names, folder_projects: ['bakery', 'market'], agents: [{ name: 'claude', label: 'Toast', initials: 'TO' }] } });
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
  await setup?.();
  await page.goto(runtime.url + '#project/folder/' + alias);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.mouse.move(0, 0);
  await expect(page.locator('h1')).toHaveText(expected ?? (scenario === 'hidden' ? 'Not available' : scenario === 'code' ? 'acme/site' : 'Bakery'));
  return calls;
}

for (const width of [1280, 390]) test.describe(`project at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });
  test('newest six pages, goals and open requests from this project only', async ({ page }) => {
    const calls = await open(page, 'notebook');
    await expect(page.locator('.project-caption a')).toHaveText(titles.slice(0, 6));
    await expect(page.locator('.project-caption time').first()).toHaveAttribute('datetime', pages[0].updated_at);
    if (width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await expect(page.getByRole('link', { name: 'Search this project' })).toHaveAttribute('href', '#everything?project=bakery');
    if (width < 941) await page.keyboard.press('Escape');
    await expect(page.getByText('Sign the lease', { exact: false })).toBeVisible();
    await expect(page.locator('[inert]').getByText('Price list')).toBeVisible();
    const goals = page.getByRole('region', { name: 'Open goals' });
    await expect(goals.getByRole('link')).toHaveAccessibleName(/Open the shop, 2 of 5 done.*2030/);
    await expect(goals.locator('time')).toHaveText('Mar 10');
    const requests = page.getByRole('region', { name: 'Open tickets' });
    await expect(requests.getByRole('button', { name: 'Show all' })).toHaveCount(0);
    await expect(requests.getByRole('heading')).toHaveText('Tickets');
    await expect(requests.locator('time').first()).toHaveAttribute('datetime', threads[1].updated_at);
    await expect(requests.getByRole('link')).toHaveText([1, 2, 0, 3].map(i => threads[i].title));
    await expectNoHorizontalScroll(page);
    const cards = page.locator('.project-card');
    const first = await cards.first().boundingBox();
    const next = await cards.nth(1).boundingBox();
    expect(width === 390 ? next!.y - first!.y - first!.height : next!.x - first!.x - first!.width).toBeGreaterThanOrEqual(8);
    await expect(page.getByRole('link', { name: 'View all notes' })).toHaveAttribute('href', '#everything?project=bakery&kind=note');
    if (width === 390) expect(calls.paths).not.toContain('/bakery/pages/plan5.md');
    await page.getByRole('link', { name: 'Open notes' }).scrollIntoViewIfNeeded();
    await expect(page.getByText('Three dozen rolls')).toBeVisible();
    expect(calls.max).toBeLessThanOrEqual(3);
    expect(calls.paths.every(path => path.startsWith('/bakery/pages'))).toBe(true);
    await page.getByRole('link', { name: 'Opening plan' }).click();
    await expect(page).toHaveURL(/#notebook\/bakery\/plan0.md$/);
  });
  test('a request ends with the face of whoever acts next, and its marks tell their names on hover', async ({ page }) => {
    await open(page, 'notebook');
    const row = (title: string) => page.locator('.project-requests .project-row').filter({ hasText: title });
    // An agent asked, so the person has to answer; while it works, the agent is the one to look for.
    await expect(row('Order the oven').getByRole('img', { name: 'Waiting for Mia' })).toBeVisible();
    await expect(row('Order the oven').locator('.ticket-face')).toHaveCount(1);
    await expect(row('Compare flour prices').locator('.turn-face')).toHaveCount(0);
    await expect(row('Compare flour prices').locator('.agent-face')).toHaveCount(1);
    // A ticket keeps the agent's ID; the page shows the name and letters people gave it, once.
    await expect(row('Compare flour prices').getByRole('img', { name: 'Toast' })).toHaveText('TO');
    await expect(page.locator('main').getByRole('img', { name: 'claude', exact: true })).toHaveCount(0);
    for (const part of ['.project-mark', 'time', '.turn-face']) await row('Order the oven').locator(part).hover({ timeout: 5000 });
    // Every state's mark sits in the middle of its row, beside the title.
    const middle = (item: ReturnType<typeof row>) => item.evaluate(node => { const box = node.getBoundingClientRect(); return box.top + box.height / 2; });
    for (const title of ['Order the oven', 'Menu on the website', 'Compare flour prices'])
      expect(Math.abs(await middle(row(title).locator('.project-mark svg')) - await middle(row(title).locator('a')))).toBeLessThanOrEqual(1);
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
        await expect(main.getByRole('link', { name: 'Open notes' })).toHaveAttribute('href', '#notebook/bakery');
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
        expect(await page.getByRole('navigation', { name: 'Projects' }).getByRole('link').count()).toBeGreaterThan(6);
        expect(calls.paths.every(path => path.startsWith('/bakery/pages'))).toBe(true);
      } else {
        await expect(main.getByText(/tickets could not be loaded/i)).toBeVisible();
        await expect(main.getByText(/Sign the lease/)).toBeVisible();
        if (scenario === 'partial') await expect(main.getByText('Order the oven')).toBeVisible();
      }
      await expectNoHorizontalScroll(page);
    });
  }
});

// Advance just the time the tab was away, not the dashboard's polling timers.
async function returnAfter(page: Page, seconds: number) {
  await page.evaluate(seconds => {
    const now = Date.now;
    window.dispatchEvent(new Event('blur'));
    Date.now = () => now() + seconds * 1000;
    window.dispatchEvent(new Event('focus'));
    Date.now = now;
  }, seconds);
}

async function dropFolder(page: Page, code: 'not_found' | 'notebook_unavailable' | 'folder_unavailable') {
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: ['acme/site'], folder_projects: [] } });
  });
  await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ status: code === 'not_found' ? 404 : 503, json: { error: { code } } }));
  await page.route('**/folder/notebooks', route => route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } }));
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
}

for (const code of ['not_found', 'notebook_unavailable'] as const) test('open notebook disappears from session: ' + code, async ({ page }) => {
  await open(page, 'notebook');
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  await dropFolder(page, code);
  if (code === 'not_found') {
    await expect(page.locator('h1')).toHaveText('Not available');
    await expect(page.locator('[data-announcer="assertive"]')).toContainText('Not available');
    await expect(page.getByRole('main')).not.toContainText(/Bakery|Sign the lease|Order the oven|Open the shop/);
  } else {
    await expect(page.getByRole('main').getByText('Notes unavailable.')).toBeVisible({ timeout: 12000 });
    await expect(page.locator('h1')).toHaveText('Bakery');
    await expect(page.getByText('Order the oven')).toBeVisible();
    await expect(page.getByRole('link', { name: /Open the shop/ })).toBeVisible();
  }
});

for (const kind of ['notebook', 'code', 'linked']) test('access during Worker outage: ' + kind, async ({ page }) => {
  await page.clock.install();
  await open(page, 'notebook', async () => {
    if (kind !== 'notebook') await page.route('**/folder/notebooks', route => route.fulfill({ json: { notebooks: [] } }));
  }, kind === 'notebook' ? 'Bakery' : 'bakery');
  if (kind === 'linked') {
    await page.locator('.project-nav').getByText('acme/site').click();
    await expect(page.getByText('Fix the menu')).toBeVisible();
    await page.unroute('**/ui/session');
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await expect(page.locator('h1')).toHaveText('Not available');
    return;
  }
  await expect(page.getByText('Order the oven')).toBeVisible();
  const probe = page.waitForResponse(response => response.url().endsWith('/bakery/pages') && response.status() === 503);
  await dropFolder(page, 'folder_unavailable');
  await probe;
  let checks = 0;
  await page.route('**/notebooks/bakery/pages{,?links=true}', route => {
    checks++;
    if (checks === 1) return route.abort();
    if (checks === 2) return;
    return route.fulfill({ status: 404, json: { error: { code: 'not_found' } } });
  });
  for (const count of [1, 2]) {
    await page.clock.fastForward(count === 1 ? 30000 : 15000);
    await expect.poll(() => checks).toBe(count);
    await page.clock.fastForward(15001);
    await expect(page.getByText('Order the oven')).toBeVisible();
    await expect(page.getByText('Open the shop')).toBeVisible();
  }
  await page.clock.fastForward(15000);
  await expect(page.locator('h1')).toHaveText('Not available');
  await expect(page.getByRole('main')).not.toContainText(/bakery|Order the oven|Open the shop/i);
  await page.clock.fastForward(60000);
  expect(checks).toBe(3);
});

test('a preview shows the type of its page beside the title, not in the text', async ({ page }) => {
  await open(page, 'notebook', async () => {
    const typed = [{ ...pages[0], type: 'decision' }, pages[1]];
    await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: typed } }));
    await page.route(`**/notebooks/bakery/pages/${pages[0].file}`, route => route.fulfill({ json: { page: typed[0], content: `---\ntype: decision\n---\n# ${pages[0].title}\n\nWe bake at night.\n` } }));
  });
  const first = page.getByRole('region', { name: 'Decisions' }).locator('.project-card');
  await expect(first.getByRole('img', { name: 'Decision', exact: true })).toBeVisible();
  await expect(first.locator('.project-excerpt')).toHaveText('We bake at night.');
  await expect(page.locator('.project-card').first().getByRole('img', { name: 'Note', exact: true })).toBeVisible();
});

for (const answer of [{ json: { pages } }, { status: 422, json: { error: { code: 'unsupported' } } }]) {
  test('page stays when the Worker answers before the session lists the folder: ' + (answer.status ?? 200), async ({ page }) => {
    await page.clock.install();
    await open(page, 'notebook');
    await expect(page.getByText('Order the oven')).toBeVisible();
    // The words can show before the first check is sent. Only the checks after it are counted.
    const probe = page.waitForResponse(response => response.url().endsWith('/bakery/pages') && response.status() === 503);
    await dropFolder(page, 'folder_unavailable');
    await probe;
    await expect(page.getByRole('main').getByText('Notes unavailable.')).toBeVisible();
    let checks = 0;
    await page.route('**/notebooks/bakery/pages{,?links=true}', route => { checks++; return route.fulfill(answer); });
    for (const count of [1, 2]) {
      await page.clock.fastForward(30000);
      await expect.poll(() => checks).toBe(count);
      await expect(page.locator('h1')).toHaveText('Bakery');
    }
    await expect(page.getByText('Order the oven')).toBeVisible();
    await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ status: 404, json: { error: { code: 'not_found' } } }));
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await expect(page.locator('h1')).toHaveText('Not available');
  });
}

for (const via of ['button', 'tab', 'list']) test('stale preview retries by ' + via, async ({ page }) => {
  await open(page, 'notebook');
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  const changed = { ...pages[0], hash: 'changed' };
  await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: [changed] } }));
  let broken = true;
  await page.route('**/pages/plan0.md', route => broken ? route.abort() : route.fulfill({ json: { page: changed, content: 'Doors open tomorrow' } }));
  await returnAfter(page, 61);
  const retry = page.locator('.project-caption').getByRole('button', { name: 'Retry preview of Opening plan' });
  await expect(retry).toBeVisible();
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  broken = false;
  if (via === 'button') await retry.click();
  else await returnAfter(page, via === 'tab' ? 1 : 61);
  await expect(page.getByText('Doors open tomorrow')).toBeVisible();
  await expect(retry).toHaveCount(0);
});

for (const from of ['the Board', 'another project']) test('project plus keeps the text of a draft begun on ' + from, async ({ page }) => {
  await open(page, 'code');
  if (from === 'the Board') await page.getByRole('link', { name: 'Board', exact: true }).click();
  await page.locator('#new-request').click();
  const task = page.getByLabel('Ticket title', { exact: true });
  await expect(task).toBeFocused();
  await task.fill('Keep my words');
  await page.keyboard.press('Escape');
  await page.locator('.project-nav').getByText('Bakery').click();
  await page.getByRole('button', { name: 'Add to project' }).click();
  await page.locator('.project-page').getByRole('button', { name: 'New ticket' }).click();
  await expect(task).toHaveValue('Keep my words');
  // A draft that has a project keeps it until the person moves it.
  if (from === 'another project') {
    await expect(page.locator('#draft-repository-value')).toContainText('acme/site');
    await page.getByRole('button', { name: /^Move to/ }).click();
    await expect(task).toHaveValue('Keep my words');
  }
  await expect(page.locator('#draft-repository-value')).toContainText('Bakery');
});

test('jump to the work, move between notes and open the next dated ticket', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await open(page, 'notebook', async () => {
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [
      { ...threads[0], due_date: '2099-05-12' }, { ...threads[1], start_date: '2099-05-08', due_date: '2099-05-15' },
      { ...threads[2], due_date: '2000-01-01' }, { ...threads[4], due_date: '2099-05-10' },
    ] } }));
  });
  await expect(page.locator('.project-goal progress')).toHaveAttribute('value', '2');
  await page.getByRole('link', { name: 'Skip to content' }).press('Enter');
  await expect(page.locator('.project-requests a').first()).toBeFocused();
  const notes = page.locator('.project-card .project-caption a');
  await notes.first().press('ArrowRight');
  await expect(notes.nth(1)).toBeFocused();
  await notes.nth(1).press('ArrowDown');
  await expect(notes.nth(3)).toBeFocused();
  const next = page.getByRole('region', { name: 'Upcoming tickets' });
  await expect(next.getByRole('link')).toHaveText(['Starts Order the oven', 'Due Compare flour prices']);
  await expect(next.getByRole('link').first()).toHaveAttribute('href', '#request/1');
  await expect(next.locator('time').first()).toHaveAttribute('datetime', '2099-05-08');
});

test('a preview shows the words of a link to another note, not its address', async ({ page }) => {
  await open(page, 'notebook', () => page.route('**/pages/plan0.md', route => route.fulfill({ json: { page: pages[0], content: 'See the [prices](Our%20prices.md) first.' } })));
  await expect(page.locator('.project-excerpt').first()).toHaveText('See the prices first.');
});

test('preview skips remote images and keyboard focus', async ({ page }) => {
  const remote: string[] = [];
  await open(page, 'notebook', async () => {
    await page.route('https://example.org/**', route => { remote.push(route.request().url()); return route.abort(); });
    await page.route('**/pages/plan0.md', route => route.fulfill({ json: { page: pages[0], content: '![Bread](https://example.org/bread.jpg)\n\n[Shop](https://example.org)' } }));
  });
  await expect(page.locator('.project-excerpt').getByText('Shop')).toBeVisible();
  await page.getByRole('link', { name: 'Opening plan' }).press('Tab');
  await expect(page.getByRole('link', { name: 'Suppliers' })).toBeFocused();
  expect(remote).toEqual([]);
});

const moreRequests = ['Check opening hours', 'Test the new till'].map((title, index) => ({ ...threads[3], id: 'extra' + index, title }));

test('phone shows five requests rather than hiding only one', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'notebook', async () => {
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [...threads, moreRequests[0]] } }));
  });
  await expect(page.locator('.project-requests a')).toHaveCount(5);
  await expect(page.getByRole('button', { name: 'Show all' })).toHaveCount(0);
});

test('return refreshes in place after a minute away, keeps scroll, focus and unchanged previews', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 670 });
  const calls = await open(page, 'notebook', async () => {
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [...threads, ...moreRequests] } }));
  });
  await expect(page.locator('.project-requests a')).toHaveCount(4);
  await page.getByRole('button', { name: 'Show all' }).click();
  await expect(page.locator('.project-requests a').nth(4)).toBeFocused();
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  await page.evaluate(() => {
    const now = Date.now;
    Date.now = () => now() + 120000;
  });
  await returnAfter(page, 1);
  const link = page.getByRole('link', { name: 'Suppliers' });
  await link.evaluate(node => node.scrollIntoView({ block: 'center' }));
  await link.focus();
  await expect(page.getByText('Hill Farm')).toBeVisible();
  const y = await page.evaluate(() => window.scrollY);
  expect(y).toBeGreaterThan(0);
  expect(calls.paths.filter(path => path === '/bakery/pages')).toHaveLength(1);
  const changed = { ...pages[1], hash: 'new' };
  await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: [pages[0], changed, ...pages.slice(2)] } }));
  await page.route('**/pages/plan1.md', route => route.fulfill({ json: { page: changed, content: 'New supplier' } }));
  await page.route('**/folder/notebooks', route => route.abort());
  await returnAfter(page, 61);
  await expect(page.getByText('New supplier')).toBeVisible();
  await expect(link).toBeFocused();
  await expect(page.locator('h1')).toHaveText('Bakery');
  await expect(page.getByText('Test the new till')).toBeVisible();
  expect(await page.evaluate(() => window.scrollY)).toBe(y);
  expect(calls.paths.filter(path => path.endsWith('/plan0.md'))).toHaveLength(1);
  await page.route('**/notebooks/bakery/pages{,?links=true}', route => route.abort());
  await page.route('**/ui/api/v1/goals**', route => route.abort());
  await page.route('**/ui/api/v1/threads?**', route => route.abort());
  const failed = page.waitForEvent('requestfailed', request => request.url().endsWith('/bakery/pages?links=true'));
  await returnAfter(page, 61);
  await failed;
  await expect(page.getByText('New supplier')).toBeVisible();
  await expect(page.getByText('Taste test rye')).toBeVisible();
  await expect(link).toBeFocused();
});

test('a different project and tab return leave unsaved access choices alone', async ({ page }) => {
  const calls = await open(page, 'notebook', async () => {
    await page.route('**/projects/access', route => route.fulfill({ json: { people: [{ id: 'ri', name: 'Rick' }], limiting: { offered: true },
      projects: [{ project: 'bakery', limited: false, members: [], revision: 1 }] } }));
  });
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  // The button is a quiet mark beside the project's name, as in Settings.
  const people = page.getByRole('button', { name: /Who can open/ });
  await expect(people).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const [name, mark] = await Promise.all([page.getByRole('heading', { name: 'Bakery', level: 1 }).boundingBox(), people.boundingBox()]);
  expect(mark!.x - name!.x - name!.width).toBeLessThan(24);
  await people.click();
  const tick = page.getByRole('checkbox', { name: 'Rick' });
  await tick.click();
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: ['bakery', 'other'], folder_projects: ['bakery'] } });
  });
  await returnAfter(page, 65);
  await expect(page.locator('.project-nav')).toContainText('other');
  await expect(tick).toBeChecked();
  await expect(tick).toBeFocused();
  expect(calls.paths.filter(path => path.endsWith('/plan0.md'))).toHaveLength(1);
});

for (const [target, path, message, button] of [
  ['notebook list', '**/folder/notebooks', 'Notes unavailable', 'Try again'],
  ['page list', '**/notebooks/bakery/pages{,?links=true}', 'Notes unavailable', 'Retry Bakery'],
  ['preview', '**/pages/plan0.md', 'Could not preview Opening plan', 'Retry preview of Opening plan'],
  ['goals', '**/ui/api/v1/goals**', 'Goals could not be loaded', 'Try again'],
  ['requests', '**/ui/api/v1/threads?**', 'Tickets could not be loaded', 'Try again'],
]) test(target + ' retry keeps focus and announces a second failure', async ({ page }) => {
  let broken = true;
  await open(page, 'notebook', async () => {
    await page.route(path, route => broken ? route.fulfill({ status: target === 'page list' ? 200 : 500, body: '{' }) : route.fallback());
  }, target === 'notebook list' ? 'bakery' : 'Bakery');
  const retry = page.getByRole('main').getByRole('button', { name: button });
  const region = page.locator('[data-announcer="assertive"]');
  await expect(region).toContainText(message);
  await region.evaluate(node => { node.textContent = ''; });
  await retry.focus();
  await retry.press('Enter');
  await expect(region).toContainText(message);
  await expect(retry).toBeFocused();
  broken = false;
  await retry.press('Enter');
  await expect(retry).toHaveCount(0);
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  await expect(page.locator('.project-page :focus')).toHaveCount(1);
});

test('empty goal and project preset in New ticket', async ({ page }) => {
  await open(page, 'notebook', async () => {
    await page.route('**/ui/api/v1/goals**', route => route.fulfill({ json: { goals: [{ id: 'new', name: 'Plan', project: 'bakery', progress: { total: 0, done: 0 } }] } }));
  });
  await expect(page.getByRole('link', { name: /Plan, No tickets yet/ })).toBeVisible();
  await page.getByRole('button', { name: 'Add to project' }).click();
  await page.locator('.project-page').getByRole('button', { name: 'New ticket' }).click();
  await expect(page.locator('#draft-repository-value')).toContainText('Bakery');
});

test('leaving drops queued and running previews and frees the next notebook', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 1500 });
  const starts: string[] = [];
  const aborted: string[] = [];
  page.on('requestfailed', request => { if (request.url().includes('/bakery/pages/')) aborted.push(request.url()); });
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  try {
    await open(page, 'notebook', async () => {
      await page.route('**/bakery/pages/*', async route => { starts.push(route.request().url()); await wait; await route.abort(); });
      await page.route('**/market/pages{,?links=true}', route => route.fulfill({ json: { pages: [pages[0]] } }));
    });
    await expect.poll(() => starts.length).toBe(3);
    await page.locator('.project-nav').getByText('Market stall').click();
    await expect(page.getByText(/Sign the lease/)).toBeVisible();
    await expect.poll(() => aborted.length).toBe(3);
    expect(starts).toHaveLength(3);
  } finally { release(); }
});

test('signing in as someone else clears titles and preview text even with the same hash', async ({ page }) => {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await open(page, 'many');
  await expect(page.getByText(/Sign the lease/)).toBeVisible();
  await page.evaluate(() => { location.hash = '#project/folder/Kitchen%2027'; });
  await expect(page.locator('h1')).toHaveText('Kitchen 27');
  await page.locator('.project-nav').getByText('Bakery').click();
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  await page.route('**/folder/notebooks', route => route.fulfill({ json: { notebooks: [{ name: 'bakery', title: 'Cafe' }] } }));
  await page.route('**/pages/plan0.md', route => route.fulfill({ json: { page: pages[0], content: 'Fresh coffee' } }));
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('.project-nav')).toContainText('Cafe');
  await expect(page.locator('.project-nav')).not.toContainText('Bakery');
  await page.locator('.project-nav').getByText('Cafe').click();
  await expect(page.getByText('Fresh coffee')).toBeVisible();
  await expect(page.getByRole('main')).not.toContainText('Sign the lease');
});

test('finished requests show no file changes and read no runs', async ({ page }) => {
  let reads = 0;
  await open(page, 'code', async () => {
    const finished = Array.from({ length: 6 }, (_, i) => ({ ...threads[5], id: 'done' + i, title: 'Change ' + i, updated_at: pages[i].updated_at }));
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: finished.reverse() } }));
    await page.route('**/ui/api/v1/threads/done*', route => {
      reads++;
      return route.abort();
    });
  });
  const list = page.getByRole('region', { name: 'Finished tickets' });
  await expect(list.getByRole('link')).toHaveText(['Change 0', 'Change 1', 'Change 2', 'Change 3', 'Change 4']);
  await expect(list.locator('time')).toHaveCount(5);
  expect(reads).toBe(0);
  await expect(list).not.toContainText('acme/site');
});
