import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function discussion(page: Page, replyState?: () => string, teammate = false) {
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
  await page.route('**/ui/api/v1/threads/mentions', route => route.fulfill({ json: { thread, jobs, read_only: teammate } }));
  await page.route('**/ui/api/v1/threads/mentions/entries?*', route => {
    const state = replyState?.();
    if (state === 'error') return route.fulfill({ status: 500, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
    const rows = state ? [
      { ...entries[0], skipped_replies: [{ agent: 'codex', reason: 'not_ready' }] },
      { id: 'reply:job', kind: 'agent_reply', author_kind: 'agent', author: 'helper', author_name: 'Pi', created_at: now,
        reply_state: state, reply_to: 'comment', requested_by: 'alex', requested_by_name: 'Alex Smith',
        body: state === 'done' ? '**Ready** <img src=x onerror=alert(1)>' : 'private detail' },
    ] : entries;
    return route.fulfill({ json: { entries: rows, steerable_job_id: teammate ? undefined : 'notes', mention_choices: choices, has_more: false } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator('[data-thread-id="mentions"]').click();
  await expect(page.getByRole('list', { name: 'Discussion' })).toContainText('Thanks');
  return page.getByRole('textbox', { name: 'Add a comment' });
}

test('submitter can steer the next run from the existing comment box', async ({ page }) => {
  const input = await discussion(page);
  const option = page.getByRole('checkbox', { name: 'Steer on next run' });
  await option.check();
  await input.fill('Keep both versions');
  await page.route('**/threads/mentions/comments', async route => {
    const request = route.request();
    expect(request.headers()['idempotency-key']).toBeTruthy();
    expect(request.postDataJSON()).toEqual({ body: 'Keep both versions', steer_job_id: 'notes' });
    const entry = { id: 'note', kind: 'steer_note', author_kind: 'person', author: 'Alex', created_at: new Date().toISOString(), body: 'Keep both versions', delivery: 'next_run' };
    await page.route('**/threads/mentions/entries?*', read => read.fulfill({ json: { entries: [entry], steerable_job_id: 'notes', has_more: false } }));
    await route.fulfill({ json: { entry } });
  });
  await page.getByRole('button', { name: 'Steer', exact: true }).click();
  await expect(page.locator('[data-kind=steer_note]')).toContainText('Waiting for next run');
  await expect(input).toHaveValue('');
  await expect(option).not.toBeChecked();
});

test('teammates can comment but cannot steer', async ({ page }) => {
  const input = await discussion(page, undefined, true);
  await expect(input).toBeEditable();
  await expect(page.getByRole('checkbox', { name: 'Steer on next run' })).toHaveCount(0);
});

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

test('a pending agent reply refreshes in place with attribution and escaped Markdown', async ({ page }) => {
  let state = 'pending';
  await discussion(page, () => state);
  const row = page.locator('[data-kind=agent_reply]');
  await expect(row.locator('.discussion-byline')).toContainText('Pi');
  await expect(row).toContainText('Asked by Alex Smith');
  await expect(row).toContainText('Replying…');
  await expect(row).not.toContainText('private detail');
  state = 'done';
  await expect(row.locator('strong')).toHaveText('Ready', { timeout: 10000 });
  await expect(row).toContainText('<img src=x onerror=alert(1)>');
  await expect(row.locator('img')).toHaveCount(0);
  await expect(row).not.toContainText('Replying…');
});

test('a pending reply keeps polling after one failed read', async ({ page }) => {
  let state = 'pending';
  await discussion(page, () => state);
  const row = page.locator('[data-kind=agent_reply]');
  await expect(row).toContainText('Replying…');
  state = 'error';
  await page.waitForResponse(response => response.url().includes('/entries?') && response.status() === 500, { timeout: 10000 });
  state = 'done';
  await expect(row.locator('strong')).toHaveText('Ready', { timeout: 10000 });
});

test.describe('phone mentions', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 }, colorScheme: 'dark' });
  test('failed and skipped replies show a short note without Worker output', async ({ page }) => {
    await discussion(page, () => 'failed');
    const row = page.locator('[data-kind=agent_reply]');
    await expect(row).toContainText("Couldn't reply. Mention Pi again to retry.");
    await expect(row).not.toContainText('private detail');
    await expect(page.locator('[data-kind=comment]')).toContainText("Codex can't reply right now.");
  });
  test('tap a suggestion to insert a mention', async ({ page }) => {
    const input = await discussion(page);
    await input.fill('Please check @');
    await page.getByRole('option', { name: /Sam Jones/ }).tap();
    await expect(input).toHaveValue('Please check @Sam Jones ');
  });
});
