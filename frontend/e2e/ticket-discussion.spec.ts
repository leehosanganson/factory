import { test, expect } from './fixture.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';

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
