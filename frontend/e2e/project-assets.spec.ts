import { expect, test, type Page } from './fixture.js';
import { openProjects, project, site } from './projects-mock.js';

const plus = (page: Page) => page.getByRole('button', { name: 'Add to project' });
const note = (page: Page) => page.getByRole('button', { name: 'New note', exact: true });
const asset = (title: string, day: number, type = 'note') => ({ title, file: title + '.md', hash: title, type, updated_at: new Date(2026, 2, day).toISOString() });

async function open(page: Page, folders: string[], standalone = false) {
  await openProjects(page, { projects: standalone ? [] : [project('p1', 'Bakery', folders)], address: '#workbench' });
  await page.route('**/bakery/pages', route => route.fulfill({ json: { pages: [asset('Lease', 2, 'decision'), asset('Opening', 3)] } }));
  await page.route('**/suppliers/pages', route => route.fulfill({ json: { pages: [
    ...Array.from({ length: 6 }, (_, i) => asset('Order' + i, i + 1)), asset('Mill', 8, 'research'), asset('Quote', 7, 'decision'),
  ] } }));
  await page.evaluate(hash => { location.hash = hash; }, standalone ? '#project/folder/bakery' : '#project/p1');
  await expect(page.locator('.project-desk')).toBeVisible();
}

test('one ordered section per type across notebooks, with more of just this type and project', async ({ page }) => {
  await open(page, ['bakery', site, 'suppliers']);
  await expect(page.locator('.project-folders h2')).toHaveText(['Notes', 'Decisions', 'Research', 'Finished requests']);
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
  await page.route('**/notebooks/*/pages', async route => {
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
