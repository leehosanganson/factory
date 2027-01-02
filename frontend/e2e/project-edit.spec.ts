import { readFile } from 'node:fs/promises';
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { openProjects, project, site } from './projects-mock.js';

const bakery = () => project('p1', 'Bakery', ['bakery', 'suppliers', site], { picture: 'bread' });
const garden = () => project('p2', 'Garden', ['names']);
const main = (page: Page) => page.getByRole('main');
const cards = (page: Page) => page.locator('.folder-caption');
const cardNames = (page: Page) => page.locator('.folder-caption > a');
const card = (page: Page, name: string) => page.getByRole('button', { name: `Options for ${name}` });
const undo = (page: Page) => page.locator('[data-toast]').getByRole('button', { name: /Undo/ });
const toast = (page: Page) => page.locator('[data-toast]');
const question = (page: Page) => page.getByRole('dialog');
const agree = (page: Page) => question(page).getByRole('button', { name: 'Make main' }).click();
const phone = (page: Page) => page.viewportSize()!.width < 941;
const notebookLinks = (page: Page) => page.getByRole('button', { name: 'Links to notes', exact: true });
async function settled(page: Page) {
  await expect(cards(page)).toHaveCount(3);
  await notebookLinks(page).click();
  await expect(notebookLinks(page)).toHaveAttribute('aria-expanded', 'true');
}

async function links(page: Page) {
  if (phone(page)) await page.getByRole('button', { name: 'More' }).click();
  const nav = page.getByRole('navigation', { name: 'Projects' });
  await expect(nav).toBeVisible();
  const names = await nav.getByRole('link').allTextContents();
  // A letter tile puts its letter before the name.
  const shown = names.map(name => name.replace(/^[A-Z](?=[A-Z])/, ''));
  if (phone(page)) await page.keyboard.press('Escape');
  return shown;
}
async function newProject(page: Page) {
  if (phone(page)) await page.getByRole('button', { name: 'More' }).click();
  await page.getByRole('button', { name: 'New project' }).click();
  const form = page.getByRole('dialog', { name: 'New project' });
  await expect(form.getByLabel('Name', { exact: true })).toBeFocused();
  return form;
}
async function choose(page: Page, name: string, item: string) {
  await card(page, name).click();
  await page.getByRole('button', { name: item, exact: true }).click();
}

// addFolders opens the list of folders from the + of a project that has some.
async function addFolders(page: Page) {
  await page.getByRole('button', { name: 'Add to project' }).click();
  await page.getByRole('button', { name: 'Add folders' }).click();
}

