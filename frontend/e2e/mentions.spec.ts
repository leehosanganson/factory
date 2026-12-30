import { readFile } from 'node:fs/promises';
import { expect, test, type Page, type Route } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// steer.now says whether the running agent can read a note now; steer.notes are extra timeline rows.
type Steer = { question?: string; review?: boolean; unavailable?: () => boolean; now?: () => boolean; notes?: () => unknown[]; ended?: () => boolean };

async function discussion(page: Page, replyState?: () => string, teammate = false, steer: Steer = {}) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const now = new Date().toISOString();
  const thread = { id: 'mentions', status: steer.question ? 'needs_answer' : steer.review ? 'done' : 'in_progress', title: 'Review the release notes', created_at: now, updated_at: now };
  const jobs = [{ id: 'notes', status: steer.question || steer.review ? 'succeeded' : 'running', awaiting_answer: steer.question ? { question: steer.question } : undefined, can_accept: steer.review, created_at: now, updated_at: now, specification: { repository: 'fixture', task: thread.title } }];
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
    const extra = steer.notes?.() ?? [];
    const rows = state ? [
      { ...entries[0], skipped_replies: [{ agent: 'codex', reason: 'not_ready' }] },
      { id: 'reply:job', kind: 'agent_reply', author_kind: 'agent', author: 'helper', author_name: 'Pi', created_at: now,
        reply_state: state, reply_to: 'comment', requested_by: 'alex', requested_by_name: 'Alex Smith',
        body: state === 'done' ? '**Ready** <img src=x onerror=alert(1)>' : 'private detail' },
    ] : [...entries, ...extra];
    return route.fulfill({ json: { entries: rows, steerable_job_id: teammate || steer.ended?.() ? undefined : 'notes', steerable_now: !teammate && !steer.ended?.() && (steer.now?.() ?? true), mention_choices: steer.unavailable?.() ? choices.slice(0, 2) : choices, unavailable_agents: steer.unavailable?.() ? choices.slice(2) : [], has_more: false } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator('[data-thread-id="mentions"]').click();
  await expect(page.getByRole('list', { name: 'Discussion' })).toContainText(/Thanks|Show \d+ earlier/);
  return page.getByRole('textbox', { name: 'Add a comment' });
}

test('only a resolved agent mention replaces Send back with Comment', async ({ page }) => {
  const input = await discussion(page, undefined, false, { review: true });
  const back = page.getByRole('button', { name: 'Send back', exact: true });
  const comment = page.getByRole('button', { name: 'Comment', exact: true });
  await input.fill('@Mira Chen @unknown @codex-tools [Ask @Codex](#asset/A-12)');
  await expect(back).toBeVisible();
  await input.fill('@Codex make tickets');
  await expect(comment).toBeVisible();
  await expect(back).toHaveCount(0);
  await input.fill('Make it shorter');
  await expect(back).toBeVisible();
  const body = 'Please @CODEX make tickets';
  await input.fill(body);
  const sent: unknown[] = [];
  await page.route('**/threads/mentions/comments', route => {
    sent.push(route.request().postDataJSON());
    return route.fulfill({ status: 500, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
  });
  await input.press('Enter');
  await expect.poll(() => sent).toEqual([{ body, reply_only: true }]);
  await expect(page.getByRole('button', { name: /Try again.*make tickets/ })).toBeVisible();
  await expect(input).toHaveValue('');
});

test('an agent mention in an answer still answers the question', async ({ page }) => {
  await discussion(page, undefined, false, { question: 'Which copy?', ended: () => true });
  const body = 'Use the copy from @Codex';
  await page.getByRole('textbox', { name: 'Your answer' }).fill(body);
  await page.route('**/threads/mentions/comments', route => route.fulfill({ json: { entry: { id: 'answer' }, started_job_id: 'next' } }));
  const request = page.waitForRequest('**/threads/mentions/comments');
  await page.getByRole('button', { name: 'Answer', exact: true }).click();
  expect((await request).postDataJSON()).toEqual({ body });
});

test('an agent mention with Interrupt still steers the running job', async ({ page }) => {
  const input = await discussion(page);
  const body = 'Use the copy from @Codex for the release';
  await input.fill(body);
  await page.getByRole('radio', { name: 'Interrupt' }).check();
  await page.route('**/threads/mentions/comments', route => route.fulfill({ json: { entry: noteEntry('note', body, { delivery: 'next_run' }) } }));
  const request = page.waitForRequest('**/threads/mentions/comments');
  await page.getByRole('button', { name: 'Send now', exact: true }).click();
  expect((await request).postDataJSON()).toEqual({ body, steer_job_id: 'notes' });
});

test('a run finishing just before submission cannot turn an agent comment into a follow-up', async ({ page }) => {
  let finished = false;
  const input = await discussion(page, undefined, false, { ended: () => finished });
  const body = '@Codex make tickets';
  await input.fill(body);
  await expect(page.getByRole('radio', { name: 'Later' })).toBeChecked();
  await page.route('**/threads/mentions/comments', route => route.fulfill({ json: { entry: { id: 'saved' }, started_job_id: finished && !route.request().postDataJSON().reply_only ? 'unwanted' : undefined } }));
  const request = page.waitForRequest('**/threads/mentions/comments');
  finished = true;
  await input.press('Enter');
  expect((await request).postDataJSON()).toEqual({ body, reply_only: true });
});

test('a lost reply response keeps its mode and key across reload and retry', async ({ page }) => {
  const input = await discussion(page, undefined, false, { review: true });
  const requests: unknown[] = [];
  await page.route('**/threads/mentions/comments', route => {
    requests.push({ key: route.request().headers()['idempotency-key'], data: route.request().postDataJSON() });
    return requests.length === 1 ? route.abort() : route.fulfill({ json: { entry: { id: 'saved', kind: 'comment', body: '@Codex make tickets', created_at: new Date().toISOString() } } });
  });
  await input.fill('@Codex make tickets');
  await input.press('Enter');
  const retry = page.getByRole('button', { name: /Try again.*make tickets/ });
  await expect(retry).toBeVisible();
  await page.reload();
  await retry.click();
  await expect.poll(() => requests.length).toBe(2);
  expect(requests[0]).toEqual({ key: expect.stringMatching(/^comment:.+/), data: { body: '@Codex make tickets', reply_only: true } });
  expect(requests[1]).toEqual(requests[0]);
});

test('an agent becoming unavailable while typing stays a comment but leaves suggestions', async ({ page }) => {
  let unavailable = false;
  const input = await discussion(page, undefined, false, { review: true, unavailable: () => unavailable });
  await input.fill('@Codex make tickets');
  const comment = page.getByRole('button', { name: 'Comment', exact: true });
  await expect(comment).toBeVisible();
  const refreshed = page.waitForResponse('**/threads/mentions/entries?*');
  unavailable = true;
  await refreshed;
  await input.fill('@Cod');
  await expect(page.getByRole('option', { name: /Codex/ })).toHaveCount(0);
  await input.fill('@Codex make two tickets');
  await expect(comment).toBeVisible();
});

test('a reply leaves review notes for the next Send back', async ({ page }) => {
  await page.addInitScript(() => sessionStorage.setItem('factory.notes.v1:mentions', JSON.stringify([
    { jobID: 'notes', path: 'notes.md', side: 'new', line: 1, text: 'Title', note: 'Shorten the title' },
  ])));
  const input = await discussion(page, undefined, false, { review: true });
  const sent: unknown[] = [];
  await page.route('**/threads/mentions/comments', route => {
    const data = route.request().postDataJSON();
    sent.push(data);
    return route.fulfill({ json: { entry: { ...data, id: 'saved' + sent.length, kind: 'comment', created_at: new Date().toISOString() } } });
  });
  await input.fill('@Codex make tickets');
  await input.press('Enter');
  await page.getByRole('button', { name: 'Send back with 1 note' }).click();
  await expect.poll(() => sent).toEqual([{ body: '@Codex make tickets', reply_only: true }, { body: expect.stringContaining('Shorten the title') }]);
});

function noteEntry(id: string, body: string, fields: Record<string, unknown>) {
  return { id, kind: 'steer_note', author_kind: 'person', author: 'Alex', author_name: 'Alex Smith', created_at: new Date().toISOString(), body, mentions: [], ...fields };
}

test('the agent reads a comment later unless Interrupt is chosen, which sends a steer note', async ({ page }) => {
  const sent: Record<string, unknown>[] = [];
  const notes: unknown[] = [];
  const input = await discussion(page, undefined, false, { notes: () => notes });
  const group = page.getByRole('radiogroup', { name: 'When the agent reads it' });
  await expect(group.getByRole('radio', { name: 'Later' })).toBeChecked();
  await expect(group.getByRole('radio', { name: 'Interrupt' })).not.toBeChecked();
  await page.route('**/threads/mentions/comments', async route => {
    expect(route.request().headers()['idempotency-key']).toBeTruthy();
    sent.push(route.request().postDataJSON());
    const body = String(sent.at(-1)?.body);
    const entry = noteEntry('note-' + sent.length, body, { delivery: 'next_run', ...(sent.length === 2 ? { live_state: 'waiting' } : {}) });
    notes.push(entry);
    await route.fulfill({ json: { entry } });
  });
  await input.fill('Keep both versions');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect.poll(() => sent).toEqual([{ body: 'Keep both versions' }]);

  await input.fill('Use the blue copy');
  await group.getByRole('radio', { name: 'Interrupt' }).check();
  await expect(group).toHaveAccessibleDescription('The agent pauses, reads this note and carries on with its work kept.');
  await page.getByRole('button', { name: 'Send now', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect.poll(() => sent[1]).toEqual({ body: 'Use the blue copy', steer_job_id: 'notes' });
  await expect(page.locator('[data-kind=steer_note]').first().getByRole('img', { name: 'Waiting for the agent to read this' })).toBeVisible();
  await expect(group.getByRole('radio', { name: 'Later' })).toBeChecked();
});

test('no choice when the agent cannot read now, and a plain comment is sent', async ({ page }) => {
  const sent: Record<string, unknown>[] = [];
  const input = await discussion(page, undefined, false, { now: () => false });
  await expect(page.getByRole('radiogroup')).toHaveCount(0);
  await expect(page.getByText('When the agent reads it')).toHaveCount(0);
  await expect(page.getByText('The agent reads this later')).toBeVisible();
  await page.route('**/threads/mentions/comments', async route => {
    sent.push(route.request().postDataJSON());
    await route.fulfill({ json: { entry: noteEntry('plain', 'Ask me first', { kind: 'comment', delivery: 'next_run' }) } });
  });
  await input.fill('Ask me first');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect.poll(() => sent).toEqual([{ body: 'Ask me first' }]);
});

test('timeline says what happened to each steer note', async ({ page }) => {
  const notes: unknown[] = [
    noteEntry('n-wait', 'Waiting note', { delivery: 'next_run', live_state: 'waiting' }),
    noteEntry('n-live', 'Live note', { delivery: 'delivered', live_state: 'live' }),
    noteEntry('n-unc', 'Uncertain note', { delivery: 'next_run', live_state: 'uncertain' }),
    noteEntry('n-unc-later', 'Uncertain then later', { delivery: 'delivered', live_state: 'uncertain' }),
    noteEntry('n-plain', 'Plain note', { delivery: 'next_run' }),
  ];
  await discussion(page, undefined, false, { notes: () => notes });
  const state = (index: number) => page.locator('[data-kind=steer_note]').nth(index).locator('.steer-state');
  await expect(state(4)).toHaveAccessibleName('Waiting for the agent to read this');
  await expect(state(3)).toHaveAccessibleName('Seen by the agent');
  // What did not go as expected is in words.
  await expect(state(2)).toHaveText('The agent may have missed this. It also goes to the next run.');
  await expect(state(1)).toHaveText('The agent may have missed this. The next run got it too.');
  await expect(state(0)).toHaveAccessibleName('The agent will see this on its next run');
});

test('a waiting note becomes live within a few seconds and is announced', async ({ page }) => {
  const notes: unknown[] = [noteEntry('n-wait', 'Waiting note', { delivery: 'next_run', live_state: 'waiting' })];
  await discussion(page, undefined, false, { notes: () => notes });
  await expect(page.locator('.steer-state')).toHaveAccessibleName('Waiting for the agent to read this');
  notes[0] = noteEntry('n-wait', 'Waiting note', { delivery: 'delivered', live_state: 'live' });
  await expect(page.locator('.steer-state')).toHaveAccessibleName('Seen by the agent', { timeout: 8000 });
  await expect(page.locator('[data-announcer="polite"]')).toContainText('The agent has your note.');
});

test('a waiting note that is not confirmed says so and is announced', async ({ page }) => {
  const notes: unknown[] = [noteEntry('n-wait', 'Waiting note', { delivery: 'next_run', live_state: 'waiting' })];
  await discussion(page, undefined, false, { notes: () => notes });
  await expect(page.locator('.steer-state')).toHaveAccessibleName('Waiting for the agent to read this');
  notes[0] = noteEntry('n-wait', 'Waiting note', { delivery: 'next_run', live_state: 'uncertain' });
  await expect(page.locator('.steer-state')).toHaveText('The agent may have missed this. It also goes to the next run.', { timeout: 8000 });
  await expect(page.locator('[data-announcer="polite"]')).toContainText('The agent may have missed this.');
});

test('the run ending while Interrupt is chosen keeps the text and falls back to Later', async ({ page }) => {
  const sent: Record<string, unknown>[] = [];
  let now = true;
  const input = await discussion(page, undefined, false, { now: () => now });
  await page.route('**/threads/mentions/comments', async route => {
    sent.push(route.request().postDataJSON());
    await route.fulfill({ json: { entry: noteEntry('late', 'Keep the old copy', { kind: 'comment', delivery: 'next_run' }) } });
  });
  await page.getByRole('radiogroup', { name: 'When the agent reads it' }).getByRole('radio', { name: 'Interrupt' }).check();
  await input.fill('Keep the old copy');
  now = false;
  await expect(page.getByText("The agent can't read it now. It will read it later.")).toBeVisible({ timeout: 8000 });
  await expect(input).toHaveValue('Keep the old copy');
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect.poll(() => sent).toEqual([{ body: 'Keep the old copy' }]);
});

test('a run that ends while Now is chosen falls back and says the run ended', async ({ page }) => {
  const sent: Record<string, unknown>[] = [];
  let ended = false;
  const input = await discussion(page, undefined, false, { ended: () => ended });
  await page.route('**/threads/mentions/comments', async route => {
    sent.push(route.request().postDataJSON());
    await route.fulfill({ json: { entry: noteEntry('late', 'Check the links', { kind: 'comment', delivery: 'next_run' }) } });
  });
  await page.getByRole('radiogroup', { name: 'When the agent reads it' }).getByRole('radio', { name: 'Interrupt' }).check();
  await input.fill('Check the links');
  ended = true;
  await expect(page.getByText('The run ended. This will go to the next run.')).toBeVisible({ timeout: 8000 });
  await expect(input).toHaveValue('Check the links');
  await expect(page.getByRole('radiogroup', { name: 'When the agent reads it' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect.poll(() => sent).toEqual([{ body: 'Check the links' }]);
});

test('retry keeps the text and interrupt target while the field resets', async ({ page }) => {
  const input = await discussion(page, undefined, false, { notes: () => [] });
  await page.route('**/threads/mentions/comments', (route: Route) => route.fulfill({ status: 503, json: { error: { code: 'agent_unavailable', message: 'No agent is available right now.' } } }));
  const group = page.getByRole('radiogroup', { name: 'When the agent reads it' });
  await group.getByRole('radio', { name: 'Interrupt' }).check();
  await input.fill('Try again please');
  await page.getByRole('button', { name: 'Send now', exact: true }).click();
  await expect(input).toHaveValue('');
  await expect(group.getByRole('radio', { name: 'Later' })).toBeChecked();
  const request = page.waitForRequest('**/threads/mentions/comments');
  await page.getByRole('button', { name: /^Try again.*Try again please/ }).click();
  expect((await request).postDataJSON()).toEqual({ body: 'Try again please', steer_job_id: 'notes' });
});

test('the choice works from the keyboard', async ({ page }) => {
  await discussion(page);
  const group = page.getByRole('radiogroup', { name: 'When the agent reads it' });
  await group.getByRole('radio', { name: 'Later' }).focus();
  await page.keyboard.press('ArrowLeft');
  await expect(group.getByRole('radio', { name: 'Interrupt' })).toBeChecked();
  await expect(group.getByRole('radio', { name: 'Interrupt' })).toBeFocused();
  await expect(group).toHaveAccessibleDescription('The agent pauses, reads this note and carries on with its work kept.');
  await page.keyboard.press('ArrowRight');
  await expect(group.getByRole('radio', { name: 'Later' })).toBeChecked();
});

test('teammates can comment but cannot steer', async ({ page }) => {
  const input = await discussion(page, undefined, true);
  await expect(input).toBeEditable();
  await expect(page.getByRole('radiogroup', { name: 'When the agent reads it' })).toHaveCount(0);
  await expect(page.getByText('The agent reads this later')).toHaveCount(0);
});

test('follow a saved mention and return to the same comment, then open its author', async ({ page }) => {
  await page.route('**/users/person/*/work', route => {
    const empty = { tickets: [], more: false };
    const id = route.request().url().split('/').at(-2);
    return route.fulfill({ json: { user: { kind: 'person', id, name: id === 'mira' ? 'Mira Chen' : 'Alex', me: false }, working: empty, next: empty, waiting: empty, finished: empty } });
  });
  await page.setViewportSize({ width: 390, height: 630 });
  // Written before the run started, so the run at the end does not keep them all open.
  const notes = Array.from({ length: 10 }, (_, i) => noteEntry('n' + i, 'More news', {}));
  await discussion(page, undefined, false, { notes: () => notes });
  const list = page.getByRole('list', { name: 'Discussion' });
  await list.getByRole('button', { name: /earlier/ }).click();
  const mention = list.getByRole('link', { name: 'Person @Mira Chen' });
  await expect(list.getByRole('link', { name: 'Agent @Codex' })).toHaveAttribute('href', '#agents/codex');
  await expect.poll(() => list.evaluate(el => el.getAnimations({ subtree: true }).length)).toBe(0);
  await mention.focus();
  const top = await mention.evaluate(el => el.getBoundingClientRect().top);
  await mention.press('Enter');
  await expect(page.getByRole('heading', { name: 'Mira Chen' })).toBeVisible();
  await page.goBack();
  await expect(mention).toBeFocused();
  await expect.poll(() => mention.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(top, 0);
  await list.getByRole('link', { name: 'Alex', exact: true }).locator('.comment-avatar').click();
  await expect(page.getByRole('heading', { name: 'Alex' })).toBeVisible();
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
  await expect(row).toContainText('Reply to Alex Smith');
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
