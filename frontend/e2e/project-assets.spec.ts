import { expect, test, type Page } from './fixture.js';
import { openProjects, project, site } from './projects-mock.js';

const plus = (page: Page) => page.getByRole('button', { name: 'Add to project' });
const note = (page: Page) => page.getByRole('button', { name: 'New note', exact: true });
const asset = (title: string, day: number, type = 'note') => ({ title, file: title + '.md', hash: title, type, updated_at: new Date(2026, 2, day).toISOString() });

async function open(page: Page, folders: string[], standalone = false) {
  await openProjects(page, { projects: standalone ? [] : [project('p1', 'Bakery', folders)], address: '#workbench' });
  await page.route('**/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: [asset('Lease', 2, 'decision'), asset('Opening', 3)] } }));
  await page.route('**/suppliers/pages{,?links=true}', route => route.fulfill({ json: { pages: [
    ...Array.from({ length: 6 }, (_, i) => asset('Order' + i, i + 1)), asset('Mill', 8, 'research'), asset('Quote', 7, 'decision'),
  ] } }));
  await page.evaluate(hash => { location.hash = hash; }, standalone ? '#project/folder/bakery' : '#project/p1');
  await expect(page.locator('.project-desk')).toBeVisible();
}

test('one ordered section per type across notebooks, with more of just this type and project', async ({ page }) => {
  await open(page, ['bakery', site, 'suppliers']);
  await expect(page.locator('.project-folders h2')).toHaveText(['Notes', 'Decisions', 'Research', 'Finished tickets', 'Assets']);
  await expect(page.locator('.project-card a')).toHaveText(['Order5', 'Order4', 'Order3', 'Opening', 'Order2', 'Order1', 'Quote', 'Lease', 'Mill']);
  const more = page.getByRole('link', { name: 'View all notes' });
  await expect(more).toHaveAttribute('href', '#everything?group=p1&kind=note');
  await more.click();
  await expect(page.locator('.every-link')).toHaveCount(7);
  await expect(page.locator('.every-link').filter({ hasText: 'Order0' })).toBeVisible();
});

test('a slow or broken notebook leaves the others usable, with three list reads at most', async ({ page }) => {
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  let active = 0, peak = 0;
  const names = ['bakery', 'suppliers', 'recipes', 'market', 'names'];
  await openProjects(page, { projects: [project('p1', 'Bakery', names)], address: '#workbench' });
  const reads: string[] = [];
  await page.route('**/notebooks/*/pages{,?links=true}', async route => {
    const alias = route.request().url().split('/').at(-2)!;
    reads.push(alias);
    peak = Math.max(peak, ++active);
    if (alias === 'suppliers' && reads.filter(name => name === alias).length === 1) {
      await held;
      active--;
      return route.abort();
    }
    await new Promise(done => setTimeout(done, 75));
    active--;
    return route.fallback();
  });
  await page.evaluate(() => { location.hash = '#project/p1'; });
  const link = page.locator('.project-card a').first();
  try {
    await expect(link).toHaveText('Opening plan');
    await link.focus();
  } finally { release(); }
  const retry = page.getByRole('button', { name: 'Retry notebook Suppliers' });
  await expect(retry).toBeVisible();
  await expect(link).toBeFocused();
  await retry.click();
  await expect(page.locator('.project-card a')).toHaveText(['Opening plan', 'Suppliers', 'Recipes']);
  expect(peak).toBeLessThanOrEqual(3);
  expect(reads.sort()).toEqual([...names, 'suppliers'].sort());
});

for (const scenario of ['main', 'recent', 'standalone']) test('New note uses ' + scenario + ' notebook and preserves a refused title', async ({ page }) => {
  const recent = scenario === 'recent';
  await open(page, recent ? [site, 'bakery', 'suppliers'] : ['bakery', 'suppliers'], scenario === 'standalone');
  await expect(page.locator('.project-card a').first()).toBeVisible();
  await plus(page).click();
  await note(page).click();
  const title = page.getByLabel('Page title', { exact: true });
  await expect(title).toBeFocused();
  await title.fill('Doors');
  await page.getByRole('button', { name: 'Type: Note' }).click();
  await page.getByRole('menuitemradio', { name: 'Decision' }).click();
  const folder = recent ? 'suppliers' : 'bakery';
  let refused = true;
  await page.route(`**/${folder}/pages/Doors.md`, route => {
    if (route.request().method() !== 'PUT') return route.fallback();
    expect(route.request().postDataJSON().content).toBe('---\ntype: decision\n---\n# Doors\n\n');
    if (refused) return route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'Read only.' } } });
    return route.fulfill({ json: { page: asset('Doors', 9, 'decision') } });
  });
  await title.press('Enter');
  await expect(page.locator('#new-page-error')).toBeVisible();
  await expect(title).toHaveValue('Doors');
  refused = false;
  await title.press('Enter');
  await expect(page).toHaveURL(new RegExp('#notebook/' + folder + '/Doors.md$'));
});

