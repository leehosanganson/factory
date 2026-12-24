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

const composer = (page: Page) => page.getByRole('dialog', { name: 'New request' });
const notebookForm = (page: Page) => page.getByRole('dialog', { name: 'New notebook' });
const chosen = (page: Page) => page.locator('#draft-repository-value');
const toast = (page: Page) => page.locator('[data-toast]');
const plus = (page: Page) => page.getByRole('button', { name: 'Add to project' });

// start chooses from the + of a project's page.
async function start(page: Page, what: string) {
  await plus(page).click();
  await page.locator('.project-add').getByRole('button', { name: what, exact: true }).click();
}

// send starts the request of the open form and returns the folder it was sent for.
async function send(page: Page) {
  await page.route('**/ui/api/v1/threads', route => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Later.' } } }));
  const sent = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
  await page.locator('#assign-request').click();
  return (await sent).postDataJSON().repository;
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
    // The search and every name fit in the list.
    const search = page.getByRole('searchbox', { name: 'Find a project' });
    expect(await search.evaluate(field => {
      const list = field.closest('.select-list')!.getBoundingClientRect(), box = field.getBoundingClientRect();
      return box.left >= list.left && box.right <= list.right;
    })).toBe(true);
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
    expect(await send(page)).toBe('suppliers');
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

  test('a request started in a project has its folder chosen', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await start(page, 'New request');
    const form = composer(page);
    await expect(form.getByLabel('Request', { exact: true })).toBeFocused();
    await expect(chosen(page)).toHaveText('Bakery / Opening plan'); // The main one.
    await form.locator('#draft-repository').click();
    await page.getByRole('option', { name: 'Bakery / Suppliers', exact: true }).click();
    await page.keyboard.press('Escape');
    await expect(form).toBeHidden();
    // Next time it is the one this person used last here. One used in another project changes nothing.
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await start(page, 'New request');
    await expect(chosen(page)).toHaveText('Garden / Names');
    await form.getByLabel('Request', { exact: true }).fill('Weed the beds');
    expect(await send(page)).toBe('names');
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await start(page, 'New request');
    await expect(chosen(page)).toHaveText('Bakery / Suppliers');
    await form.getByLabel('Request', { exact: true }).fill('Order flour');
    expect(await send(page)).toBe('suppliers');
  });

  test('a project without open requests offers one where they would be', async ({ page }) => {
    await openProjects(page, { projects: [garden()], address: '#project/p2' });
    const place = page.getByRole('complementary', { name: 'Project activity' }).getByRole('button', { name: 'New request' });
    await expect(place).toBeVisible();
    expect((await place.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expectNoHorizontalScroll(page);
    await place.click();
    await expect(chosen(page)).toHaveText('Garden / Names');
  });

  test('a draft for another project stays as it is until the person moves it', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    const form = composer(page);
    const text = form.getByLabel('Request', { exact: true });
    const goal = page.locator('#draft-goal-value');
    await start(page, 'New request');
    await text.fill('Bake the first loaf');
    await form.locator('#draft-goal').click();
    await page.getByRole('option', { name: 'Open the shop' }).click();
    await page.keyboard.press('Escape');
    // Another folder of the same project is not forced on it.
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await start(page, 'New request');
    await expect(chosen(page)).toHaveText('Bakery / Opening plan');
    await expect(goal).toHaveText('Open the shop');
    await expect(form.getByRole('button', { name: /^Move to/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await start(page, 'New request');
    await expect(text).toHaveValue('Bake the first loaf');
    await expect(chosen(page)).toHaveText('Bakery / Opening plan');
    await expect(goal).toHaveText('Open the shop');
    const move = form.getByRole('button', { name: 'Move to Garden / Names' });
    if (width === 390) expect((await move.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expectNoHorizontalScroll(page);
    await move.click();
    await expect(chosen(page)).toHaveText('Garden / Names');
    await expect(text).toHaveValue('Bake the first loaf');
    await expect(text).toBeFocused();
    await expect(move).toHaveCount(0);
    expect(await send(page)).toBe('names');
  });

  test('a new notebook is put in the project and opened', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], limited: ['suppliers', 'rota'], address: '#project/p1' });
    await start(page, 'New notebook');
    const form = notebookForm(page);
    await expect(form.getByLabel('Title')).toBeFocused();
    await form.getByRole('button', { name: 'Create notebook' }).click();
    await expect(form).toContainText('Give the notebook a title.');
    await expect(form.getByLabel('Title')).toBeFocused();
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).include('.project-form').analyze()).violations).toEqual([]);
    await form.getByLabel('Title').fill('Rota');
    // A refusal keeps the title, and the next try makes one notebook.
    state.refuse = { status: 409, code: 'worker_outdated', message: 'Update the Worker to add a notebook.' };
    await form.getByRole('button', { name: 'Create notebook' }).click();
    await expect(form).toContainText('Update the Worker to add a notebook.');
    await form.locator('#new-notebook-template').click();
    await page.getByRole('option', { name: 'Diary' }).click();
    await form.getByRole('button', { name: 'Create notebook' }).click();
    await expect(page).toHaveURL(/#notebook\/rota$/);
    await expect(page.locator('h1')).toHaveText('Rota');
    await expect(page.locator('h1')).toBeFocused();
    expect(state.sent.map(item => item.body)).toEqual([{ title: 'Rota', template: 'blank', project: 'p1' }, { title: 'Rota', template: 'diary', project: 'p1' }]);
    expect(state.projects[0]).toMatchObject({ main: 'bakery', revision: 1 });
    await page.goBack();
    // It is not the main one, and shows that only its maker can open it.
    const card = page.locator('.folder-caption').filter({ hasText: 'Rota' });
    await expect(card.getByRole('link', { name: 'Rota' })).toBeVisible();
    await expect(card.getByRole('img', { name: 'Only some people can open this' })).toBeVisible();
    await expect(card.getByRole('img', { name: 'Main folder' })).toHaveCount(0);
  });

  test('a new notebook that could not be put in is said to be made', async ({ page }) => {
    const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
    state.place = false;
    await start(page, 'New notebook');
    await notebookForm(page).getByLabel('Title').fill('Rota');
    await page.keyboard.press('Enter');
    await expect(toast(page)).toHaveText('Rota is made, but it is not in Bakery.');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await expect(notebookForm(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#project\/p1$/);
    await expect(plus(page)).toBeFocused();
    expect(state.sent).toHaveLength(1);
    // It is in the list of folders that can be put in.
    await start(page, 'Add folders');
    await expect(page.getByRole('option', { name: 'Rota' })).toBeVisible();
  });

  test('a new notebook in an empty project asks before it is the main folder', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await expect(plus(page)).toHaveCount(0);
    await page.getByRole('main').getByRole('button', { name: 'New notebook' }).click();
    const form = notebookForm(page);
    await form.getByLabel('Title').fill('Rota');
    await page.keyboard.press('Enter');
    const question = page.getByRole('dialog', { name: 'Make Rota the main folder?' });
    await expect(question).toContainText('Everyone who can open Rota will see this project’s name.');
    await question.getByRole('button', { name: 'Cancel' }).click();
    await expect(question).toHaveCount(0);
    await expect(form.getByLabel('Title')).toHaveValue('Rota');
    expect(state.sent).toEqual([]);
    await form.getByRole('button', { name: 'Create notebook' }).click();
    await question.getByRole('button', { name: 'Make main' }).click();
    await expect(page).toHaveURL(/#notebook\/rota$/);
    expect(state.sent.map(item => [item.path, item.body])).toEqual([
      ['/folder/notebooks', { title: 'Rota', template: 'blank', project: 'p1' }], ['/project-groups/p1', { name: 'Fair', revision: 1, main: 'rota' }],
    ]);
    expect(state.projects[0]).toMatchObject({ main: 'rota', folders: ['rota'] });
  });

  test('a project of code only offers a notebook where its pages would be', async ({ page }) => {
    await openProjects(page, { projects: [project('p1', 'Website', [site])], address: '#project/p1' });
    await expect(page.locator('.folder-caption')).toHaveCount(1);
    await page.locator('.project-only').getByRole('button', { name: 'New notebook' }).click();
    await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(page.locator('.project-only').getByRole('button', { name: 'New notebook' })).toBeFocused();
    await expectNoHorizontalScroll(page);
  });

  test('a server that cannot change projects still starts a request there', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], editable: false, address: '#project/p1' });
    await expect(page.locator('.folder-caption')).toHaveCount(3);
    await expect(plus(page)).toHaveCount(0);
    await expect(page.getByRole('main').getByRole('button', { name: 'New notebook' })).toHaveCount(0);
    await page.locator('.project-page').getByRole('button', { name: 'New request' }).click();
    await expect(chosen(page)).toHaveText('Bakery / Opening plan');
  });
});

