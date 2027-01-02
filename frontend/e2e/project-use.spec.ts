import AxeBuilder from '@axe-core/playwright';
import { minimumButtonSize, nativeField } from './controls.js';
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
  await visitPage(page, 'Board');
  await page.locator('#new-request').click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await expect(form.getByLabel('Ticket title', { exact: true })).toBeFocused();
  return form;
}

const composer = (page: Page) => page.getByRole('dialog', { name: 'New ticket' });
const notebookForm = (page: Page) => page.getByRole('dialog', { name: 'Start notes' });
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

for (const from of ['project', 'goal']) {
  test(`criteria alone keep the original project when opening from another ${from}`, async ({ page }) => {
    await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people: [{ id: 'bob', name: 'Bob Lee' }] } }));
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p2' });
    await start(page, 'New ticket');
    const form = composer(page);
    await form.getByRole('button', { name: 'Add success criteria' }).click();
    await form.locator('#draft-criteria').fill('Seeds arrive by Friday');
    await form.locator('#draft-assignee').click();
    await page.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
    await page.keyboard.press('Escape');
    if (from === 'project') {
      await page.evaluate(() => { location.hash = '#project/p1'; });
      await start(page, 'New ticket');
    } else {
      const goal = { id: '1', project: 'bakery', name: 'Open the shop', closed: false };
      await page.route('**/ui/api/v1/goals/1', route => route.fulfill({ json: { goal, progress: { done: 0, total: 0 }, requests: [], pull_requests: [] } }));
      await page.evaluate(() => { location.hash = '#goal/1'; });
      await page.getByRole('button', { name: 'New ticket for this goal' }).click();
    }
    await expect(chosen(page)).toHaveText('Garden / Names');
    await expect(form.locator('#draft-criteria')).toHaveValue('Seeds arrive by Friday');
    await expect(form.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
    await expect(form.getByRole('button', { name: from === 'project' ? 'Move to Bakery / Opening plan' : 'Move to Open the shop' })).toBeVisible();
  });
}