test('a code project offers New notebook, not New note', async ({ page }) => {
  await open(page, [site]);
  await plus(page).click();
  await expect(page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true })).toBeVisible();
  await expect(note(page)).toHaveCount(0);
});

test('the canvas offers New note too, without a second read of every notebook', async ({ page }) => {
  await open(page, ['bakery', 'suppliers']);
  await page.getByRole('button', { name: 'Show canvas' }).click();
  await expect(page.locator('.canvas-card').first()).toBeVisible();
  // The canvas asks for the links too. A plain list of pages would be a second read.
  const reads: string[] = [];
  page.on('request', request => { if (/\/notebooks\/[^/]+\/pages$/.test(request.url())) reads.push(request.url()); });
  await page.reload();
  await expect(page.locator('.canvas-card').first()).toBeVisible();
  await plus(page).click();
  await note(page).click();
  const title = page.getByLabel('Page title', { exact: true });
  await expect(title).toBeFocused();
  await title.fill('Doors');
  await plus(page).click();
  await note(page).click();
  await expect(title).toBeFocused();
  await expect(title).toHaveValue('Doors');
  await page.locator('.project-page .new-page').getByRole('button', { name: 'Cancel' }).click();
  await expect(plus(page)).toBeFocused();
  await expect(page.locator('.canvas-card').first()).toBeVisible();
  expect(reads).toEqual([]);
});

test('a project without pages starts its first note from the empty place', async ({ page }) => {
  await open(page, ['bakery']);
  await page.route('**/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: [] } }));
  await page.reload();
  await expect(page.getByText('No pages yet.')).toBeVisible();
  await note(page).click();
  await expect(page.getByLabel('Page title', { exact: true })).toBeFocused();
  await expect(note(page)).toHaveCount(0);
});

test('cards stay when their notebook cannot be read again, also after a failed retry', async ({ page }) => {
  await open(page, ['bakery', 'suppliers']);
  await expect(page.locator('.project-card a')).toHaveCount(9);
  let reads = 0;
  await page.route('**/bakery/pages{,?links=true}', route => { reads++; return route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } }); });
  await comeBack(page);
  const retry = page.getByRole('button', { name: 'Retry notebook Opening plan' });
  await expect(retry).toBeVisible();
  const before = reads;
  await retry.click();
  await expect.poll(() => reads).toBeGreaterThan(before);
  await expect(retry).toBeEnabled();
  await expect(page.locator('.project-card a')).toHaveCount(9);
});

// Coming back to the tab after more than a minute reads everything again.
async function comeBack(page: Page) {
  await page.evaluate(() => {
    window.dispatchEvent(new Event('blur'));
    const now = Date.now;
    Date.now = () => now() + 61000;
    window.dispatchEvent(new Event('focus'));
    Date.now = now;
  });
}

test('cards of a notebook the person may no longer open go away', async ({ page }) => {
  await open(page, ['bakery', 'suppliers']);
  await expect(page.locator('.project-card a')).toHaveCount(9);
  await page.route('**/bakery/pages{,?links=true}', route => route.fulfill({ status: 404, json: { error: { code: 'not_found' } } }));
  await comeBack(page);
  await expect(page.locator('.project-card a')).toHaveCount(8);
  await expect(page.locator('.project-card').filter({ hasText: /Lease|Opening/ })).toHaveCount(0);
});

test('a type without pages has no section', async ({ page }) => {
  await open(page, ['bakery']);
  await expect(page.locator('.project-card a')).toHaveText(['Opening', 'Lease']);
  await expect(page.locator('.project-folders h2')).toHaveText(['Notes', 'Decisions', 'Assets']);
});

