import AxeBuilder from '@axe-core/playwright';
import { nativeField } from './controls.js';
import { expect, test, type Page } from './fixture.js';
import { visitPage } from './navigation.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { openProjects, project, site, titles } from './projects-mock.js';

const bakery = () => project('p1', 'Bakery', ['bakery', 'suppliers', site], { picture: 'bread' });
const garden = () => project('p2', 'Garden', ['names']);
const rows = (page: Page) => page.locator('.every-list .every-link');
const filter = (page: Page) => page.locator('.every-project-field .select-trigger');
const row = (page: Page, title: string) => page.locator('.every-row').filter({ has: page.getByRole('link', { name: title, exact: true }) });
const options = (page: Page) => page.getByRole('option');
const bakeryRows = ['Opening plan', 'Suppliers', 'Compare flour prices', 'Order the oven', 'Menu on the website', 'Update prices'];

// has checks the titles of a list, in any order.
const has = (page: Page, titles: string[]) => expect.poll(async () => [...new Set(await rows(page).allTextContents())].sort()).toEqual([...titles].sort());

async function newRequest(page: Page) {
  await visitPage(page, 'Requests');
  await page.locator('#new-request').click();
  const form = page.getByRole('dialog', { name: 'New request' });
  await expect(form.getByLabel('Request', { exact: true })).toBeFocused();
  return form;
}