for (const width of [1280, 390]) test.describe(`projects at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });

  test('Assets avoids duplicate previews and reveals notebook links with the main folder first', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await expect(page.locator('h1')).toHaveText('Bakery');
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    await expect(main(page).getByText('Sign the lease')).toBeVisible();
    await expect(main(page).getByText('Cinnamon buns')).toHaveCount(0);
    await page.getByRole('region', { name: 'Notes' }).getByRole('link', { name: 'Suppliers' }).scrollIntoViewIfNeeded();
    await expect(main(page).getByText('Hill Farm')).toBeVisible();
    await expect(page.getByRole('region', { name: 'Open goals' }).getByRole('link')).toHaveText(/Open the shop/);
    await expect(page.getByRole('region', { name: 'Open tickets' }).getByRole('link')).toHaveText(['Order the oven', 'Menu on the website', 'Compare flour prices']);
    await expect(page.locator('.folder-caption:visible > a')).toHaveText([site]);
    await notebookLinks(page).click();
    await expect(page.getByRole('img', { name: 'Main folder' })).toHaveCount(1);
    await expect(cards(page).first().getByRole('img', { name: 'Main folder' })).toBeVisible();
    const boxes = await Promise.all([0, 1, 2].map(async at => (await cards(page).nth(at).boundingBox())!));
    expect(new Set(boxes.map(box => Math.round(box.x))).size).toBe(1);
    expect(new Set(boxes.map(box => Math.round(box.width))).size).toBe(1);
    expect(new Set(boxes.map(box => box.y)).size).toBe(3);
    const finished = (await page.getByRole('region', { name: 'Finished tickets' }).boundingBox())!;
    expect(boxes[0].y).toBeGreaterThan(finished.y + finished.height);
    await expectNoHorizontalScroll(page);
    if (width === 390) for (const control of await main(page).locator('.page-head button, .folder-menu button').all()) {
      const box = (await control.boundingBox())!;
      expect(Math.min(box.width, box.height), await control.getAttribute('aria-label') ?? 'title').toBeGreaterThanOrEqual(44);
    }
    // The pin is filled and stands right after the title; the menu is at the far end.
    const pin = cards(page).first().getByRole('img', { name: 'Main folder' });
    const [title, mark, menu] = await Promise.all([cardNames(page).first(), pin, card(page, 'Opening plan')].map(async item => (await item.boundingBox())!));
    expect(mark.x - title.x - title.width).toBeLessThan(12);
    expect(menu.x - mark.x - mark.width).toBeGreaterThan(0);
    const [card1, menu1] = await Promise.all([cards(page).nth(2), card(page, 'Suppliers')].map(async item => (await item.boundingBox())!));
    expect(card1.x + card1.width - menu1.x - menu1.width).toBeLessThan(12);
    expect(await pin.locator('svg').evaluate(icon => getComputedStyle(icon).fill)).not.toBe('none');
    await expect(pin).toHaveAttribute('title', 'Main folder');
    await cardNames(page).first().click();
    await expect(page).toHaveURL(/#notebook\/bakery$/);
  });

  test('a folder is listed in its project or alone, never twice, and its old address moves', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/folder/suppliers' });
    await expect(page).toHaveURL(/#project\/p1$/);
    await expect(page.locator('h1')).toHaveText('Bakery');
    expect((await links(page)).sort()).toEqual(['Bakery', 'Garden', 'Market stall', 'Recipes']);
    await page.keyboard.press('Control+k');
    const commands = page.getByRole('listbox', { name: 'Commands and pages' });
    await expect(commands.getByRole('option', { name: 'Bakery' })).toHaveCount(1);
    await expect(commands.getByRole('option', { name: 'Suppliers' })).toHaveCount(0);
    await expect(commands.getByRole('option', { name: 'New project' })).toHaveCount(1);
    await page.keyboard.press('Escape');
    await page.evaluate(() => { location.hash = '#project/folder/market'; });
    await expect(page.locator('h1')).toHaveText('Market stall');
    await expect(main(page).getByRole('button', { name: 'Add to project' })).toBeVisible();
    await expect(page.locator('.folder-menu, .project-main')).toHaveCount(0);
  });

  test('a hidden project and one that does not exist look the same', async ({ page }) => {
    await openProjects(page, { projects: [garden()], address: '#project/hidden' });
    await expect(page.locator('h1')).toHaveText('Not available');
    const first = await main(page).innerHTML();
    await page.evaluate(() => { location.hash = '#project/nothing'; });
    await expect(page.locator('h1')).toHaveText('Not available');
    await expect.poll(() => main(page).innerHTML()).toBe(first);
  });

  test('make a project with a picture and two folders', async ({ page }) => {
    const state = await openProjects(page, { projects: [garden()] });
    const form = await newProject(page);
    if (width === 390) await expect(form.getByLabel('Name', { exact: true })).toHaveCSS('font-size', '16px');
    await form.locator('.project-import summary').click();
    await expect(form.getByRole('option')).toHaveText([site, 'Market stall', 'Opening plan', 'Recipes', 'Suppliers']);
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(form.getByText('Give the project a name.').first()).toBeVisible();
    await expect(form.getByLabel('Name', { exact: true })).toBeFocused();
    expect(state.sent).toEqual([]);
    await form.getByLabel('Name', { exact: true }).fill(' Autumn fair ');
    await form.getByRole('button', { name: 'Change picture' }).click();
    await page.getByRole('radio', { name: 'Shop' }).click();
    await expect(form.getByRole('button', { name: 'Change picture' })).toBeFocused();
    await form.getByRole('option', { name: 'Market stall' }).click();
    await form.getByLabel('Add folders').first().fill('recip');
    await expect(form.getByRole('option')).toHaveCount(1);
    await form.getByLabel('Add folders').first().press('Enter');
    await form.getByLabel('Add folders').first().fill('');
    await expect(form.getByRole('option', { selected: true })).toHaveCount(2);
    const first = form.getByRole('option').filter({ has: page.getByRole('img', { name: 'Main folder' }) });
    await expect(first).toHaveText(['Market stall']);
    const [title, mark, tick] = await Promise.all([first.locator('.assignee-option-name'), first.getByRole('img'), first.locator(':scope > svg').last()].map(async item => (await item.boundingBox())!));
    expect(mark.x - title.x - title.width).toBeLessThan(12);
    expect(tick.x - mark.x - mark.width).toBeGreaterThan(40);
    expect(state.sent).toEqual([]);
    await expectNoHorizontalScroll(page);
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(page.locator('h1')).toHaveText('Autumn fair');
    await expect(page.locator('h1')).toBeFocused();
    await expect(page).toHaveURL(/#project\/made1$/);
    await expect(cardNames(page)).toHaveText(['Market stall', 'Recipes']);
    expect(state.sent).toEqual([
      { method: 'POST', path: '/project-groups/', body: { name: 'Autumn fair', picture: 'shop', folder: 'market' } },
      { method: 'PUT', path: '/project-folders/recipes', body: { project: 'made1', from: null } },
    ]);
    expect((await links(page)).sort()).toEqual([site, 'Autumn fair', 'Garden', 'Opening plan', 'Suppliers'].sort());
  });

  test('a folder that could not be put in is said, and the project is still there', async ({ page }) => {
    const state = await openProjects(page);
    const form = await newProject(page);
    await form.locator('.project-import summary').click();
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await form.getByRole('option', { name: 'Market stall' }).click();
    await form.getByRole('option', { name: 'Recipes' }).click();
    await page.route('**/project-folders/recipes', route => route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'x' } } }));
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(page.locator('h1')).toHaveText('Fair');
    await expect(toast(page)).toContainText('Fair is made, but Recipes could not be put in. Someone moved it first. Look again.');
    expect(state.projects[0].folders).toEqual(['market']);
  });

  for (const [code, status, words] of [
    ['project_limit', 409, 'You have as many projects as one person can make. Delete one first.'],
    ['projects_unavailable', 503, 'Projects cannot be changed now. Try again.'],
    ['not_found', 404, 'Recipes is not available.'],
    ['revision_conflict', 409, 'Recipes is in another project now.'],
    ['durable_store_required', 503, 'This server cannot keep projects.'],
  ] as const) test('a refusal keeps the form as it was: ' + code, async ({ page }) => {
    const state = await openProjects(page);
    const form = await newProject(page);
    await form.locator('.project-import summary').click();
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await form.getByRole('option', { name: 'Recipes' }).click();
    state.refuse = { status, code };
    await form.getByRole('button', { name: 'Create project' }).click();
    const problem = form.locator('#new-project-error');
    await expect(problem).toBeVisible();
    await expect(problem).toHaveText(words);
    await expect(form.getByLabel('Name', { exact: true })).toHaveValue('Fair');
    await expect(form.getByRole('option', { selected: true })).toHaveText(['Recipes']);
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(page.locator('h1')).toHaveText('Fair');
  });

  test('rename in place, and an old revision keeps the words', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const name = page.locator('button.project-name');
    const field = page.getByLabel('Project name');
    await name.click();
    await expect(field).toBeFocused();
    await field.fill('Nothing');
    await field.press('Escape');
    await expect(name).toHaveText('Bakery');
    await expect(name).toBeFocused();
    await name.click();
    await field.fill(' ');
    await field.press('Enter');
    await expect(main(page).getByText('Give the project a name.')).toBeVisible();
    expect(state.sent).toEqual([]);
    await field.fill('Bakery and café');
    Object.assign(state.projects[0], { name: 'Bread', revision: 5 });
    await field.press('Enter');
    await expect(main(page).getByText('Someone changed this project first. Try again.')).toBeVisible();
    await expect(field).toHaveValue('Bakery and café');
    await expect(field).toHaveAccessibleDescription('Someone changed this project first. Try again.');
    await field.press('Enter');
    await expect(page.locator('h1')).toHaveText('Bakery and café');
    await expect(name).toBeFocused();
    expect(state.sent.map(item => item.body)).toEqual([{ name: 'Bakery and café', revision: 1 }, { name: 'Bakery and café', revision: 5 }]);
    await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Rename' }).click();
    await field.fill('Corner shop');
    await field.blur();
    await expect(page.locator('h1')).toHaveText('Corner shop');
    expect(await links(page)).toContain('Corner shop');
  });

  test('the choice holds every picture the server takes, and picking one changes it', async ({ page }) => {
    const description = JSON.parse(await readFile(new URL('../../docs/openapi/rest-api-v1.json', import.meta.url), 'utf8'));
    const known = (description.components.schemas.ProjectPicture.enum as string[]).map(key => key ? key[0].toUpperCase() + key.slice(1) : 'Automatic');
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const button = page.getByRole('button', { name: 'Change picture' });
    await button.click();
    const pictures = page.getByRole('radio');
    expect((await pictures.evaluateAll(items => items.map(item => item.getAttribute('aria-label')))).sort()).toEqual(known.sort());
    await expect(page.getByRole('radio', { name: 'Bread' })).toBeFocused();
    await expect(page.getByRole('radio', { name: 'Bread' })).toBeChecked();
    const tops = await pictures.evaluateAll(items => items.map(item => Math.round(item.getBoundingClientRect().top)));
    expect([...new Set(tops)].map(top => tops.filter(item => item === top).length)).toEqual([6, 6, 6]);
    await page.keyboard.press('ArrowRight');
    await page.keyboard.press('Enter');
    await expect(pictures).toHaveCount(0);
    await expect(button).toBeFocused();
    await expect.poll(() => state.projects[0].picture).toBe('pot');
    expect(state.sent).toEqual([{ method: 'PUT', path: '/project-groups/p1', body: { name: 'Bakery', picture: 'pot', revision: 1 } }]);
    await button.click();
    await page.getByRole('radio', { name: 'Automatic' }).click();
    await expect.poll(() => state.projects[0].picture).toBe('');
    await expect(button.locator('.project-stamp svg')).toBeVisible();
  });

  test('add folders, also one of another project, and take it all back', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), project('p2', 'Garden', ['recipes', 'names'])], address: '#project/p1' });
    await settled(page);
    await addFolders(page);
    const options = page.getByRole('option');
    await expect(options).toHaveText(['Market stall', 'Names' + 'Garden', 'Recipes' + 'Garden']);
    await expect(page.getByRole('button', { name: 'Add', exact: true })).toBeDisabled();
    await options.nth(0).click();
    await options.nth(1).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Market stall', 'Names', 'Suppliers']);
    await expect(toast(page)).toContainText('Added Market stall and Names');
    await expect(page.getByRole('button', { name: 'Add to project' })).toBeFocused();
    expect(state.projects.map(item => item.main)).toEqual(['bakery', 'recipes']);
    await undo(page).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    expect(state.projects[1].folders).toEqual(['recipes', 'names']);
    // The main folder of a project with others cannot leave it.
    await addFolders(page);
    await page.getByRole('option', { name: 'Recipes' }).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await expect(toast(page)).toContainText('Choose another main folder first.');
    await expect(undo(page)).toHaveCount(0);
  });

  test('the first folder of an empty project becomes the main one after one question', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair'), garden()], address: '#project/p1' });
    const add = main(page).getByRole('button', { name: 'Add folders' });
    await expect(add).toHaveCount(1);
    await expect(add).toHaveText('Add folders');
    await expect(main(page).locator('.project-empty svg')).toHaveCount(0);
    expect((await add.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    // The edge around it can be told from the page.
    const contrast = await main(page).locator('.project-empty').evaluate(paper => {
      const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
      const light = (...colours: string[]) => {
        for (const colour of colours) { canvas.fillStyle = colour; canvas.fillRect(0, 0, 1, 1); }
        const [r, g, b] = [...canvas.getImageData(0, 0, 1, 1).data].map(value => value / 255).map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4);
        return .2126 * r + .7152 * g + .0722 * b + .05;
      };
      const back = getComputedStyle(document.body).backgroundColor;
      const both = [light(back), light(back, getComputedStyle(paper).borderTopColor)];
      return Math.max(...both) / Math.min(...both);
    });
    expect(contrast).toBeGreaterThan(1.5);
    const ask = async () => {
      await add.click();
      await page.getByRole('option', { name: 'Market stall' }).click();
      await page.getByRole('button', { name: 'Add', exact: true }).click();
      await expect(page.getByRole('dialog')).toContainText('Everyone who can open Market stall will see this project’s name.');
    };
    await ask();
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
    await expect(page.getByRole('dialog')).toHaveCount(0);
    expect(state.sent).toEqual([]);
    await ask();
    await page.getByRole('dialog').getByRole('button', { name: 'Make main' }).click();
    await expect(cardNames(page)).toHaveText(['Market stall']);
    await expect(page.getByRole('img', { name: 'Main folder' })).toBeVisible();
    expect(state.sent.map(item => [item.path, item.body])).toEqual([
      ['/project-folders/market', { project: 'p1', from: null }], ['/project-groups/p1', { name: 'Fair', revision: 1, main: 'market' }],
    ]);
    // The name of the only folder is a link of its own size, not one over the whole page.
    expect((await page.locator('.project-sources .folder-caption').boundingBox())!.height).toBeLessThan(60);
    await undo(page).click();
    await expect(add).toBeVisible();
    expect(state.projects[0]).toMatchObject({ main: null, folders: [] });
    // The main folder that left comes back as the main one.
    await ask();
    await page.getByRole('dialog').getByRole('button', { name: 'Make main' }).click();
    await choose(page, 'Market stall', 'Take out');
    await expect(toast(page)).toContainText('Took out Market stall');
    await undo(page).click();
    await expect(page.getByRole('img', { name: 'Main folder' })).toBeVisible();
    expect(state.projects[0]).toMatchObject({ main: 'market', folders: ['market'] });
  });

  test('move a folder and take one out, each with Undo', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await settled(page);
    await choose(page, 'Suppliers', 'Move to…');
    await expect(page.getByRole('option')).toHaveText([/Garden/]);
    if (page.viewportSize()!.width > 640) {
      // Pressing the card's menu button again swaps the list for the menu, never both.
      await page.getByRole('button', { name: 'Options for Suppliers' }).click();
      await expect(page.getByRole('option')).toHaveCount(0);
      await page.getByRole('button', { name: 'Move to…' }).click();
    }
    await page.getByRole('option').click();
    await expect(toast(page)).toContainText('Moved Suppliers to Garden');
    await expect(toast(page)).toBeInViewport();
    await expect(cardNames(page)).toHaveText(['Opening plan', site]);
    await expect.poll(() => page.evaluate(() => document.activeElement?.matches('.folder-menu button, h1'))).toBe(true);
    await expect(page.locator(':focus')).toBeInViewport();
    expect(state.projects[1].folders).toEqual(['names', 'suppliers']);
    await undo(page).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    await choose(page, 'Suppliers', 'Take out');
    await expect(cardNames(page)).toHaveText(['Opening plan', site]);
    expect(await links(page)).toContain('Suppliers');
    await expect(toast(page)).toContainText('Took out Suppliers');
    await undo(page).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    // Someone else moved it meanwhile: the page says so, and shows where it is now.
    state.projects[0].folders = ['bakery', site];
    await choose(page, 'Suppliers', 'Take out');
    await expect(toast(page)).toContainText('Someone moved it first. Look again.');
    await expect(cardNames(page)).toHaveText(['Opening plan', site]);
  });

  test('choose another main folder after one question', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    await settled(page);
    await card(page, 'Opening plan').click();
    await expect(page.getByRole('button', { name: 'Make main' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Move to…' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Take out' }).click();
    await expect(toast(page)).toContainText('Choose another main folder first.');
    state.sent.length = 0;
    await choose(page, 'Suppliers', 'Make main');
    const question = page.getByRole('dialog');
    await expect(question).toContainText('Make Suppliers the main folder?');
    await expect(question).toContainText('Everyone who can open Suppliers will see this project’s name.');
    await question.getByRole('button', { name: 'Make main' }).click();
    await expect(cardNames(page)).toHaveText(['Suppliers', site, 'Opening plan']);
    expect(state.sent).toEqual([{ method: 'PUT', path: '/project-groups/p1', body: { name: 'Bakery', revision: 1, main: 'suppliers' } }]);
    await undo(page).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    for (const [code, status, words] of [['forbidden', 403, 'Only the maker of this project or an admin can do this.'], ['revision_conflict', 409, 'Someone changed this project first. Try again.']] as const) {
      await choose(page, 'Suppliers', 'Make main');
      state.refuse = { status, code };
      await question.getByRole('button', { name: 'Make main' }).click();
      await expect(toast(page)).toContainText(words);
      await expect(toast(page)).toBeInViewport();
    }
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    // Someone took the folder out, or deleted the project, while the question was open.
    await choose(page, 'Suppliers', 'Make main');
    state.projects[0].folders = ['bakery', site];
    await question.getByRole('button', { name: 'Make main' }).click();
    await expect(toast(page)).toContainText('Suppliers is not in Bakery any more.');
    await expect(cardNames(page)).toHaveText(['Opening plan', site]);
    await choose(page, site, 'Make main');
    state.projects = [];
    await question.getByRole('button', { name: 'Make main' }).click();
    await expect(toast(page)).toContainText('This project is not available.');
  });

  test('delete a project: its folders stand alone again', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const ask = async () => {
      await page.getByRole('button', { name: 'Project options' }).click();
      await page.getByRole('button', { name: 'Delete project' }).click();
      await expect(page.getByRole('dialog')).toContainText('Its folders stay.');
    };
    await ask();
    state.refuse = { status: 503, code: 'projects_unavailable' };
    await page.getByRole('dialog').getByRole('button', { name: 'Delete project' }).click();
    await expect(toast(page)).toContainText('Projects cannot be changed now. Try again.');
    await expect(page.locator('h1')).toHaveText('Bakery');
    await ask();
    await page.getByRole('dialog').getByRole('button', { name: 'Delete project' }).click();
    await expect(page.locator('h1')).toHaveText('Assets');
    await expect(page.locator('h1')).toBeFocused();
    expect((await links(page)).sort()).toEqual([site, 'Market stall', 'Names', 'Opening plan', 'Recipes', 'Suppliers'].sort());
  });

  test('a member of the project cannot choose who sees it', async ({ page }) => {
    const state = await openProjects(page, { projects: [{ ...bakery(), can_manage: false }, garden()], role: 'submitter', address: '#project/p1', limited: ['suppliers'] });
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    await notebookLinks(page).click();
    await expect(card(page, 'Opening plan')).toHaveCount(0);
    await expect(cards(page).nth(2).getByRole('img', { name: 'Only some people can open this' })).toBeVisible();
    await card(page, 'Suppliers').click();
    await expect(page.getByRole('button', { name: 'Take out' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Make main' })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.getByRole('button', { name: 'Project options' }).click();
    await expect(page.getByRole('button', { name: 'Delete project' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Rename' }).click();
    await page.getByLabel('Project name').fill('Corner shop');
    await page.getByLabel('Project name').press('Enter');
    await expect(page.locator('h1')).toHaveText('Corner shop');
    await expect(cardNames(page)).toHaveCount(3);
    state.refuse = { status: 403, code: 'forbidden' };
    await choose(page, 'Suppliers', 'Take out');
    await expect(toast(page)).toContainText('Suppliers could not be moved. Only the maker of this project or an admin can do this.');
    await expect(cardNames(page)).toHaveCount(3);
  });

  test('a folder that no Worker reports keeps its place', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], names: ['bakery', site], address: '#project/p1' });
    await settled(page);
    const away = cards(page).nth(2);
    await expect(away).toContainText('suppliers');
    await expect(away).toContainText('Not available');
    await expect(away.getByRole('link')).toHaveCount(0);
  });

  test('a server from before there were projects shows folders as before', async ({ page }) => {
    await openProjects(page, { old: true, address: '#project/folder/bakery' });
    await expect(page.locator('h1')).toHaveText('Opening plan');
    await expect(main(page).getByText('Sign the lease')).toBeVisible();
    await expect(page.getByText('Projects could not be loaded.')).toHaveCount(0);
    expect((await links(page)).sort()).toEqual([site, 'Market stall', 'Names', 'Opening plan', 'Recipes', 'Suppliers'].sort());
    await expect(page.getByRole('button', { name: 'New project' })).toHaveCount(0);
  });

  test('a server that cannot keep projects shows folders as before', async ({ page }) => {
    await openProjects(page, { editable: false, address: '#project/folder/bakery' });
    await expect(page.locator('h1')).toHaveText('Opening plan');
    await expect(main(page).getByRole('button', { name: 'Add to project' })).toBeVisible();
    expect((await links(page)).sort()).toEqual([site, 'Market stall', 'Names', 'Opening plan', 'Recipes', 'Suppliers'].sort());
    if (phone(page)) await page.getByRole('button', { name: 'More' }).click();
    await expect(page.getByRole('button', { name: 'New project' })).toHaveCount(0);
    if (phone(page)) await page.keyboard.press('Escape');
    await page.keyboard.press('Control+k');
    await expect(page.getByRole('option', { name: 'Assets' })).toBeVisible();
    await expect(page.getByRole('option', { name: 'New project' })).toHaveCount(0);
    await expect(page.locator('.picture-button, .project-name, .folder-menu')).toHaveCount(0);
  });

  test('a stored project without any control to change it', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], editable: false, address: '#project/p1' });
    await expect(page.locator('h1')).toHaveText('Bakery');
    await expect(cardNames(page)).toHaveCount(3);
    const controls = main(page).locator('.page-head, .folder-caption').getByRole('button');
    await expect(controls).toHaveCount(3);
    for (const name of [phone(page) ? 'Project options' : 'Show canvas', 'GitHub issues', 'Add to project']) await expect(controls.and(page.getByRole('button', { name, exact: true }))).toBeVisible();
  });

  test('projects that cannot be read are not called missing', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()] });
    await links(page);
    state.unread = true;
    await page.evaluate(() => { location.hash = '#project/p9'; });
    await expect(main(page).getByText('Projects could not be loaded.')).toBeVisible();
    await expect(page.locator('[aria-live="assertive"]')).toHaveText('Projects could not be loaded.');
    await expect(page.getByText('Not available')).toHaveCount(0);
    // A project already read stays, and says that it may be old.
    const readByOpening = page.waitForResponse(answer => answer.url().endsWith('/v1/project-groups') && answer.status() === 503);
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await readByOpening;
    await expect(cardNames(page)).toHaveCount(3);
    await expect(main(page).getByText('Projects could not be loaded.')).toBeVisible();
    state.unread = false;
    await main(page).getByRole('button', { name: /again|Retry/ }).click();
    await expect(main(page).getByText('Projects could not be loaded.')).toHaveCount(0);
    await expect(main(page).locator('#project-title')).toBeFocused();
  });

  test('New project is there with a single folder', async ({ page }) => {
    await openProjects(page, { names: ['bakery'] });
    expect(await links(page)).toEqual(['Opening plan']);
    const form = await newProject(page);
    await form.locator('.project-import summary').click();
    await expect(form.getByRole('option')).toHaveText(['Opening plan']);
    await page.keyboard.press('Escape');
    await expect(form).toHaveCount(0);
  });

  test('New project is there without any folder', async ({ page }) => {
    await openProjects(page, { names: [] });
    const form = await newProject(page);
    await expect(form.getByRole('option')).toHaveCount(0);
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await form.getByLabel('Name', { exact: true }).press('Enter');
    await expect(page.locator('h1')).toHaveText('Fair');
  });

  test('no accessibility problems on the page, the form and its lists', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await settled(page);
    const check = async (what: string) => {
      await page.evaluate(() => Promise.all(document.getAnimations().filter(animation => animation.effect?.getTiming().iterations !== Infinity).map(animation => animation.finished.catch(() => undefined))));
      const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(violations.map(item => `${item.id}: ${item.nodes[0].target}`), what).toEqual([]);
    };
    await check('page');
    await addFolders(page);
    await page.getByRole('option').first().click();
    await check('add list');
    await page.keyboard.press('Escape');
    const form = await newProject(page);
    await form.locator('.project-import summary').click();
    await form.getByRole('option').first().click();
    await check('form');
    await form.getByRole('button', { name: 'Change picture' }).click();
    await check('pictures');
  });
});

test('everything by keyboard', async ({ page }) => {
  const state = await openProjects(page, { projects: [garden()] });
  await expect(page.locator('h1')).toHaveText('Assets');
  await page.keyboard.press('Control+k');
  await expect(page.getByRole('listbox', { name: 'Commands and pages' })).toBeVisible();
  await page.keyboard.type('New project');
  await expect(page.getByRole('option', { name: 'New project' })).toBeVisible();
  await page.keyboard.press('Enter');
  const form = page.getByRole('dialog', { name: 'New project' });
  await expect(form.getByLabel('Name', { exact: true })).toBeFocused();
  await page.keyboard.type('Fair');
  await page.keyboard.press('Tab');
  await expect(form.locator('.project-import summary')).toBeFocused();
  await page.keyboard.press('Enter');
  await page.keyboard.press('Tab');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(form.getByRole('option', { selected: true })).toHaveText(['Market stall']);
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(page.locator('h1')).toHaveText('Fair');
  await expect(page.locator('h1')).toBeFocused();
  // Rename, which is the first stop inside the title.
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Street fair');
  await page.keyboard.press('Enter');
  await expect(page.locator('h1')).toHaveText('Street fair');
  // Add two folders.
  await page.getByRole('button', { name: 'Add to project' }).focus();
  await page.keyboard.press('ArrowUp');
  await expect(page.getByRole('button', { name: 'Add folders' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('combobox', { name: 'Find a folder' })).toBeFocused();
  await page.keyboard.type('Recipes');
  await page.keyboard.press('Enter');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(cardNames(page)).toHaveText(['Market stall', 'Recipes']);
  await expect(page.getByRole('button', { name: 'Add to project' })).toBeFocused();
  // Move one, then take the move back with Z.
  await notebookLinks(page).click();
  await card(page, 'Recipes').focus();
  await page.keyboard.press('Enter');
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('button', { name: 'Move to…' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('combobox', { name: 'Find a project' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(cardNames(page)).toHaveText(['Market stall']);
  await expect(card(page, 'Market stall')).toBeFocused();
  await page.keyboard.press('z');
  await expect(cardNames(page)).toHaveText(['Market stall', 'Recipes']);
  // Escape closes a list and gives the focus back.
  await page.getByRole('button', { name: 'Change picture' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('radio', { name: 'Automatic' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Change picture' })).toBeFocused();
  await page.getByRole('button', { name: 'Project options' }).focus();
  await page.keyboard.press('Enter');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('button', { name: 'Delete project' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Project options' })).toBeFocused();
  expect(state.projects).toHaveLength(2);
});

// hold keeps the answer to the next change back until let is called.
function hold(state: Awaited<ReturnType<typeof openProjects>>) {
  let go = () => {};
  state.hold = new Promise<void>(resolve => { go = resolve; });
  return () => go();
}
const pinned = (page: Page) => cards(page).filter({ has: page.getByRole('img', { name: 'Main folder' }) });
const field = (page: Page) => page.getByLabel('Project name');

test.describe('an old page or an old Undo never puts a main folder over a later choice', () => {
  test('an old page', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    await settled(page);
    Object.assign(state.projects[0], { main: site, folders: [site, 'bakery', 'suppliers'], revision: 2 });
    await choose(page, 'Suppliers', 'Make main');
    await agree(page);
    await expect(toast(page)).toContainText('Someone changed this project first. Try again.');
    await expect(pinned(page)).toContainText(site);
    expect(state.projects[0].main).toBe(site);
  });

  for (const [what, later] of [
    ['someone chose another one', { main: site, folders: [site, 'suppliers', 'bakery'], revision: 3 }],
    ['the project got another name', { name: 'Bakery and secret plans', revision: 3 }],
  ] as const) test('Undo of Make main, after ' + what, async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    await settled(page);
    await choose(page, 'Suppliers', 'Make main');
    await agree(page);
    await expect(pinned(page)).toContainText('Suppliers');
    Object.assign(state.projects[0], later);
    const { main } = state.projects[0];
    await undo(page).click();
    await expect(toast(page)).toContainText('Not undone. The project has changed since.');
    expect(state.projects[0].main).toBe(main);
    expect(state.sent.at(-1)!.body).toEqual({ name: 'Bakery', revision: 2, main: 'bakery' });
  });

  test('Undo of Make main, after a rename on this very page', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    await settled(page);
    await choose(page, 'Suppliers', 'Make main');
    await agree(page);
    await expect(pinned(page)).toContainText('Suppliers');
    await page.locator('button.project-name').click();
    await field(page).fill('Secret plans');
    await field(page).press('Enter');
    await expect(page.locator('h1')).toHaveText('Secret plans');
    // The rename took the older Undo off the screen. Z still knows it, and the server keeps the later state.
    await expect(toast(page)).toHaveCount(0);
    await page.keyboard.press('z');
    await expect(toast(page)).toContainText('Not undone. The project has changed since.');
    expect(state.projects[0]).toMatchObject({ main: 'suppliers', name: 'Secret plans' });
  });

  const lonely = () => [project('p1', 'Fair', ['market']), garden()];
  for (const [what, before, later] of [
    ['someone put in another one', {}, { main: 'recipes', folders: ['recipes'], revision: 3 }],
    ['the empty project got another name', {}, { name: 'Secret plans', revision: 3 }],
    // Here the revision is the one the page expects: only the other main folder tells.
    ['another one was chosen before the move', { main: 'recipes', folders: ['recipes', 'market'], revision: 2 }, {}],
    // It left and came back as an ordinary folder. Every number fits, but this move took out no main folder.
    ['it had stopped being the main one before', { main: null, revision: 2 }, {}],
  ] as const) test('Undo of a move, after ' + what, async ({ page }) => {
    const state = await openProjects(page, { projects: lonely(), address: '#project/p1' });
    await expect(cardNames(page)).toHaveText(['Market stall']);
    Object.assign(state.projects[0], before);
    await choose(page, 'Market stall', 'Take out');
    await expect(toast(page)).toContainText('Took out Market stall');
    Object.assign(state.projects[0], later);
    const { main } = state.projects[0];
    await undo(page).click();
    await expect(toast(page)).toHaveText(/^Market stall is back, but it is not the main folder\.$/);
    expect(state.projects[0].main).toBe(main);
    expect(state.projects[0].folders).toContain('market');
    // Nothing is left to undo.
    const { length } = state.sent;
    await page.keyboard.press('z');
    await expect(page.locator('[aria-live="polite"]')).toContainText('Nothing to undo');
    expect(state.sent).toHaveLength(length);
  });

  test('Undo of a move goes on where a lost connection stopped it', async ({ page }) => {
    const state = await openProjects(page, { projects: lonely(), address: '#project/p1' });
    await choose(page, 'Market stall', 'Take out');
    await expect(toast(page)).toContainText('Took out Market stall');
    await page.route('**/project-groups/p1', route => route.abort(), { times: 1 });
    await undo(page).click();
    await expect(toast(page)).toContainText('Market stall is back, but it is not the main folder. Factory could not be reached. Try again.');
    await page.keyboard.press('z');
    await expect(pinned(page)).toContainText('Market stall');
    expect(state.projects[0]).toMatchObject({ main: 'market', folders: ['market'] });
  });
});

test.describe('the first folder of an empty project', () => {
  const add = async (page: Page, ...names: string[]) => {
    await main(page).getByRole('button', { name: 'Add folders' }).click();
    for (const name of names) await page.getByRole('option', { name }).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
  };

  test('is asked for with what the server has then', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await expect(page.locator('h1')).toHaveText('Fair');
    // Someone put a folder in meanwhile, so there is no question and no other main folder.
    Object.assign(state.projects[0], { main: 'recipes', folders: ['recipes'], revision: 2 });
    await add(page, 'Market stall');
    await expect(cardNames(page)).toHaveText(['Recipes', 'Market stall']);
    expect(state.projects[0].main).toBe('recipes');
    expect(state.sent).toHaveLength(1);
  });

  test('and one taken out meanwhile brings the question', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair', ['recipes'])], address: '#project/p1' });
    await expect(cardNames(page)).toHaveText(['Recipes']);
    Object.assign(state.projects[0], { main: null, folders: [], revision: 2 });
    await addFolders(page);
    await page.getByRole('option', { name: 'Market stall' }).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await agree(page);
    await expect(pinned(page)).toContainText('Market stall');
    expect(state.sent.at(-1)!.body).toEqual({ name: 'Fair', revision: 2, main: 'market' });
  });

  test('does not become the main one when the project changed after the question', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await add(page, 'Market stall');
    await expect(question(page)).toContainText('Market stall');
    Object.assign(state.projects[0], { name: 'Secret plans', revision: 2 });
    await agree(page);
    await expect(toast(page)).toContainText('Added Market stall. Market stall is not the main folder. Someone changed this project first.');
    expect(state.projects[0]).toMatchObject({ main: null, folders: ['market'] });
    await undo(page).click();
    await expect(cardNames(page)).toHaveCount(0);
  });

  test('is still made main when a later one fails, and Undo takes back what moved', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await page.route('**/project-folders/recipes', route => route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'x' } } }));
    await add(page, 'Market stall', 'Recipes');
    await expect(question(page)).toContainText('Market stall');
    await agree(page);
    await expect(toast(page)).toContainText('Added Market stall, but not Recipes. Someone moved it first. Look again. Market stall is the main folder.');
    await expect(pinned(page)).toContainText('Market stall');
    expect(state.projects[0]).toMatchObject({ main: 'market', folders: ['market'] });
    await undo(page).click();
    await expect(cardNames(page)).toHaveCount(0);
    expect(state.projects[0]).toMatchObject({ main: null, folders: [] });
  });

  test('when it fails itself, no other one becomes main', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await page.route('**/project-folders/market', route => route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'x' } } }));
    await add(page, 'Market stall', 'Recipes');
    await agree(page);
    await expect(toast(page)).toContainText('Added Recipes, but not Market stall. Someone moved it first. Look again.');
    expect(state.projects[0]).toMatchObject({ main: null, folders: ['recipes'] });
  });
});

test.describe('an answer that comes late', () => {
  const create = async (page: Page, state: Awaited<ReturnType<typeof openProjects>>) => {
    const form = await newProject(page);
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    const answer = hold(state);
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect.poll(() => state.sent.length).toBe(1);
    return { form, answer };
  };
  // One read of the projects follows every answer.
  const settle = async (page: Page, answer: () => void) => {
    const read = page.waitForResponse(response => response.url().endsWith('/v1/project-groups') && response.request().method() === 'GET');
    answer();
    await read;
    await page.evaluate(() => new Promise(done => setTimeout(done, 700)));
  };
  const signOut = async (page: Page) => {
    await page.getByRole('button', { name: 'Account' }).click();
    await page.getByRole('button', { name: 'Sign out' }).click();
    await expect(page.getByLabel('Access token')).toBeVisible();
  };

  // The sign-in screen has no place for a toast: a wrong one would wait for the next person who signs in.
  const nothingSaid = async (page: Page, state: Awaited<ReturnType<typeof openProjects>>, answer: () => void) => {
    const url = page.url();
    await page.getByLabel('Access token').fill('mine');
    answer();
    await page.evaluate(() => new Promise(done => setTimeout(done, 700)));
    expect(page.url()).toBe(url);
    await expect(page.getByLabel('Access token')).toBeFocused();
    await state.signIn();
    await expect(page.locator('h1')).toHaveText(/Assets|Bakery/);
    await expect(toast(page)).toHaveCount(0);
  };

  test('a double press makes one project', async ({ page }) => {
    const state = await openProjects(page);
    const { form, answer } = await create(page, state);
    await form.getByRole('button', { name: 'Create project' }).click({ force: true });
    await form.getByLabel('Name', { exact: true }).press('Enter');
    answer();
    await expect(page.locator('h1')).toHaveText('Fair');
    // One project, and one place for its notes.
    expect(state.sent.filter(item => item.method === 'POST').map(item => item.path)).toEqual(['/project-groups/', '/folder/notebooks']);
  });

  test('Create, after the form was closed', async ({ page }) => {
    const state = await openProjects(page);
    const { form, answer } = await create(page, state);
    await page.keyboard.press('Escape');
    await expect(form).toHaveCount(0);
    // Another form is open by now, and keeps its words and its focus.
    const next = await newProject(page);
    await next.getByLabel('Name', { exact: true }).fill('Other');
    await settle(page, answer);
    await expect(page).toHaveURL(/#everything$/);
    await expect(next.getByLabel('Name', { exact: true })).toHaveValue('Other');
    await expect(next.getByLabel('Name', { exact: true })).toBeFocused();
    await expect(toast(page)).toContainText('Fair is made');
    await expect(page.getByRole('navigation', { name: 'Projects' }).getByRole('link', { name: 'Fair' })).toHaveCount(1);
  });

  test('Create refused, after the form was closed', async ({ page }) => {
    const state = await openProjects(page);
    const { form, answer } = await create(page, state);
    state.refuse = { status: 409, code: 'project_limit' };
    await page.keyboard.press('Escape');
    await expect(form).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#account'; });
    await expect(page.locator('h1')).toHaveText('Account');
    await settle(page, answer);
    await expect(toast(page)).toContainText('Fair was not made. You have as many projects as one person can make. Delete one first.');
    await expect(page).toHaveURL(/#account$/);
  });

  for (const refused of [false, true]) test('nothing is shown after sign-out: ' + (refused ? 'refused' : 'made'), async ({ page }) => {
    const state = await openProjects(page);
    const { answer } = await create(page, state);
    if (refused) state.refuse = { status: 503, code: 'projects_unavailable' };
    await page.keyboard.press('Escape');
    await signOut(page);
    await nothingSaid(page, state, answer);
  });

  const remove = async (page: Page, state: Awaited<ReturnType<typeof openProjects>>) => {
    await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Delete project' }).click();
    const answer = hold(state);
    await question(page).getByRole('button', { name: 'Delete project' }).click();
    await expect.poll(() => state.sent.length).toBe(1);
    return answer;
  };

  test('Delete, after leaving the page', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    const answer = await remove(page, state);
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await expect(page.locator('h1')).toHaveText('Garden');
    await page.locator('button.project-name').click();
    await field(page).fill('Yard');
    await settle(page, answer);
    await expect(page).toHaveURL(/#project\/p2$/);
    await expect(field(page)).toHaveValue('Yard');
    await expect(field(page)).toBeFocused();
    await expect(toast(page)).toContainText('Deleted Bakery');
  });

  test('Delete, with another form open', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const answer = await remove(page, state);
    const form = await newProject(page);
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await settle(page, answer);
    await expect(form.getByLabel('Name', { exact: true })).toHaveValue('Fair');
    await expect(form.getByLabel('Name', { exact: true })).toBeFocused();
  });

  test('Delete refused, after leaving the page and after sign-out', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    let answer = await remove(page, state);
    state.refuse = { status: 503, code: 'projects_unavailable' };
    await page.evaluate(() => { location.hash = '#everything'; });
    await settle(page, answer);
    await expect(toast(page)).toContainText('Bakery was not deleted. Projects cannot be changed now. Try again.');
    await page.evaluate(() => { location.hash = '#project/p1'; });
    state.sent.length = 0;
    answer = await remove(page, state);
    state.refuse = { status: 503, code: 'projects_unavailable' };
    await signOut(page);
    await nothingSaid(page, state, answer);
  });

  const rename = async (page: Page, state: Awaited<ReturnType<typeof openProjects>>) => {
    await page.locator('button.project-name').click();
    await field(page).fill('Corner shop');
    const answer = hold(state);
    await field(page).press('Enter');
    await expect.poll(() => state.sent.length).toBe(1);
    return answer;
  };

  for (const refused of [false, true]) test('a rename, after leaving the page: ' + (refused ? 'refused' : 'saved'), async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    const answer = await rename(page, state);
    if (refused) state.refuse = { status: 409, code: 'revision_conflict' };
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await expect(page.locator('h1')).toHaveText('Garden');
    await page.locator('button.project-name').click();
    await field(page).fill('Yard');
    await settle(page, answer);
    await expect(field(page)).toHaveValue('Yard');
    await expect(field(page)).toBeFocused();
    await expect(page.locator('#project-problem')).toHaveCount(0);
    if (refused) await expect(toast(page)).toContainText('Bakery was not renamed to Corner shop. Someone changed this project first. Try again.');
    else await expect(toast(page)).toHaveCount(0);
  });

  test('a rename refused after sign-out says nothing', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const answer = await rename(page, state);
    state.refuse = { status: 409, code: 'revision_conflict' };
    await signOut(page);
    await nothingSaid(page, state, answer);
  });
});

for (const width of [1280, 390]) test.describe(`a refused rename at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });

  test('stands under the title, and leaving the field does not try again', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await settled(page);
    await choose(page, 'Suppliers', 'Take out');
    await expect(undo(page)).toBeVisible();
    await page.locator('button.project-name').click();
    await field(page).fill('Corner shop');
    Object.assign(state.projects[0], { name: 'Bread', revision: 5 });
    await field(page).press('Enter');
    const problem = page.locator('#project-problem');
    await expect(problem).toHaveText('Someone changed this project first. Try again.');
    // The Undo of the older move is gone, and nothing stands between the title and the refusal.
    await expect(toast(page)).toHaveCount(0);
    const [title, words] = [(await field(page).boundingBox())!, (await problem.boundingBox())!];
    expect(words.y - title.y - title.height).toBeGreaterThanOrEqual(0);
    expect(words.y - title.y - title.height).toBeLessThan(40);
    const { length } = state.sent;
    await field(page).blur();
    await expect(page.locator('button.project-name')).toHaveText('Bread');
    await expect(problem).toHaveCount(0);
    expect(state.sent).toHaveLength(length);
    expect(state.projects[0].name).toBe('Bread');
  });

  test('typing after a refusal still leaves the retry to Enter', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    await settled(page);
    await page.locator('button.project-name').click();
    await field(page).fill('Corner shop');
    Object.assign(state.projects[0], { name: 'Bread', revision: 5 });
    await field(page).press('Enter');
    await expect(page.locator('#project-problem')).toBeVisible();
    await field(page).fill('Corner shops');
    await field(page).blur();
    await expect(page.locator('button.project-name')).toHaveText('Bread');
    expect(state.sent).toHaveLength(1);
  });

  test('the only folder of a project has a menu of full size', async ({ page }) => {
    await openProjects(page, { projects: [project('p1', 'Fair', ['market'])], address: '#project/p1' });
    const box = (await card(page, 'Market stall').boundingBox())!;
    if (width === 390) expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
  });
});