test('a project that is gone makes no notebook', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await start(page, 'New notebook');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  state.refuse = { status: 404, code: 'not_found' };
  await page.keyboard.press('Enter');
  await expect(notebookForm(page)).toContainText('This project is not available.');
  await expect(notebookForm(page).getByLabel('Title')).toHaveValue('Rota');
  expect(state.sent).toHaveLength(1);
});

test('starting work by keyboard only', async ({ page }) => {
  await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await expect(page.locator('.folder-caption')).toHaveCount(3);
  await plus(page).focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New request' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(plus(page)).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New request' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
  await page.keyboard.type('Rota');
  await page.keyboard.press('Enter');
  await expect(page.locator('h1')).toHaveText('Rota');
  await page.goBack();
  await plus(page).focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New request' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(composer(page).getByLabel('Request', { exact: true })).toBeFocused();
});

test('a late answer moves nobody', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  let answer = () => {};
  const late = async (title: string) => {
    state.hold = new Promise<void>(resolve => { answer = resolve; });
    await start(page, 'New notebook');
    await notebookForm(page).getByLabel('Title').fill(title);
    await page.keyboard.press('Enter');
    await expect.poll(() => state.sent.at(-1)?.body.title).toBe(title);
    await page.keyboard.press('Escape');
  };
  await late('Rota');
  await page.evaluate(() => { location.hash = '#everything'; });
  await expect(page.locator('h1')).toHaveText('Everything');
  answer();
  await expect(toast(page)).toHaveText('Rota is made.');
  await expect(page).toHaveURL(/#everything$/);
  await page.evaluate(() => { location.hash = '#project/p1'; });
  await late('Prices');
  await page.getByRole('button', { name: 'Account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  answer();
  await expect.poll(() => state.names.includes('prices')).toBe(true);
  await page.evaluate(() => new Promise(done => setTimeout(done, 700)));
  await state.signIn();
  await expect(page.locator('h1')).toBeVisible();
  await expect(toast(page)).toHaveCount(0);
});
