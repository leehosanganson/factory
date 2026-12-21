import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function discussion(page: Page) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const now = new Date().toISOString();
  const thread = { id: 'mentions', status: 'in_progress', title: 'Review the release notes', created_at: now, updated_at: now };
  const jobs = [{ id: 'notes', status: 'running', created_at: now, updated_at: now, specification: { repository: 'fixture', task: thread.title } }];
  const choices = [
    { kind: 'person', id: 'mira', name: 'Mira Chen' },
    { kind: 'person', id: 'sam', name: 'Sam Jones' },
    { kind: 'agent', id: 'codex', name: 'Codex' },
  ];
  const entries = [{ id: 'comment', kind: 'comment', author_kind: 'person', author: 'Alex', created_at: now,
    body: 'Thanks @Mira Chen! @codex can review the examples. @unknown <img src=x>', mentions: [choices[0], choices[2]] }];
  await page.route('**/ui/api/v1/threads?limit=50', route => route.fulfill({ json: { threads: [thread], has_more: false } }));
  await page.route('**/ui/api/v1/threads/mentions', route => route.fulfill({ json: { thread, jobs } }));
  await page.route('**/ui/api/v1/threads/mentions/entries?*', route => route.fulfill({ json: { entries, mention_choices: choices, has_more: false } }));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator('[data-thread-id="mentions"]').click();
  await expect(page.getByRole('list', { name: 'Discussion' })).toContainText('Thanks');
  return page.getByRole('textbox', { name: 'Add a comment' });
}

test('mention list supports keyboard selection and leaves unknown text escaped', async ({ page }) => {
  const input = await discussion(page);
  const body = page.locator('.discussion-text');
  await expect(body.locator('.mention')).toHaveText(['Person @Mira Chen', 'Agent @Codex']);
  await expect(body).toContainText('@unknown <img src=x>');
  await expect(body.locator('img')).toHaveCount(0);
  await input.fill('Thanks @');
  const list = page.getByRole('listbox', { name: 'Mention' });
  await expect(list.getByRole('option')).toHaveCount(3);
  await input.press('ArrowUp');
  await expect(list.getByRole('option', { selected: true })).toContainText('Codex');
  await input.press('ArrowDown');
  await input.press('Enter');
  await expect(input).toHaveValue('Thanks @Mira Chen ');
  await input.pressSequentially('@co');
  await input.press('Tab');
  await expect(input).toHaveValue('Thanks @Mira Chen @Codex ');
  await input.pressSequentially('@');
  await input.press('Escape');
  await expect(list).toBeHidden();
  await expect(input).toBeFocused();
});

test.describe('phone mentions', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 }, colorScheme: 'dark' });
  test('tap a suggestion to insert a mention', async ({ page }) => {
    const input = await discussion(page);
    await input.fill('Please check @');
    await page.getByRole('option', { name: /Sam Jones/ }).tap();
    await expect(input).toHaveValue('Please check @Sam Jones ');
  });
});
