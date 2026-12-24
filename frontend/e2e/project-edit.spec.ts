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
const phone = (page: Page) => page.viewportSize()!.width < 941;
const settled = (page: Page) => expect(cards(page)).toHaveCount(3);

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

for (const width of [1280, 390]) test.describe(`projects at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });

  test('one page shows every folder, the main one first, with the work of all of them', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await expect(page.locator('h1')).toHaveText('Bakery');
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    await expect(main(page).getByText('Sign the lease')).toBeVisible();
    await expect(main(page).getByText('Cinnamon buns')).toBeVisible();
    await main(page).getByRole('link', { name: 'Suppliers' }).scrollIntoViewIfNeeded();
    await expect(main(page).getByText('Hill Farm')).toBeVisible();
    await expect(page.getByRole('region', { name: 'Open goals' }).getByRole('link')).toHaveText(/Open the shop/);
    await expect(page.getByRole('region', { name: 'Open requests' }).getByRole('link')).toHaveText(['Order the oven', 'Menu on the website', 'Compare flour prices']);
    await expect(page.getByRole('img', { name: 'Main folder' })).toHaveCount(1);
    await expect(cards(page).first().getByRole('img', { name: 'Main folder' })).toBeVisible();
    const boxes = await Promise.all([0, 1, 2].map(async at => (await page.locator('.project-card').nth(at).boundingBox())!));
    if (width === 1280) {
      expect(boxes[1].y).toBe(boxes[2].y);
      expect(boxes[0].width).toBeGreaterThan(boxes[1].width * 1.9);
    } else expect(new Set(boxes.map(box => Math.round(box.width))).size).toBe(1);
    await expectNoHorizontalScroll(page);
    if (width === 390) for (const control of await main(page).locator('.page-head button, .folder-menu button').all()) {
      const box = (await control.boundingBox())!;
      expect(Math.min(box.width, box.height), await control.getAttribute('aria-label') ?? 'title').toBeGreaterThanOrEqual(44);
    }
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
    await expect(main(page).getByRole('button', { name: 'New request' })).toBeVisible();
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
    await expect(form.getByRole('option')).toHaveText([site, 'Market stall', 'Opening plan', 'Recipes', 'Suppliers']);
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(form.getByText('Give the project a name.')).toBeVisible();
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
    await expect(form.getByRole('option').filter({ has: page.getByRole('img', { name: 'Main folder' }) })).toHaveText(['Market stall']);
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
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await form.getByRole('option', { name: 'Market stall' }).click();
    await form.getByRole('option', { name: 'Recipes' }).click();
    await page.route('**/project-folders/recipes', route => route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'x' } } }));
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(page.locator('h1')).toHaveText('Fair');
    await expect(toast(page)).toContainText('The project is made, but Recipes could not be put in. Someone moved it first. Look again.');
    expect(state.projects[0].folders).toEqual(['market']);
  });

  for (const [code, status, words] of [
    ['project_limit', 409, 'You have as many projects as one person can make. Delete one first.'],
    ['projects_unavailable', 503, 'Projects cannot be changed now. Try again.'],
    ['not_found', 404, 'This project is not available.'],
    ['durable_store_required', 409, 'This server cannot keep projects.'],
  ] as const) test('a refusal keeps the form as it was: ' + code, async ({ page }) => {
    const state = await openProjects(page);
    const form = await newProject(page);
    await form.getByLabel('Name', { exact: true }).fill('Fair');
    await form.getByRole('option', { name: 'Recipes' }).click();
    state.refuse = { status, code };
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(form.getByText(words)).toBeVisible();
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
    const known = (description.components.schemas.ProjectPicture.enum as string[]).map(key => key ? key[0].toUpperCase() + key.slice(1) : 'Letter');
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    const button = page.getByRole('button', { name: 'Change picture' });
    await button.click();
    const pictures = page.getByRole('radio');
    expect((await pictures.evaluateAll(items => items.map(item => item.getAttribute('aria-label')))).sort()).toEqual(known.sort());
    await expect(page.getByRole('radio', { name: 'Bread' })).toBeFocused();
    await expect(page.getByRole('radio', { name: 'Bread' })).toBeChecked();
    await page.keyboard.press('ArrowRight');
    await page.keyboard.press('Enter');
    await expect(pictures).toHaveCount(0);
    await expect(button).toBeFocused();
    await expect.poll(() => state.projects[0].picture).toBe('pot');
    expect(state.sent).toEqual([{ method: 'PUT', path: '/project-groups/p1', body: { name: 'Bakery', picture: 'pot', revision: 1 } }]);
    await button.click();
    await page.getByRole('radio', { name: 'Letter' }).click();
    await expect(button).toHaveText(/^B/);
  });

  test('add folders, also one of another project, and take it all back', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery(), project('p2', 'Garden', ['recipes', 'names'])], address: '#project/p1' });
    await settled(page);
    await page.getByRole('button', { name: 'Add folders' }).click();
    const options = page.getByRole('option');
    await expect(options).toHaveText(['Market stall', 'Names' + 'Garden', 'Recipes' + 'Garden']);
    await expect(page.getByRole('button', { name: 'Add', exact: true })).toBeDisabled();
    await options.nth(0).click();
    await options.nth(1).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Market stall', 'Names', 'Suppliers']);
    await expect(toast(page)).toContainText('Added Market stall and Names');
    await expect(page.getByRole('button', { name: 'Add folders' })).toBeFocused();
    expect(state.projects.map(item => item.main)).toEqual(['bakery', 'recipes']);
    await undo(page).click();
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    expect(state.projects[1].folders).toEqual(['recipes', 'names']);
    // The main folder of a project with others cannot leave it.
    await page.getByRole('button', { name: 'Add folders' }).click();
    await page.getByRole('option', { name: 'Recipes' }).click();
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await expect(toast(page)).toContainText('Choose another main folder first.');
    await expect(undo(page)).toHaveCount(0);
  });

  test('the first folder of an empty project becomes the main one after one question', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair'), garden()], address: '#project/p1' });
    const add = main(page).getByRole('button', { name: 'Add folders' });
    await expect(add).toHaveCount(1);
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
    expect((await page.locator('.project-only .folder-caption').boundingBox())!.height).toBeLessThan(60);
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
    await expect(page.locator('h1')).toHaveText('Everything');
    await expect(page.locator('h1')).toBeFocused();
    expect((await links(page)).sort()).toEqual([site, 'Market stall', 'Names', 'Opening plan', 'Recipes', 'Suppliers'].sort());
  });

  test('a member of the project cannot choose who sees it', async ({ page }) => {
    await openProjects(page, { projects: [{ ...bakery(), can_manage: false }, garden()], role: 'submitter', address: '#project/p1', limited: ['suppliers'] });
    await expect(cardNames(page)).toHaveText(['Opening plan', site, 'Suppliers']);
    await expect(card(page, 'Opening plan')).toHaveCount(0);
    await expect(cards(page).nth(2).getByRole('img', { name: 'Only some people can open this' })).toBeVisible();
    await card(page, 'Suppliers').click();
    await expect(page.getByRole('button', { name: 'Take out' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Make main' })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.getByRole('button', { name: 'Project options' }).click();
    await expect(page.getByRole('button', { name: 'Rename' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Delete project' })).toHaveCount(0);
  });

  test('a server that cannot keep projects shows folders as before', async ({ page }) => {
    await openProjects(page, { editable: false, address: '#project/folder/bakery' });
    await expect(page.locator('h1')).toHaveText('Opening plan');
    await expect(main(page).getByRole('button', { name: 'New request' })).toBeVisible();
    expect((await links(page)).sort()).toEqual([site, 'Market stall', 'Names', 'Opening plan', 'Recipes', 'Suppliers'].sort());
    if (phone(page)) await page.getByRole('button', { name: 'More' }).click();
    await expect(page.getByRole('button', { name: 'New project' })).toHaveCount(0);
    if (phone(page)) await page.keyboard.press('Escape');
    await page.keyboard.press('Control+k');
    await expect(page.getByRole('option', { name: 'Everything' })).toBeVisible();
    await expect(page.getByRole('option', { name: 'New project' })).toHaveCount(0);
    await expect(page.locator('.picture-button, .project-name, .folder-menu')).toHaveCount(0);
  });

  test('a stored project without any control to change it', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], editable: false, address: '#project/p1' });
    await expect(page.locator('h1')).toHaveText('Bakery');
    await expect(cardNames(page)).toHaveCount(3);
    await expect(main(page).locator('.page-head button, .folder-caption button')).toHaveCount(0);
  });

  test('projects that cannot be read are not called missing', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()] });
    await links(page);
    state.unread = true;
    await page.evaluate(() => { location.hash = '#project/p9'; });
    await expect(main(page).getByText('Projects could not be loaded.')).toBeVisible();
    await expect(page.getByText('Not available')).toHaveCount(0);
    // A project already read stays, and says that it may be old.
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await expect(cardNames(page)).toHaveCount(3);
    await expect(main(page).getByText('Projects could not be loaded.')).toBeVisible();
    state.unread = false;
    await main(page).getByRole('button', { name: /again|Retry/ }).click();
    await expect(main(page).getByText('Projects could not be loaded.')).toHaveCount(0);
  });

  test('New project is there with a single folder', async ({ page }) => {
    await openProjects(page, { names: ['bakery'] });
    expect(await links(page)).toEqual(['Opening plan']);
    const form = await newProject(page);
    await expect(form.getByRole('option')).toHaveText(['Opening plan']);
    await page.keyboard.press('Escape');
    await expect(form).toHaveCount(0);
  });

  test('no accessibility problems on the page, the form and its lists', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await settled(page);
    const check = async (what: string) => {
      await page.evaluate(() => Promise.all(document.getAnimations().map(animation => animation.finished.catch(() => undefined))));
      const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(violations.map(item => `${item.id}: ${item.nodes[0].target}`), what).toEqual([]);
    };
    await check('page');
    await page.getByRole('button', { name: 'Add folders' }).click();
    await page.getByRole('option').first().click();
    await check('add list');
    await page.keyboard.press('Escape');
    const form = await newProject(page);
    await form.getByRole('option').first().click();
    await check('form');
    await form.getByRole('button', { name: 'Change picture' }).click();
    await check('pictures');
  });
});

test('everything by keyboard', async ({ page }) => {
  const state = await openProjects(page, { projects: [garden()] });
  await page.keyboard.press('Control+k');
  await page.keyboard.type('New project');
  await expect(page.getByRole('option', { name: 'New project' })).toBeVisible();
  await page.keyboard.press('Enter');
  const form = page.getByRole('dialog', { name: 'New project' });
  await expect(form.getByLabel('Name', { exact: true })).toBeFocused();
  await page.keyboard.type('Fair');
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
  await page.getByRole('button', { name: 'Add folders' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('combobox', { name: 'Find a folder' })).toBeFocused();
  await page.keyboard.type('Recipes');
  await page.keyboard.press('Enter');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(cardNames(page)).toHaveText(['Market stall', 'Recipes']);
  await expect(page.getByRole('button', { name: 'Add folders' })).toBeFocused();
  // Move one, then take the move back with Z.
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
  await expect(page.getByRole('radio', { name: 'Letter' })).toBeFocused();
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