test('pages show while the list of notebooks fails, with one error, and Try again reads them all', async ({ page }) => {
  await open(page, ['bakery', 'suppliers']);
  let broken = true;
  await page.route('**/folder/notebooks', route => broken ? route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } }) : route.fallback());
  await page.route('**/bakery/pages{,?links=true}', route => broken ? route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } }) : route.fallback());
  await page.reload();
  await expect(page.locator('.project-card a')).toHaveCount(8);
  const folders = page.locator('.project-folders');
  await expect(folders.getByText('Notebooks unavailable.')).toBeVisible();
  await expect(folders.getByText('Notebook unavailable.')).toHaveCount(0);
  await plus(page).click();
  await expect(note(page)).toBeVisible();
  await page.keyboard.press('Escape');
  broken = false;
  await folders.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.project-card a')).toHaveCount(9);
  await expect(folders.getByText('Notebooks unavailable.')).toHaveCount(0);
});

test('one card is as wide as its neighbours above', async ({ page }) => {
  await page.setViewportSize({ width: 1920, height: 1000 });
  await open(page, ['bakery', 'suppliers']);
  const width = async (name: string) => (await page.locator('.project-card').filter({ has: page.getByRole('link', { name, exact: true }) }).boundingBox())!.width;
  await expect(page.locator('.project-card')).toHaveCount(9);
  expect(await width('Mill')).toBe(await width('Order5'));
});

test('a card names the pages linked with it, and a type with one page stands beside the next', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery'])], address: '#workbench' });
  const picture = '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="30"><rect width="40" height="30" fill="#cfe0ea"/></svg>';
  await page.route('**/bakery/pictures/*', route => route.fulfill({ body: picture, contentType: 'image/svg+xml' }));
  await page.route('**/bakery/pages?links=true', route => route.fulfill({ json: {
    pages: [{ ...asset('Plan', 4), links: ['Oven.md', 'gone.md', 'Mill.md', 'Menu.md', 'p0.png'] }, asset('Menu', 3), asset('Oven', 2, 'decision'), { ...asset('Mill', 1, 'research'), links: ['Oven.md'] }],
    pictures: Array.from({ length: 13 }, (_, i) => ({ file: `p${i}.png`, size: 9 })),
  } }));
  await page.evaluate(() => { location.hash = '#project/p1'; });
  const linked = (title: string) => page.getByRole('group', { name: 'Linked to ' + title });
  await expect(linked('Plan').getByRole('link')).toHaveText(['Oven', 'Mill']);
  await expect(linked('Plan')).toContainText('+1');
  // Also a page that others link to, and no page twice.
  await expect(linked('Oven').getByRole('link')).toHaveText(['Plan', 'Mill']);
  await expect(linked('Menu').getByRole('link')).toHaveText(['Plan']);
  const [decision, research] = await Promise.all(['Decisions', 'Research'].map(async name => (await page.getByRole('region', { name }).boundingBox())!));
  expect(research.y).toBe(decision.y);
  expect(research.x).toBeGreaterThan(decision.x + decision.width);

  const pictures = page.getByRole('region', { name: 'Pictures' });
  await expect(pictures.locator('.page-picture')).toHaveCount(12);
  await pictures.getByRole('button', { name: 'Show all' }).click();
  await expect(pictures.locator('.page-picture')).toHaveCount(13);
  await pictures.getByRole('button', { name: 'p0.png' }).click();
  await expect(page.getByRole('dialog', { name: 'p0.png' })).toBeVisible();
  await page.keyboard.press('Escape');

  await linked('Menu').getByRole('link', { name: 'Plan' }).click();
  await expect(page).toHaveURL(/#notebook\/bakery\/Plan\.md$/);
});

test('cards keep their height when their words arrive', async ({ page }) => {
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery'])], address: '#workbench' });
  await page.route('**/bakery/pages/*', async route => { await wait; await route.fallback(); });
  await page.evaluate(() => { location.hash = '#project/p1'; });
  const card = page.locator('.project-card').first();
  await expect(card).toBeVisible();
  const before = (await card.boundingBox())!.height;
  release();
  await expect(card.locator('.project-excerpt')).toBeVisible();
  expect((await card.boundingBox())!.height).toBe(before);
});