for (const width of [1280, 390]) test.describe(`projects in use at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });

  test('Everything filtered to a project shows all of its folders', async ({ page }) => {
    await openProjects(page, { projects: [garden(), bakery()] });
    await expect(row(page, 'Order the oven')).toContainText('Bakery / Opening plan');
    await expect(row(page, 'Paint the stall')).toContainText('Market stall');
    await expect(row(page, 'Paint the stall')).not.toContainText('/');
    await filter(page).click();
    // Projects first, each with its picture, then folders by name.
    await expect(options(page).locator('.assignee-option-name')).toHaveText(
      ['All projects', 'Bakery', 'Garden', `Bakery / ${site}`, 'Bakery / Opening plan', 'Bakery / Suppliers', 'Garden / Names', 'Market stall', 'Recipes']);
    await expect(options(page).filter({ has: page.locator('.project-picture') })).toHaveCount(2);
    await options(page).filter({ hasText: /^Bakery$/ }).click();
    await expect(page).toHaveURL(/#everything\?group=p1$/);
    await expect(filter(page)).toContainText('Bakery');
    await expect(filter(page)).toBeFocused();
    await expect(page.locator('.every-project-field')).toHaveClass(/filtered/);
    await has(page, bakeryRows);
    await expectNoHorizontalScroll(page);
    await page.reload();
    await has(page, bakeryRows);
    await page.goBack();
    await expect(filter(page)).toContainText('All projects');
  });

  test('a saved link to one folder still shows that folder', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], address: '#everything?project=suppliers' });
    await has(page, ['Suppliers', 'Compare flour prices']);
    await expect(filter(page)).toContainText('Bakery / Suppliers');
    await expect(page).toHaveURL(/#everything\?project=suppliers$/);
  });

  test('a hidden, a deleted and an unknown project look the same and show no rows', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#everything?group=nobody' });
    const look = async () => {
      await expect(filter(page)).toContainText('Not available');
      await expect(page.locator('.every-empty p')).toHaveText('Not available');
      await expect(rows(page)).toHaveCount(0);
      await expect(page.locator('.every-project-field')).toHaveClass(/filtered/);
      return (await page.locator('.everything-page').innerHTML()).replaceAll(/nobody|p1/g, '{id}').replaceAll(/_r_\w+_/g, '');
    };
    await look();
    await page.evaluate(() => { location.hash = '#everything?group=p1'; });
    await has(page, bakeryRows);
    // Someone deletes it, or limits its main folder: the server leaves it out of the list either way.
    state.projects = [];
    await page.reload();
    const gone = await look();
    await page.evaluate(() => { location.hash = '#everything?group=nobody'; });
    await page.reload();
    expect(await look()).toBe(gone);
    await page.locator('.every-empty').getByRole('button').click();
    await expect(page).toHaveURL(/#everything$/);
    await expect(rows(page).first()).toBeVisible();
  });

  test('projects that cannot be read never show an unfiltered list', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()] });
    await expect(rows(page).first()).toBeVisible();
    state.unread = true;
    await page.evaluate(() => { location.hash = '#everything?group=p1'; });
    await has(page, bakeryRows); // It was read before, so it is known.
    await page.reload();
    const error = page.getByRole('main').getByText('Projects could not be loaded.');
    await expect(error).toBeVisible();
    await expect(rows(page)).toHaveCount(0);
    await expect(page.getByText('Not available')).toHaveCount(0);
    state.unread = false;
    await page.getByRole('main').getByRole('button', { name: 'Try again' }).click();
    await has(page, bakeryRows);
    await expect(error).toHaveCount(0);
  });

  test('typing the name of a project finds it and its folders', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()] });
    await expect(rows(page).first()).toBeVisible();
    await filter(page).focus();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('searchbox', { name: 'Find a project' })).toBeVisible();
    await page.getByRole('searchbox', { name: 'Find a project' }).focus();
    await page.keyboard.type('gard');
    await expect(options(page).locator('.assignee-option-name')).toHaveText(['Garden', 'Garden / Names']);
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/group=p2$/);
    await expect(filter(page)).toBeFocused();
    await has(page, ['Names']);
  });

  test('New request names the project of a folder and sends the folder', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()] });
    const form = await newRequest(page);
    await form.getByLabel('Request', { exact: true }).fill('Order flour');
    await form.locator('#draft-repository').click();
    await expect(options(page).first()).toBeVisible();
    await expect(options(page).locator('.assignee-option-name').filter({ hasText: 'Bakery / ' })).toHaveText([`Bakery / ${site}`, 'Bakery / Opening plan', 'Bakery / Suppliers']);
    await page.getByRole('option', { name: 'Bakery / Suppliers', exact: true }).click();
    await expect(page.locator('#draft-repository-value')).toHaveText('Bakery / Suppliers');
    await expect(nativeField(form.locator('#draft-repository'))).toHaveValue('suppliers');
    const sent = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
    await page.route('**/ui/api/v1/threads', route => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Later.' } } }));
    await form.locator('#assign-request').click();
    expect((await sent).postDataJSON().repository).toBe('suppliers');
  });

  test('two folders with one title are told apart, and a folder in a project nobody shows stands alone', async ({ page }) => {
    titles['bakery-2'] = 'Opening plan';
    try {
      await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery', 'bakery-2']), garden()], names: ['bakery', 'bakery-2', 'names', 'market'] });
      const form = await newRequest(page);
      await form.locator('#draft-repository').click();
      await expect(options(page).locator('.assignee-option-name')).toHaveText(
        ['Bakery / Opening plan (bakery-2)', 'Bakery / Opening plan (bakery)', 'Garden / Names', 'market']);
      await page.getByRole('option', { name: 'Bakery / Opening plan (bakery-2)' }).click();
      await expect(nativeField(form.locator('#draft-repository'))).toHaveValue('bakery-2');
    } finally { delete titles['bakery-2']; }
  });

  test('someone without a project sees the lists as they were', async ({ page }) => {
    await openProjects(page, { projects: [] });
    await expect(row(page, 'Order the oven').locator('.every-project')).toHaveText('Opening plan');
    await filter(page).click();
    await expect(options(page)).toHaveText(['All projects', site, 'Market stall', 'Opening plan', 'Recipes', 'Suppliers', 'Names'].sort((a, b) => a === 'All projects' ? -1 : b === 'All projects' ? 1 : a.localeCompare(b)));
    await expect(options(page).locator('.project-tile, .project-picture')).toHaveCount(0);
    await page.keyboard.press('Escape');
    const form = await newRequest(page);
    await form.locator('#draft-repository').click();
    await expect(options(page)).toHaveText(['bakery', 'suppliers', 'recipes', 'market', 'names', site]);
  });

  test('a long project name gives way before the folder does', async ({ page }) => {
    await openProjects(page, { projects: [project('p1', 'The bakery on the corner of the old market square in town', ['bakery', 'suppliers'])] });
    const name = row(page, 'Order the oven').locator('.folder-name');
    await expect(name).toBeVisible();
    const cut = (part: string) => name.locator(part).evaluate(node => node.scrollWidth > node.clientWidth + 1);
    if (width === 1280) expect(await cut('.folder-name-project')).toBe(true);
    expect(await cut('.folder-name-folder')).toBe(false);
    await expectNoHorizontalScroll(page);
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).include('.everything-page').analyze()).violations).toEqual([]);
  });
});
