import { expect, test, type Page } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { openProjects, project, site } from './projects-mock.js';

const filter = '#everything?kind=notebook';
const sheet = (page: Page) => page.getByRole('dialog', { name: 'New notebook' });
const plus = (page: Page) => page.getByRole('button', { name: 'Add an asset' });
const title = (page: Page) => sheet(page).getByRole('textbox', { name: 'Title', exact: true });
const create = (page: Page) => sheet(page).getByRole('button', { name: 'Create notebook' }).click();

async function start(page: Page) {
  await plus(page).click();
  await page.locator('.project-add').getByRole('button', { name: 'New notebook', exact: true }).click();
  await expect(title(page)).toBeFocused();
}

for (const old of ['#notebooks', '#notebooks/new']) test(`${old} replaces the address without an extra Back step`, async ({ page }) => {
  await openProjects(page, { address: '#workbench' });
  await page.evaluate(hash => { location.hash = hash; }, old);
  if (old.endsWith('/new')) {
    await expect(title(page)).toBeFocused();
    await page.keyboard.press('Escape');
  }
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
  await expect(page.getByRole('button', { name: 'Notebooks', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await page.goBack();
  await expect(page).toHaveURL(/#workbench$/);
});

test('with only notebooks the plain address opens the filter and notebook links lead back there', async ({ page }) => {
  await openProjects(page, { address: '', names: ['bakery'] });
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
  await expect(page.locator('.every-count')).toHaveText('1 page');
  await page.locator('.every-link').click();
  await page.getByRole('link', { name: 'Back to assets' }).click();
  await expect(page).toHaveURL(/#everything\?kind=notebook$/);
});

test('phone: a teammate can use + before the first notebook and cancel back to +', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const state = await openProjects(page, { names: [site], role: 'submitter', projects: [project('p1', 'Shop', [site])], editable: false });
  await start(page);
  await expect(sheet(page).getByText('Project')).toHaveCount(0);
  await expectNoHorizontalScroll(page);
  await page.keyboard.press('Escape');
  await expect(plus(page)).toBeFocused();
  await start(page);
  await title(page).fill('Launch');
  await create(page);
  await expect(page).toHaveURL(/#notebook\/launch$/);
  expect(state.sent.map(item => item.body)).toEqual([{ title: 'Launch', template: 'blank' }]);
});

test('Assets defaults to no project and creates in the one chosen', async ({ page }) => {
  const state = await openProjects(page, { names: [site], projects: [project('p1', 'Shop', [site])] });
  await start(page);
  const choice = sheet(page).locator('#new-notebook-project');
  await expect(choice).toHaveText('No project');
  await choice.click();
  await page.getByRole('option', { name: 'Shop' }).click();
  await title(page).fill('Orders');
  await create(page);
  await expect(page).toHaveURL(/#notebook\/orders$/);
  expect(state.sent[0].body).toEqual({ title: 'Orders', template: 'blank', project: 'p1' });
});

test('the empty filter selects its project and a refusal keeps the title and shows the error', async ({ page }) => {
  const state = await openProjects(page, { address: filter + '&group=p1', names: [site], projects: [project('p1', 'Shop', [site])] });
  await page.locator('.every-empty').getByRole('button', { name: 'New notebook' }).click();
  await expect(sheet(page).locator('#new-notebook-project')).toHaveText('Shop');
  state.refuse = { status: 409, code: 'worker_outdated', message: 'Update the helper to add a notebook.' };
  await title(page).fill('Stock');
  await create(page);
  await expect(sheet(page)).toContainText('Update the helper to add a notebook.');
  await expect(title(page)).toHaveValue('Stock');
  expect(state.sent[0].body.project).toBe('p1');
});

test('the sheet opens in the middle of the screen, not against its top edge', async ({ page }) => {
  await openProjects(page, { names: [site] });
  await start(page);
  const box = (await sheet(page).boundingBox())!;
  const below = page.viewportSize()!.height - box.y - box.height;
  expect(Math.abs(box.y - below)).toBeLessThan(2);
});

test('the pages on a notebook card line up under its title', async ({ page }) => {
  await openProjects(page, { address: filter, names: ['bakery'] });
  await page.getByRole('button', { name: 'Show cards' }).click();
  const left = async (part: string) => (await page.locator(`.asset-card ${part}`).first().boundingBox())!.x;
  await expect(page.locator('.book-contents')).toBeVisible();
  expect(Math.abs(await left('.every-link') - await left('.book-contents > div > :last-child'))).toBeLessThan(1);
});
