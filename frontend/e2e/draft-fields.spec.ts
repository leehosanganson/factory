import { test, expect } from './fixture.js';
import { chooseProject } from './controls.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const width of [390, 1440]) {
  test(`adds a Todo ticket with details and a due date by keyboard at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    const state = await mockTickets(page, [todoRow('one', 'Book the room', { position: 10 })]);
    let due: string | undefined;
    await page.route('**/ui/api/v1/threads/*/due-date', route => {
      due = route.request().postDataJSON().due_date;
      return route.fulfill({ json: { due_date: due } });
    });
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await expect(title).toBeFocused();
    await title.fill('Write the agenda');
    await chooseProject(page, 'fixture');
    await page.locator('#draft-state').click();
    await page.getByRole('option', { name: 'Todo' }).click();
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: No one');
    const form = page.getByRole('dialog', { name: 'New ticket' });
    await form.getByRole('button', { name: 'Due', exact: true }).click();
    await page.getByRole('button', { name: 'Tomorrow', exact: true }).click();
    await form.getByRole('button', { name: 'Priority', exact: true }).click();
    await page.getByRole('menuitemradio', { name: 'High' }).click();
    await form.getByRole('button', { name: 'Labels', exact: true }).click();
    const label = page.getByRole('combobox', { name: 'Find or create a label' });
    await label.fill('Meetings');
    await label.press('Enter');
    await label.press('Escape');
    const body = form.getByLabel('Description');
    await body.fill('Include the minutes.');
    await body.press('Control+Enter');
    await expect(form).toBeHidden();
    expect(state.created).toEqual([{ repository: 'fixture', task: 'Write the agenda\nInclude the minutes.', start: false }]);
    expect(state.fieldPuts.map(put => put.body)).toEqual(expect.arrayContaining([{ priority: 'high' }, { labels: ['Meetings'] }]));
    expect(due).toEqual(await page.evaluate(() => {
      const tomorrow = new Date();
      tomorrow.setDate(tomorrow.getDate() + 1);
      return tomorrow.toLocaleDateString('sv-SE');
    }));
  });
}

test('an example opens for editing and does not start work', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.getByRole('button', { name: 'Write a welcome note' }).click();
  await expect(page.getByPlaceholder('Ticket title')).toHaveValue('Write a welcome note');
  expect(state.created).toEqual([]);
});

test('Add in the Todo lane submits and keeps the title ready', async ({ page }, info) => {
  const state = await mockTickets(page, [todoRow('one', 'Book the room', { position: 10 })]);
  await signIn(page, info);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  const add = page.getByRole('form', { name: 'Add to Todo' });
  await add.getByLabel('Title').fill('Write the minutes');
  await add.getByRole('button', { name: 'Add', exact: true }).click();
  await expect.poll(() => state.created.length).toBe(1);
  await expect(add.getByLabel('Title')).toBeFocused();
});

test('reopening a draft keeps the text and priority; a failed detail does not resend it', async ({ page }, info) => {
  const state = await mockTickets(page, [todoRow('one', 'Book the room', { position: 10 })]);
  await page.route('**/ui/api/v1/threads/*/priority', route => route.abort());
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('Write a review');
  await chooseProject(page, 'fixture');
  await page.getByLabel('Description').fill('Check the kitchen.');
  await page.getByRole('dialog').getByRole('button', { name: 'Priority', exact: true }).click();
  await page.getByRole('menuitemradio', { name: 'High' }).click();
  await page.keyboard.press('Escape');
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(title).toHaveValue('Write a review');
  await expect(page.getByLabel('Description')).toHaveValue('Check the kitchen.');
  await expect(page.getByRole('dialog').getByRole('button', { name: 'Priority: High' })).toBeVisible();
  await page.locator('#draft-state').click();
  await page.getByRole('option', { name: 'Todo' }).click();
  await title.press('Control+Enter');
  await expect(page.getByText(/Ticket added, but some details/)).toBeVisible();
  expect(state.created).toHaveLength(1);
});

for (const width of [390, 1440]) {
  test(`the search in the assignee list stands above the names at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await mockTickets(page, []);
    await signIn(page, info);
    await page.keyboard.press('c');
    await page.locator('#draft-assignee').click();
    const search = page.getByRole('searchbox', { name: 'Find people or agents' });
    await expect(search).toBeVisible();
    // The list slides in, so places read one after another count only once it stands still.
    await expect(async () => {
      const [field, first, menu] = await Promise.all([search, page.locator('.assignee-menu .assignee-option').first(), page.locator('.assignee-menu:visible')].map(part => part.boundingBox()));
      expect(field!.height).toBeLessThan(56);
      expect(field!.width).toBeGreaterThan(menu!.width * 0.9);
      expect(first!.y).toBeGreaterThan(field!.y + field!.height - 1);
    }).toPass({ timeout: 5000 });
  });
}