for (const width of [1280, 390]) test.describe(`projects in use at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });
  // Assets also lists schedules. The fixture server's schedule belongs to a different project.
  test.beforeEach(async ({ page }) => {
    await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [] } }));
  });

  test('Everything filtered to a project shows all of its folders', async ({ page }) => {
    await openProjects(page, { projects: [garden(), bakery()] });
    await expect(row(page, 'Order the oven')).toContainText('Bakery / Opening plan');
    await expect(row(page, 'Paint the stall')).toContainText('Market stall');
    await expect(row(page, 'Paint the stall')).not.toContainText('/');
    await filter(page).click();
    // Projects first, each with its picture, then folders by name.
    await expect(options(page).locator('.assignee-option-name')).toHaveText(
      ['All projects', 'Bakery', 'Garden', `Bakery / ${site}`, 'Bakery / Opening plan', 'Bakery / Suppliers', 'Garden / Names', 'Market stall', 'Recipes']);
    await expect(options(page).filter({ has: page.locator('.project-picture[title="Bakery"], .project-picture[title="Garden"]') })).toHaveText(['Bakery', 'Garden']);
    // On a wide screen nothing is hidden below without a sign of it.
    if (width === 1280) expect(await page.locator('.select-list').evaluate(list => list.scrollHeight - list.clientHeight)).toBeLessThanOrEqual(0);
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
      await expect(page.locator('.every-notes')).toBeEmpty();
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

  test('New ticket names the project of a folder and sends the folder', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()] });
    const form = await newRequest(page);
    await form.getByLabel('Ticket title', { exact: true }).fill('Order flour');
    await form.locator('#draft-repository').click();
    await expect(options(page).first()).toBeVisible();
    await expect(options(page).locator('.assignee-option-name').filter({ hasText: 'Bakery / ' })).toHaveText([`Bakery / ${site}`, 'Bakery / Opening plan', 'Bakery / Suppliers']);
    // One that stands alone goes by its title too, after the projects.
    await expect(options(page).locator('.assignee-option-name')).toHaveText([`Bakery / ${site}`, 'Bakery / Opening plan', 'Bakery / Suppliers', 'Garden / Names', 'Market stall', 'Recipes']);
    await page.getByRole('option', { name: 'Market stall', exact: true }).click();
    await expect(nativeField(form.locator('#draft-repository'))).toHaveValue('market');
    await form.locator('#draft-repository').click();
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
        ['Bakery / Opening plan (bakery-2)', 'Bakery / Opening plan (bakery)', 'Garden / Names', 'Market stall']);
      await page.getByRole('option', { name: 'Bakery / Opening plan (bakery-2)' }).click();
      await expect(nativeField(form.locator('#draft-repository'))).toHaveValue('bakery-2');
    } finally { delete titles['bakery-2']; }
  });

  test('a folder called like its project reads as one name, and a folder of that name elsewhere is told apart', async ({ page }) => {
    titles['bakery-2'] = 'Garden';
    try {
      await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery']), project('p2', 'Garden', ['bakery-2'])], names: ['bakery', 'bakery-2', 'names'] });
      const form = await newRequest(page);
      await form.locator('#draft-repository').click();
      await expect(options(page).locator('.assignee-option-name')).toHaveText(['Bakery / Opening plan', 'Garden', 'Names']);
      await page.keyboard.press('Escape');
      await page.keyboard.press('Escape');
      await visitPage(page, 'Assets');
      await filter(page).click();
      await expect(options(page).locator('.assignee-option-name').filter({ hasText: 'Garden' })).toHaveCount(1);
      titles.names = 'Garden';
      await page.reload();
      const again = await newRequest(page);
      await again.locator('#draft-repository').click();
      await expect(options(page).locator('.assignee-option-name')).toHaveText(['Bakery / Opening plan', 'Garden / Garden (bakery-2)', 'Garden (names)']);
    } finally { delete titles['bakery-2']; titles.names = 'Names'; }
  });

  test('cards name the project when the board has several, and the folder when it has one', async ({ page }) => {
    const card = (id: string) => page.locator('.ticket').filter({ has: page.locator(`[data-thread-id="${id}"]`) }).locator('.ticket-project');
    const state = await openProjects(page, { projects: [bakery(), garden()] });
    await visitPage(page, 'Board');
    await expect(card('oven')).toHaveText('Bakery');
    await expect(card('menu')).toHaveText('Bakery');
    // This folder stands alone, so it is named itself.
    await expect(card('elsewhere')).toHaveText('Market stall');
    state.projects = [project('p1', 'Bakery', ['bakery', 'suppliers', site, 'market'])];
    await page.reload();
    await expect(card('oven')).toHaveText('Opening plan');
    await expect(card('menu')).toHaveText(site);
    await expect(card('elsewhere')).toHaveText('Market stall');
    state.projects = [];
    await page.reload();
    await expect(card('oven')).toHaveText('Opening plan');
    await expect(card('elsewhere')).toHaveText('Market stall');
  });

  test('cards name nothing when every request is in one folder', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()] });
    const row = { status: 'todo', state: 'todo', project: 'bakery', created_at: '2026-02-01T00:00:00Z', updated_at: '2026-02-01T00:00:00Z' };
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [{ ...row, id: 'a', title: 'Order flour' }, { ...row, id: 'b', title: 'Order sugar' }], has_more: false } }));
    await visitPage(page, 'Board');
    await page.reload();
    await expect(page.locator('.ticket')).toHaveCount(2);
    await expect(page.locator('.ticket')).toHaveText([/Order (flour|sugar)/, /Order (flour|sugar)/]);
    await expect(page.locator('.ticket-project')).toHaveCount(0);
    await expect(page.locator('.ticket')).not.toContainText(['Bakery', 'Bakery']);
  });

  test('This week and its copy name the project and the folder', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const item = { status: 'done', created_at: '2026-12-08T09:00:00Z', finished_at: '2026-12-09T10:00:00Z' };
    await page.route('**/ui/api/v1/digest**', route => route.fulfill({ json: {
      truncated: false, timezone: 'UTC', week_start: '2026-12-07', week_end: '2026-12-14', current_week_start: '2026-12-07',
      previous_week_start: '2026-11-30', next_week_start: '2026-12-14', counts: { finished: 3, needs_attention: 0, in_progress: 0, waiting: 0 },
      finished: [{ ...item, id: 'w1', title: 'Compare flour prices', project: 'suppliers' }, { ...item, id: 'w2', title: 'Order the oven', notebook: 'bakery' },
        { ...item, id: 'w3', title: 'Paint the stall', project: 'market' }],
      needs_attention: [], in_progress: [], waiting: [],
    } }));
    await openProjects(page, { projects: [garden(), bakery()] });
    await visitPage(page, 'This week');
    const line = (title: string) => page.locator('.digest-panel li').filter({ hasText: title });
    await expect(line('Compare flour prices')).toContainText('Bakery / Suppliers');
    await expect(line('Order the oven')).toContainText('Notes in Bakery / Opening plan');
    await expect(line('Paint the stall')).toContainText('Market stall');
    await expect(line('Paint the stall')).not.toContainText('/');
    await expectNoHorizontalScroll(page);
    if (width < 700) await page.getByRole('button', { name: 'More week actions' }).click();
    await page.getByRole('button', { name: 'Copy as text' }).click();
    await expect(page.locator('.digest-copied')).toBeVisible();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    expect(copied).toContain('project Bakery / Suppliers');
    expect(copied).toContain('notes in Bakery / Opening plan');
  });

  test('a request and the project checks name the project and the folder', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], role: 'operator' });
    await visitPage(page, 'Board');
    await page.locator('.ticket-open[data-thread-id="prices"]').click();
    await expect(page.locator('.request-details')).toContainText(`Project: Bakery / ${site}`);
    await page.evaluate(() => { window.location.hash = 'settings/checks'; });
    await expect(page.locator('.project-checks-name', { hasText: 'Bakery / Opening plan' })).toBeVisible();
    await expect(page.locator('.project-checks-name', { hasText: `Bakery / ${site}` })).toBeVisible();
    await expect(page.locator('.project-checks-name', { hasText: 'Market stall' })).toBeVisible();
  });

  test('a preview names its page when the notebook has another name', async ({ page }) => {
    const info = { file: 'plan.md', title: 'Week one', hash: 'w', updated_at: new Date(2026, 1, 3).toISOString() };
    await openProjects(page, { projects: [bakery(), garden()] });
    await page.route('**/folder/notebooks/bakery/pages{,?links=true}', route => route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } }));
    await page.evaluate(() => { window.location.hash = 'project/p1'; });
    const card = page.locator('.project-card').filter({ hasText: 'Week one' });
    await expect(card.getByRole('link')).toHaveText('Week one');
    await expect(card.locator('time')).toHaveAttribute('datetime', info.updated_at);
  });

  test('search from a project spans its notebooks and code but not the next project', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await expect(page.locator('.project-excerpt').first()).toBeVisible();
    if (width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('link', { name: 'Search this project' }).click();
    await expect(page).toHaveURL(/#everything\?group=p1$/);
    await expect(row(page, 'Compare flour prices')).toBeVisible();
    await expect(row(page, 'Menu on the website')).toBeVisible();
    await expect(row(page, 'Paint the stall')).toHaveCount(0);
  });

  test('folders have book and code marks even without a project', async ({ page }) => {
    await openProjects(page, { projects: [] });
    await expect(row(page, 'Order the oven').locator('.every-project')).toHaveText('Opening plan');
    await filter(page).click();
    await expect(options(page)).toHaveText(['All projects', site, 'Market stall', 'Opening plan', 'Recipes', 'Suppliers', 'Names'].sort((a, b) => a === 'All projects' ? -1 : b === 'All projects' ? 1 : a.localeCompare(b)));
    await expect(options(page).locator('.project-tile')).toHaveCount(6);
    await expect(options(page).locator('.project-picture[title="Notes"]')).toHaveCount(5);
    await expect(options(page).filter({ has: page.locator('.project-picture[title="Code"]') })).toHaveText([site]);
    await page.keyboard.press('Escape');
    const form = await newRequest(page);
    await form.locator('#draft-repository').click();
    await expect(options(page)).toHaveText(['Opening plan', 'Suppliers', 'Recipes', 'Market stall', 'Names', site]);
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

  test('a schedule shows its project and folder in full', async ({ page }) => {
    const schedule = { id: 'orders', status: 'active', cron: '30 10 * * 1-5', revision: 1, next_run_at: '2026-12-28T10:30:00Z' };
    await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [schedule] } }));
    await page.route('**/ui/api/v1/schedules/*', route => route.fulfill({ json: { ...schedule, repository: 'bakery', task: 'Prepare the order sheet' } }));
    await page.route('**/ui/api/v1/schedules/*/runs?*', route => route.fulfill({ json: { runs: [] } }));
    await openProjects(page, { projects: [bakery()] });
    await visitPage(page, 'Schedules');
    const name = page.locator('.schedule-row .folder-name');
    await expect(name).toHaveText('Bakery / Opening plan');
    for (const part of await name.locator('span').all()) expect(await part.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    await expectNoHorizontalScroll(page);
  });

  test('a long project name leaves a schedule room for its own, and an open row shows it whole', async ({ page }) => {
    const schedule = { id: 'orders', status: 'active', cron: '30 10 * * 1-5', revision: 1, next_run_at: '2026-12-28T10:30:00Z' };
    await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [schedule] } }));
    await page.route('**/ui/api/v1/schedules/*', route => route.fulfill({ json: { ...schedule, repository: 'bakery', task: 'Prepare the order sheet' } }));
    await page.route('**/ui/api/v1/schedules/*/runs?*', route => route.fulfill({ json: { runs: [] } }));
    const long = 'House renovation and the garden behind it';
    await openProjects(page, { projects: [{ ...bakery(), name: long }] });
    await visitPage(page, 'Schedules');
    if (page.viewportSize()!.width > 940) await page.setViewportSize({ width: 960, height: 800 });
    const project = page.locator('.schedule-row .folder-name');
    await expect(project).toHaveText(`${long} / Opening plan`);
    expect((await page.locator('.schedule-row .schedule-name').boundingBox())!.width).toBeGreaterThan(120);
    await page.getByRole('button', { name: 'Prepare the order sheet', exact: true }).click();
    // Each word is inside the row's project cell, none cut.
    expect(await page.locator('.schedule-row .schedule-project').evaluate(cell => {
      const edge = cell.getBoundingClientRect();
      const text = document.createRange();
      text.selectNodeContents(cell);
      return [...text.getClientRects()].every(box => box.right <= edge.right + 1 && box.bottom <= edge.bottom + 1)
        && [...cell.querySelectorAll('span')].every(part => part.scrollWidth <= part.clientWidth || getComputedStyle(part).display === 'inline');
    })).toBe(true);
    await expectNoHorizontalScroll(page);
  });

  test('goals show their project in full and line up what comes next', async ({ page }) => {
    const goal = (id: string, name: string, done: number) => ({ id, name, project: 'bakery', closed: false, progress: { total: 3, done, in_progress: 3 - done, needs_attention: 0 } });
    await openProjects(page, { projects: [bakery()] });
    await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [goal('g1', 'Grow wholesale orders', 1), goal('g2', 'Publish the summer menu for the whole neighbourhood', 3)] } }));
    await visitPage(page, 'Goals');
    const names = page.locator('.goal-card .folder-name');
    await expect(names).toHaveText(['Bakery / Opening plan', 'Bakery / Opening plan']);
    for (const part of await names.locator('span').all()) expect(await part.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    const starts = await page.locator('.goal-list .goal-next').evaluateAll(found => found.map(next => Math.round(next.getBoundingClientRect().left)));
    expect(starts).toHaveLength(2);
    expect(starts[0]).toBe(starts[1]);
    await expectNoHorizontalScroll(page);
  });

  test('a request started in a project has its folder chosen', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    await start(page, 'New ticket');
    const form = composer(page);
    await expect(form.getByLabel('Ticket title', { exact: true })).toBeFocused();
    await expect(chosen(page)).toHaveText('Bakery / Opening plan'); // The main one.
    await form.locator('#draft-repository').click();
    await page.getByRole('option', { name: 'Bakery / Suppliers', exact: true }).click();
    await page.keyboard.press('Escape');
    await expect(form).toBeHidden();
    // Next time it is the one this person used last here. One used in another project changes nothing.
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await start(page, 'New ticket');
    await expect(chosen(page)).toHaveText('Garden / Names');
    await expect(form.getByLabel('Ticket title', { exact: true })).toBeFocused(); // fill types where the focus is.
    await form.getByLabel('Ticket title', { exact: true }).fill('Weed the beds');
    expect(await send(page)).toBe('names');
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await start(page, 'New ticket');
    await expect(chosen(page)).toHaveText('Bakery / Suppliers');
    await expect(form.getByLabel('Ticket title', { exact: true })).toBeFocused();
    await form.getByLabel('Ticket title', { exact: true }).fill('Order flour');
    expect(await send(page)).toBe('suppliers');
  });

  test('an empty project starts tickets from Add without a second button in the body', async ({ page }) => {
    await openProjects(page, { projects: [garden()], address: '#project/p2' });
    await expect(page.locator('.first-steps')).toBeVisible();
    await expect(page.getByRole('main').getByRole('button', { name: 'New ticket' })).toHaveCount(0);
    if (width === 390) expect((await plus(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expectNoHorizontalScroll(page);
    await start(page, 'New ticket');
    await expect(chosen(page)).toHaveText('Garden / Names');
  });

  test('a project with notes but no open requests offers one where they would be', async ({ page }) => {
    await openProjects(page, { projects: [project('p2', 'Kitchen', ['recipes'])], address: '#project/p2' });
    const place = page.getByRole('complementary', { name: 'Project activity' }).getByRole('button', { name: 'New ticket' });
    await expect(place).toBeVisible();
    expect((await place.boundingBox())!.height).toBeGreaterThanOrEqual(await minimumButtonSize(page));
    await expectNoHorizontalScroll(page);
    await place.click();
    await expect(chosen(page)).toHaveText('Kitchen / Recipes');
  });

  test('a draft for another project stays as it is until the person moves it', async ({ page }) => {
    await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
    const form = composer(page);
    const text = form.getByLabel('Ticket title', { exact: true });
    const goal = page.locator('#draft-goal-value');
    await start(page, 'New ticket');
    await expect(text).toBeFocused(); // fill types where the focus is.
    await text.fill('Bake the first loaf');
    await form.locator('#draft-goal').click();
    await page.getByRole('option', { name: 'Open the shop' }).click();
    await page.keyboard.press('Escape');
    // Another folder of the same project is not forced on it.
    await page.evaluate(() => { location.hash = '#project/p1'; });
    await start(page, 'New ticket');
    await expect(chosen(page)).toHaveText('Bakery / Opening plan');
    await expect(goal).toHaveText('Open the shop');
    await expect(form.getByRole('button', { name: /^Move to/ })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await start(page, 'New ticket');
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
    await start(page, 'Start notes');
    const form = notebookForm(page);
    await expect(form.getByLabel('Title')).toBeFocused();
    await form.getByRole('button', { name: 'Create' }).click();
    await expect(form).toContainText('Give the notes a title.');
    await expect(form.getByLabel('Title')).toBeFocused();
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).include('.project-form').analyze()).violations).toEqual([]);
    await form.getByLabel('Title').fill('Rota');
    // A refusal keeps the title, and the next try makes one notebook.
    state.refuse = { status: 409, code: 'worker_outdated', message: 'Update the helper to add a notebook.' };
    await form.getByRole('button', { name: 'Create' }).click();
    await expect(form).toContainText('Update the helper to add a notebook.');
    await form.locator('#new-notebook-template').click();
    await page.getByRole('option', { name: 'Diary' }).click();
    await form.getByRole('button', { name: 'Create' }).click();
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
    await start(page, 'Start notes');
    await notebookForm(page).getByLabel('Title').fill('Rota');
    await page.keyboard.press('Enter');
    await expect(toast(page).locator('p')).toHaveText('Rota is made, but it is not in Bakery.');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    await expect(notebookForm(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#project\/p1$/);
    const add = toast(page).getByRole('button', { name: 'Add to Bakery' });
    await expect(add).toBeFocused();
    expect(state.sent).toHaveLength(1);
    // It is in the list of folders that can be put in, and the message offers the same at once.
    await start(page, 'Add folders');
    await expect(page.getByRole('option', { name: 'Rota' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expectNoHorizontalScroll(page);
    await add.click();
    await expect(toast(page)).toContainText('Added Rota');
    await expect(page.locator('.folder-caption').getByRole('link', { name: 'Rota' })).toBeVisible();
    expect(state.sent[1]).toEqual({ method: 'PUT', path: '/project-folders/rota', body: { project: 'p1', from: null } });
    await toast(page).getByRole('button', { name: 'Undo' }).click();
    await expect(page.locator('.folder-caption')).toHaveCount(3);
  });

  test('a new notebook in an empty project says who will see the project', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
    await expect(plus(page)).toHaveCount(0);
    await page.getByRole('main').getByRole('button', { name: 'Start notes' }).click();
    const form = notebookForm(page);
    await expect(form.getByRole('checkbox', { name: 'Show Fair to everyone who can open these notes' })).toBeChecked();
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).include('.project-form').analyze()).violations).toEqual([]);
    await expectNoHorizontalScroll(page);
    await form.getByLabel('Title').fill('Rota');
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/#notebook\/rota$/);
    expect(state.sent.map(item => [item.path, item.body])).toEqual([
      ['/folder/notebooks', { title: 'Rota', template: 'blank', project: 'p1' }], ['/project-groups/p1', { name: 'Fair', revision: 1, main: 'rota' }],
    ]);
    expect(state.projects[0]).toMatchObject({ main: 'rota', folders: ['rota'] });
  });

  test('a new notebook leaves the project unseen when that is not ticked, or when someone filled it meanwhile', async ({ page }) => {
    const state = await openProjects(page, { projects: [project('p1', 'Fair'), project('p2', 'Trip')], address: '#project/p1' });
    const form = notebookForm(page);
    const seen = form.getByRole('checkbox');
    const make = async (title: string) => {
      await page.getByRole('main').getByRole('button', { name: 'Start notes' }).click();
      await form.getByLabel('Title').fill(title);
    };
    await make('Rota');
    await seen.uncheck();
    await form.getByRole('button', { name: 'Create' }).click();
    await expect(page).toHaveURL(/#notebook\/rota$/);
    expect(state.projects[0]).toMatchObject({ main: null, folders: ['rota'] });
    await page.evaluate(() => { location.hash = '#project/p2'; });
    await make('Prices');
    await expect(seen).toBeChecked();
    Object.assign(state.projects[1], { main: 'names', folders: ['names'], revision: 2 });
    await form.getByRole('button', { name: 'Create' }).click();
    await expect.poll(() => state.projects[1].folders).toEqual(['names', 'prices']);
    await page.waitForTimeout(300);
    expect(state.projects[1].main).toBe('names');
    expect(state.sent.filter(item => item.method === 'PUT')).toEqual([]);
  });

  test('a project of code only offers a notebook where its pages would be', async ({ page }) => {
    await openProjects(page, { projects: [project('p1', 'Website', [site])], address: '#project/p1' });
    await expect(page.locator('.folder-caption')).toHaveCount(1);
    await page.locator('.project-folders').getByRole('button', { name: 'Start notes' }).click();
    await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(page.locator('.project-folders').getByRole('button', { name: 'Start notes' })).toBeFocused();
    await expectNoHorizontalScroll(page);
  });

  test('a server that cannot change projects still starts a request there', async ({ page }) => {
    await openProjects(page, { projects: [bakery()], editable: false, address: '#project/p1' });
    await expect(page.locator('.folder-caption')).toHaveCount(3);
    await plus(page).click();
    await expect(page.getByRole('main').getByRole('button', { name: 'Start notes' })).toHaveCount(0);
    await page.locator('.project-page').getByRole('button', { name: 'New ticket' }).click();
    await expect(chosen(page)).toHaveText('Bakery / Opening plan');
  });
});

test('a project that is gone makes no notebook', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await start(page, 'Start notes');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  state.refuse = { status: 404, code: 'not_found' };
  await page.keyboard.press('Enter');
  await expect(notebookForm(page)).toContainText('This project is not available.');
  await expect(notebookForm(page).getByLabel('Title')).toHaveValue('Rota');
  expect(state.sent).toHaveLength(1);
});

test('closing the form before the notebook is asked for makes none', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await start(page, 'Start notes');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  let read = () => {};
  const held = new Promise<void>(resolve => { read = resolve; });
  let asked = false;
  await page.route('**/ui/api/v1/project-groups', async route => { asked = true; await held; await route.fallback(); });
  await page.keyboard.press('Enter');
  await expect.poll(() => asked).toBe(true);
  await page.keyboard.press('Escape');
  await expect(notebookForm(page)).toHaveCount(0);
  const answered = page.waitForResponse(response => response.url().endsWith('/v1/project-groups'));
  read();
  await answered;
  await page.waitForTimeout(300);
  expect(state.sent).toEqual([]);
  await expect(toast(page)).toHaveCount(0);
});

test('a request added after the person left the page leaves no choice behind', async ({ page }) => {
  await openProjects(page, { projects: [bakery(), garden()], address: '#project/p1' });
  const form = composer(page);
  await start(page, 'New ticket');
  await expect(form.getByLabel('Ticket title', { exact: true })).toBeFocused();
  await form.getByLabel('Ticket title', { exact: true }).fill('Bake the first loaf');
  await form.locator('#draft-goal').click();
  await page.getByRole('option', { name: 'Open the shop' }).click();
  await form.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name: 'No one', exact: true }).click();
  let answer = () => {};
  const held = new Promise<void>(resolve => { answer = resolve; });
  let asked = false;
  await page.route('**/ui/api/v1/threads', async route => {
    asked = true;
    await held;
    await route.fulfill({ status: 201, json: { thread: { id: 'loaf', title: 'Bake the first loaf', status: 'todo', project: 'bakery', job_ids: [], created_at: '2026-02-09T09:00:00Z', updated_at: '2026-02-09T09:00:00Z' } } });
  });
  await page.route('**/ui/api/v1/threads/loaf/goal', route => route.fulfill({ json: {} }));
  await form.getByRole('button', { name: 'Add to Todo' }).click();
  await expect.poll(() => asked).toBe(true);
  await page.evaluate(() => { location.hash = '#project/p2'; });
  await expect(page.locator('h1')).toHaveText('Garden');
  answer();
  await expect.poll(() => page.evaluate(() => Object.keys(sessionStorage).concat(Object.keys(localStorage)).filter(key => key.includes('compose')))).toEqual([]);
  await start(page, 'New ticket');
  await expect(chosen(page)).toHaveText('Garden / Names');
  await expect(page.locator('#draft-goal-value')).not.toHaveText('Open the shop');
});

const signOut = async (page: Page) => {
  await page.getByRole('button', { name: 'Account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
};

test('the second try is not left for the next person who signs in', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  state.place = false;
  await start(page, 'Start notes');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  await page.keyboard.press('Enter');
  await expect(toast(page).getByRole('button', { name: 'Add to Bakery' })).toBeFocused();
  await signOut(page);
  await state.signIn();
  await expect(page.locator('h1')).toHaveText('Bakery');
  // The message slot fills a moment after the page.
  await page.waitForTimeout(500);
  await expect(toast(page)).toHaveCount(0);
  await expect(page.getByText('Rota is made')).toHaveCount(0);
});

test('a notebook answered after sign-out makes no main folder', async ({ page }) => {
  const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
  let answer = () => {};
  state.hold = new Promise<void>(resolve => { answer = resolve; });
  await page.getByRole('main').getByRole('button', { name: 'Start notes' }).click();
  await notebookForm(page).getByLabel('Title').fill('Rota');
  await page.keyboard.press('Enter');
  await expect.poll(() => state.sent.length).toBe(1);
  await page.keyboard.press('Escape');
  await signOut(page);
  answer();
  await expect.poll(() => state.names.includes('rota')).toBe(true);
  await page.waitForTimeout(500);
  expect(state.sent).toHaveLength(1);
  expect(state.projects[0].main).toBeNull();
});

test('a second try answered after sign-out makes no main folder', async ({ page }) => {
  const state = await openProjects(page, { projects: [project('p1', 'Fair')], address: '#project/p1' });
  state.place = false;
  await page.getByRole('main').getByRole('button', { name: 'Start notes' }).click();
  await notebookForm(page).getByLabel('Title').fill('Rota');
  await page.keyboard.press('Enter');
  let answer = () => {};
  await expect(toast(page).getByRole('button', { name: 'Add to Fair' })).toBeVisible();
  state.hold = new Promise<void>(resolve => { answer = resolve; });
  await toast(page).getByRole('button', { name: 'Add to Fair' }).click();
  await expect.poll(() => state.sent.at(-1)?.path).toBe('/project-folders/rota');
  await signOut(page);
  answer();
  await expect.poll(() => state.projects[0].folders).toEqual(['rota']);
  await page.waitForTimeout(500);
  expect(state.sent).toHaveLength(2);
  expect(state.projects[0].main).toBeNull();
});

test('Undo is not left for the next person who signs in', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  state.place = false;
  await start(page, 'Start notes');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  await page.keyboard.press('Enter');
  await toast(page).getByRole('button', { name: 'Add to Bakery' }).click();
  await expect(toast(page).getByRole('button', { name: 'Undo' })).toBeVisible();
  const { length } = state.sent;
  await signOut(page);
  await state.signIn();
  await expect(page.locator('h1')).toHaveText('Bakery');
  await page.waitForTimeout(500);
  await expect(toast(page)).toHaveCount(0);
  await page.keyboard.press('z');
  await page.waitForTimeout(500);
  expect(state.sent).toHaveLength(length);
});

test('a notebook waiting for its next try is not asked for after sign-out', async ({ page }) => {
  await page.clock.install();
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await start(page, 'Start notes');
  await notebookForm(page).getByLabel('Title').fill('Rota');
  state.refuse = { status: 503, code: 'notebook_unavailable' };
  await page.keyboard.press('Enter');
  await expect.poll(() => state.sent.length).toBe(1);
  await page.keyboard.press('Escape');
  await signOut(page);
  await page.clock.runFor(8000);
  await page.evaluate(() => fetch('/ui/session'));
  expect(state.sent).toHaveLength(1);
});

test('the second try keeps the answer about who sees the project', async ({ page }) => {
  const state = await openProjects(page, { projects: [project('p1', 'Fair'), project('p2', 'Trip')], address: '#project/p1' });
  state.place = false;
  const make = async (title: string) => {
    await page.getByRole('main').getByRole('button', { name: 'Start notes' }).click();
    await notebookForm(page).getByLabel('Title').fill(title);
  };
  await make('Rota');
  await page.keyboard.press('Enter');
  await toast(page).getByRole('button', { name: 'Add to Fair' }).click();
  await expect(toast(page)).toContainText('Added Rota');
  expect(state.projects[0]).toMatchObject({ main: 'rota', folders: ['rota'] });
  await page.evaluate(() => { location.hash = '#project/p2'; });
  await make('Prices');
  await notebookForm(page).getByRole('checkbox').uncheck();
  await notebookForm(page).getByRole('button', { name: 'Create' }).click();
  await toast(page).getByRole('button', { name: 'Add to Trip' }).click();
  await expect(toast(page)).toContainText('Added Prices');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(state.projects[1]).toMatchObject({ main: null, folders: ['prices'] });
});

test('a folder is found by its folder name', async ({ page }) => {
  titles.oven = 'Kiln';
  try {
    await openProjects(page, { projects: [garden()], names: ['names', 'market', 'oven'] });
    await filter(page).click();
    await page.keyboard.type('oven');
    await expect(options(page).locator('.assignee-option-name')).toHaveText(['Kiln']);
  } finally { delete titles.oven; }
});

test('starting work by keyboard only', async ({ page }) => {
  await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  await expect(page.locator('.folder-caption')).toHaveCount(3);
  await plus(page).focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New ticket' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('.project-add').getByRole('button', { name: 'New note', exact: true })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(plus(page)).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New ticket' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('.project-add').getByRole('button', { name: 'New note', exact: true })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(notebookForm(page).getByLabel('Title')).toBeFocused();
  await page.keyboard.type('Rota');
  await page.keyboard.press('Enter');
  await expect(page.locator('h1')).toHaveText('Rota');
  await page.goBack();
  await plus(page).focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('main').getByRole('button', { name: 'New ticket' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(composer(page).getByLabel('Ticket title', { exact: true })).toBeFocused();
});

test('a late answer moves nobody', async ({ page }) => {
  const state = await openProjects(page, { projects: [bakery()], address: '#project/p1' });
  let answer = () => {};
  const late = async (title: string) => {
    state.hold = new Promise<void>(resolve => { answer = resolve; });
    await start(page, 'Start notes');
    await notebookForm(page).getByLabel('Title').fill(title);
    await page.keyboard.press('Enter');
    await expect.poll(() => state.sent.at(-1)?.body.title).toBe(title);
    await page.keyboard.press('Escape');
  };
  await late('Rota');
  await page.evaluate(() => { location.hash = '#everything'; });
  await expect(page.locator('h1')).toHaveText('Assets');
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
  await expect(page.locator('h1')).toHaveText('Bakery');
  // The message slot fills a moment after the page.
  await page.waitForTimeout(500);
  await expect(toast(page)).toHaveCount(0);
});
