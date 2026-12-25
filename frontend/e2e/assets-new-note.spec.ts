import { expect, test, type Page } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { openProjects, project, site } from './projects-mock.js';
import { visitPage } from './navigation.js';

const plus = (page: Page) => page.getByRole('button', { name: 'Add an asset' });
const form = (page: Page) => page.getByRole('form', { name: 'New page' });
const title = (page: Page) => form(page).getByLabel('Page title');
const choice = (page: Page) => form(page).getByRole('button', { name: 'Project', exact: true });
const setup = {
  names: ['bakery', 'suppliers', 'recipes', site],
  projects: [project('p1', 'Shop', ['suppliers', 'bakery'], { main: 'bakery' }), project('p2', 'Website', [site])],
};

async function newNote(page: Page) {
  await plus(page).click();
  await page.locator('.project-add').getByRole('button', { name: 'New note', exact: true }).click();
  await expect(title(page)).toBeFocused();
}

async function create(page: Page, book: string, head = '') {
  const sent = page.waitForRequest(request => request.method() === 'PUT' && request.url().endsWith('/pages/Doors.md'));
  await title(page).fill('Doors');
  await form(page).getByRole('button', { name: 'Create' }).click();
  const request = await sent;
  expect(request.url()).toContain(`/notebooks/${book}/pages/Doors.md`);
  expect(request.postDataJSON()).toEqual({ content: head + '# Doors\n\n', base_hash: '' });
  await expect(page).toHaveURL(new RegExp(`#notebook/${book}/Doors.md$`));
}

test('All projects offers only destinations, and creates in the chosen main notebook', async ({ page }) => {
  await openProjects(page, setup);
  await newNote(page);
  await expect(choice(page)).toHaveText('Recipes');
  await choice(page).click();
  const options = page.getByRole('listbox', { name: 'Project' }).getByRole('option');
  await expect(options).toHaveText(['Recipes', 'Shop']);
  await options.getByText('Shop').click();
  await create(page, 'bakery');
});

test('the filtered project and Research type determine where and what is written', async ({ page }) => {
  await openProjects(page, { ...setup, address: '#everything?group=p1&kind=research' });
  await newNote(page);
  await expect(choice(page)).toHaveText('Shop');
  await expect(form(page).getByRole('button', { name: 'Type: Research' })).toBeVisible();
  await create(page, 'bakery', '---\ntype: research\n---\n');
});

test('a filtered project without a notebook starts a request, not a note in another project', async ({ page }) => {
  await openProjects(page, setup);
  await expect(plus(page)).toBeVisible();
  await page.evaluate(() => { window.location.hash = '#everything?group=p2'; });
  await plus(page).click();
  await expect(page.locator('.project-add').getByRole('button', { name: 'New note', exact: true })).toHaveCount(0);
  await page.locator('.project-add').getByRole('button', { name: 'New request' }).click();
  await expect(page.getByRole('dialog').first()).toBeVisible();
});

test('All projects starts in the last project opened', async ({ page }) => {
  await openProjects(page, { ...setup, address: '#project/p1' });
  await expect(page.locator('.project-page')).toBeVisible();
  await visitPage(page, 'Assets');
  await newNote(page);
  await expect(choice(page)).toHaveText('Shop');
});

test('one project hides the choice and uses its latest notebook when the main folder is code', async ({ page }) => {
  await openProjects(page, { names: [site, 'suppliers', 'bakery'], projects: [project('p1', 'Shop', [site, 'suppliers', 'bakery'])], address: '#workbench' });
  await page.route('**/bakery/pages', route => route.fulfill({ json: { pages: [
    { file: 'new.md', title: 'Lease', updated_at: '2026-07-14T00:00:00Z' },
  ] } }));
  await visitPage(page, 'Assets');
  await newNote(page);
  await expect(form(page).locator('.select-trigger')).toHaveCount(0);
  await create(page, 'bakery');
});

test('reopening focuses the draft; Cancel and Escape return to plus', async ({ page }) => {
  await openProjects(page, setup);
  await newNote(page);
  await title(page).fill('Opening hours');
  await newNote(page);
  await expect(title(page)).toHaveValue('Opening hours');
  await form(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(form(page)).toHaveCount(0);
  await expect(plus(page)).toBeFocused();
  await newNote(page);
  await expect(title(page)).toHaveValue('');
  await page.keyboard.press('Escape');
  await expect(form(page)).toHaveCount(0);
  await expect(plus(page)).toBeFocused();
});

test('a refused create leaves the title and error in the form', async ({ page }) => {
  await openProjects(page, setup);
  await page.route('**/recipes/pages/Doors.md', route => route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'Read only.' } } }));
  await newNote(page);
  await title(page).fill('Doors');
  await title(page).press('Enter');
  await expect(form(page).getByText('Read only.')).toBeVisible();
  await expect(title(page)).toHaveValue('Doors');
});

test('empty Decisions starts a decision in a standalone project', async ({ page }) => {
  await openProjects(page, { ...setup, address: '#everything?kind=decision' });
  await page.locator('.every-empty').getByRole('button', { name: 'New note', exact: true }).click();
  await expect(title(page)).toBeFocused();
  await expect(form(page).getByRole('button', { name: 'Type: Decision' })).toBeVisible();
  await create(page, 'recipes', '---\ntype: decision\n---\n');
});