test('no other folder silently becomes the main one of a new project', async ({ page }) => {
  const state = await openProjects(page, { projects: [garden()] });
  const form = await newProject(page);
  await form.locator('.project-import summary').click();
  await form.getByLabel('Name', { exact: true }).fill('Fair');
  await form.getByRole('option', { name: 'Market stall' }).click();
  await form.getByRole('option', { name: 'Recipes' }).click();
  // Someone takes the first one while the form is open.
  state.projects[0].folders.push('market');
  state.refuse = { status: 409, code: 'revision_conflict' };
  await form.getByRole('button', { name: 'Create project' }).click();
  await expect(form.locator('#new-project-error')).toHaveText('Market stall is in another project now.');
  await expect(form.getByRole('option', { name: 'Market stall' })).toHaveCount(0);
  await expect(form.getByRole('option', { selected: true })).toHaveCount(0);
  await expect(form.getByRole('img', { name: 'Main folder' })).toHaveCount(0);
  await form.getByRole('button', { name: 'Create project' }).click();
  await expect(form.locator('#new-project-error')).toHaveText('Choose the folders again.');
  expect(state.sent).toHaveLength(1);
  await form.getByRole('option', { name: 'Recipes' }).click();
  await expect(form.getByRole('option', { selected: true }).getByRole('img', { name: 'Main folder' })).toBeVisible();
  await form.getByRole('button', { name: 'Create project' }).click();
  await expect(page.locator('h1')).toHaveText('Fair');
  expect(state.sent.at(-1)!.body).toMatchObject({ folder: 'recipes' });
});

test('arrow keys move through the pictures', async ({ page }) => {
  await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
  await page.getByRole('button', { name: 'Change picture' }).focus();
  await page.keyboard.press('Enter');
  const pictures = page.getByRole('radio');
  await expect(pictures.first()).toBeFocused();
  for (const [key, at] of [['ArrowRight', 1], ['ArrowDown', 7], ['ArrowLeft', 6], ['ArrowUp', 0], ['End', 17], ['Home', 0]] as const) {
    await page.keyboard.press(key);
    await expect(pictures.nth(at), key).toBeFocused();
  }
});
