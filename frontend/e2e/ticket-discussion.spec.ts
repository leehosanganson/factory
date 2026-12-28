import { test, expect } from './fixture.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';
import { openProjects } from './projects-mock.js';
import { signInAs } from './agents-mock.js';
import { mockAISetup } from './ai-setup-mocks.js';
import { openAccount } from './controls.js';

test('waiting tickets do not move the first setup steps on a phone', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockAISetup(page, { repositories: ['local'] });
  let release!: () => void;
  const hold = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/threads?**', async route => {
    await hold;
    await route.fulfill({ json: { threads: [ticket], has_more: false } });
  });
  await signInAs(page, info);
  const setup = page.getByRole('heading', { name: 'Get started' });
  const top = (await setup.boundingBox())!.y;
  release();
  await expect(page.getByRole('button', { name: 'Waiting for you: 1' })).toBeVisible();
  expect((await setup.boundingBox())!.y).toBe(top);
});

test('Assets tells working from ready to review by colour', async ({ page }) => {
  await openProjects(page, { address: '#everything' });
  const colour = (name: string) => page.getByRole('img', { name: 'Ticket: ' + name, exact: true }).first().evaluate(el => getComputedStyle(el).color);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    expect(await colour('Working')).not.toEqual(await colour('Ready to review'));
  }
});

test('an unsent comment survives a reload', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  const field = page.getByPlaceholder('Add a comment');
  await field.fill('Not sent yet');
  await page.reload();
  await expect(field).toHaveValue('Not sent yet');
  await page.route('**/threads/spring/comments', route => route.fulfill({ status: 503, json: { error: { code: 'unavailable' } } }));
  const comment = page.getByRole('button', { name: 'Comment', exact: true });
  await comment.click();
  await expect(comment).toBeEnabled();
  await page.reload();
  await expect(field).toHaveValue('Not sent yet');
});

test('an unsent comment stays on its own ticket and is gone once sent or cleared', async ({ page }, info) => {
  const other = todoRow('summer', 'Check colours');
  await mockTickets(page, [ticket, other]);
  await page.route('**/threads/spring/comments', route => route.fulfill({ json: {} }));
  await signIn(page, info);
  const field = page.getByPlaceholder('Add a comment');
  await page.locator('[data-thread-id="spring"]').click();
  await field.fill('Only for spring');
  await page.reload();
  await expect(field).toHaveValue('Only for spring');
  await page.goto(page.url().replace('spring', 'summer'));
  await expect(field).toHaveValue('');
  await page.goto(page.url().replace('summer', 'spring'));
  await expect(field).toHaveValue('Only for spring');
  await field.fill('');
  await page.reload();
  await expect(field).toHaveValue('');
  await field.fill('Send me');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(field).toHaveValue('');
  await page.reload();
  await expect(field).toHaveValue('');
});

test('signing out drops an unsent comment for the next person', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  await page.getByPlaceholder('Add a comment').fill('Private words');
  await page.reload();
  await expect(page.getByPlaceholder('Add a comment')).toHaveValue('Private words');
  await page.keyboard.press('Escape');
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  await expect(page.getByPlaceholder('Add a comment')).toHaveValue('');
});

test('the ticket leaves room below Board and above Complete', async ({ page }, info) => {
  await page.setViewportSize({ width: 1180, height: 820 });
  await mockTickets(page, [todoRow('blank', 'Check sizes')]);
  await signIn(page, info);
  const title = (await page.locator('h1').boundingBox())!;
  await page.locator('[data-thread-id="blank"]').click();
  const dialog = page.getByRole('dialog', { name: 'Ticket review' });
  const complete = dialog.getByRole('button', { name: 'Complete' });
  await expect(complete).toBeVisible();
  const facts = (await dialog.locator('.ticket-facts').boundingBox())!;
  expect.soft((await dialog.boundingBox())!.y).toBeGreaterThanOrEqual(title.y + title.height);
  expect((await complete.boundingBox())!.y - facts.y - facts.height).toBeGreaterThanOrEqual(8);
});

test('a phone on its side gives the ticket nearly the whole height', async ({ page }, info) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await mockTickets(page, [ticket]);
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  await expect.poll(async () => (await page.getByRole('dialog', { name: 'Ticket review' }).boundingBox())!.y).toBeLessThanOrEqual(32);
});

const ticket = todoRow('spring', 'Check [sizes](https://example.com/sizes)', { owner: 'alice', owner_name: 'Alice Ray', owner_mine: true });
const entries = Array.from({ length: 75 }, (_, i) => ({
  id: String(i), kind: i % 5 === 4 ? 'status' : 'comment', author: 'Bob Lee', author_kind: 'person',
  body: `Update ${i}`, created_at: ticket.created_at,
}));
const timeline = { entries, has_more: false, mention_choices: [{ id: 'codex', kind: 'agent', name: 'Codex' }] };

test('a card shows the link label, the ticket keeps the address and marks my turn', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  await signIn(page, info);
  await page.getByRole('button', { name: 'Check sizes', exact: true }).click();
  await expect(page.locator('[data-current-thread]')).toContainText('https://example.com/sizes');
  await expect(page.locator('#thread-assignee')).toHaveAccessibleName('Assignee: Alice Ray, waiting for you');
});

test('the latest exchange is within reach; folding and choosing a mention preserve typed text', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockTickets(page, [ticket]);
  await page.route('**/threads/*/entries?*', route => route.fulfill({ json: timeline }));
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  const recent = page.getByText('Update 74');
  const early = page.getByText('Update 1', { exact: true });
  await expect(recent).toBeInViewport();
  await expect(early).toBeHidden();
  const field = page.locator('#thread-comment');
  await field.fill('Check this');
  await page.getByRole('button', { name: 'Show 70 earlier' }).click();
  await expect(early).toBeVisible();
  await page.getByRole('button', { name: 'Show recent' }).click();
  await expect(early).toBeHidden();
  const mention = page.getByRole('button', { name: 'Mention' });
  await mention.click();
  await expect(page.getByRole('option', { name: /Codex/ })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(field).toHaveValue('Check this');
  await mention.click();
  await page.keyboard.press('Enter');
  await expect(field).toHaveValue('Check this @Codex ');
  await expect(field).toBeFocused();
});

test('events do not push the last words out of sight', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  const said = entries.filter(({ kind }) => kind === 'comment').slice(0, 8);
  const events = Array.from({ length: 6 }, (_, i) => ({ ...entries[4], id: `event-${i}`, body: `Event ${i}` }));
  await page.route('**/threads/*/entries?*', route => route.fulfill({ json: { ...timeline, entries: [...said, ...events] } }));
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  await expect(page.getByRole('button', { name: 'Show 4 earlier' })).toBeVisible();
  await expect(page.getByText(said[4].body, { exact: true })).toBeVisible();
  await expect(page.getByText(said[3].body, { exact: true })).toBeHidden();
});

test('retry shows the comments and keeps an unsent draft', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  let failed = true;
  await page.route('**/threads/*/entries?*', route => route.fulfill(failed ? { status: 503, json: {} } : { json: timeline }));
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  const field = page.locator('#thread-comment');
  await field.fill('Not sent');
  await expect(page.getByText('Could not refresh comments.')).toBeVisible();
  failed = false;
  await page.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(page.getByText('Update 74')).toBeVisible();
  await expect(field).toHaveValue('Not sent');
});