for (const available of [true, false]) test(`New request ${available ? 'in the menu' : 'in the menu without notebooks'}`, async ({ page }) => {
  await openProjects(page, available ? setup : { names: [site] });
  await plus(page).click();
  await page.locator('.project-add').getByRole('button', { name: 'New request' }).click();
  await expect(page.getByRole('dialog').first()).toBeVisible();
});

test('phone: long projects fit and the form has 44px targets', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openProjects(page, { ...setup, projects: [project('p1', 'A very long project name '.repeat(3), ['bakery', 'suppliers'])] });
  await newNote(page);
  await expect(choice(page)).toContainText('A very long');
  await expectNoHorizontalScroll(page);
  for (const control of [plus(page), choice(page), title(page), ...await form(page).getByRole('button').all()]) {
    const box = await control.boundingBox();
    expect(box?.height).toBeGreaterThanOrEqual(44);
    expect(box?.width).toBeGreaterThanOrEqual(44);
  }
});

for (const state of ['loading', 'failed'] as const) test(`+ offers no note while the notebook list is ${state}`, async ({ page }) => {
  await openProjects(page, { ...setup, address: '#workbench' });
  let ready = false;
  const asked: (() => void)[] = [];
  await page.route('**/ui/api/v1/folder/notebooks', async route => {
    if (ready) return route.fallback();
    if (state === 'failed') return route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'Refused.' } } });
    await new Promise<void>(done => asked.push(done));
    await route.fallback();
  });
  await visitPage(page, 'Assets');
  const noteChoice = page.locator('.project-add').getByRole('button', { name: 'New note', exact: true });
  if (state === 'loading') await expect.poll(() => asked.length).toBeGreaterThan(0);
  else await expect(page.locator('.everything-page').getByRole('button', { name: 'Try again' })).toBeVisible();
  await plus(page).click();
  await expect(page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true })).toBeVisible();
  await expect(noteChoice).toHaveCount(0);
  await page.keyboard.press('Escape');
  ready = true;
  if (state === 'loading') asked.forEach(done => done());
  else await page.locator('.everything-page').getByRole('button', { name: 'Try again' }).click();
  await plus(page).click();
  await expect(noteChoice).toBeVisible();
});

test('without a main notebook nothing is made until every page list is read', async ({ page }) => {
  await openProjects(page, { names: [site, 'suppliers', 'bakery'], projects: [project('p1', 'Shop', [site, 'suppliers', 'bakery'])], address: '#workbench' });
  let answer = () => {};
  const late = new Promise<void>(done => { answer = done; });
  await page.route('**/bakery/pages', async route => {
    await late;
    await route.fulfill({ json: { pages: [{ file: 'new.md', title: 'Lease', updated_at: '2026-07-14T00:00:00Z' }] } });
  });
  const sent: string[] = [];
  page.on('request', request => { if (request.method() === 'PUT') sent.push(request.url()); });
  await visitPage(page, 'Assets');
  await newNote(page);
  await title(page).fill('Doors');
  await expect(form(page).getByRole('button', { name: 'Create' })).toBeDisabled();
  await form(page).evaluate((element: HTMLFormElement) => element.requestSubmit());
  await page.waitForTimeout(300);
  expect(sent).toEqual([]);
  answer();
  await expect(form(page).getByRole('button', { name: 'Create' })).toBeEnabled();
  await create(page, 'bakery');
});

test('Try again on the list keeps the typed title and its project', async ({ page }) => {
  await openProjects(page, { ...setup, address: '#workbench' });
  let failing = true;
  await page.route('**/suppliers/pages', route => failing ? route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'Refused.' } } }) : route.fallback());
  await visitPage(page, 'Assets');
  await newNote(page);
  await choice(page).click();
  await page.getByRole('listbox', { name: 'Project' }).getByRole('option', { name: 'Shop' }).click();
  await title(page).fill('Doors');
  failing = false;
  await page.locator('.everything-page').getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.everything-page').getByRole('button', { name: 'Try again' })).toHaveCount(0);
  await expect(title(page)).toHaveValue('Doors');
  await expect(choice(page)).toHaveText('Shop');
  await create(page, 'bakery');
});

test('a folder someone else adds keeps the typed titles and joins the list', async ({ page }) => {
  const state = await openProjects(page, setup);
  const rows = page.locator('.every-row');
  await expect(rows.first()).toBeVisible();
  await newNote(page);
  await title(page).fill('Doors');
  state.names = [...state.names, 'garden'];
  await page.evaluate(() => { window.dispatchEvent(new Event('focus')); });
  await expect(rows.filter({ hasText: 'garden' })).not.toHaveCount(0);
  await expect(title(page)).toHaveValue('Doors');
  await form(page).getByRole('button', { name: 'Cancel' }).click();
  await plus(page).click();
  await page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true }).click();
  const field = page.getByRole('dialog', { name: 'New notebook' }).getByRole('textbox', { name: 'Title', exact: true });
  await field.fill('Launch');
  state.names = [...state.names, 'cafe'];
  await page.evaluate(() => { window.dispatchEvent(new Event('focus')); });
  await expect(rows.filter({ hasText: 'cafe' })).not.toHaveCount(0);
  await expect(field).toHaveValue('Launch');
});
