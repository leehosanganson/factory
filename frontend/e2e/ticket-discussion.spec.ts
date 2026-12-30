import { test, expect } from './fixture.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';
import { openProjects } from './projects-mock.js';
import { signInAs } from './agents-mock.js';
import { mockAISetup } from './ai-setup-mocks.js';
import { openAccount } from './controls.js';
import { openReview, result, review } from './review-mock.js';

test('one block keeps each run with its files, checks and actions, even without a reply', async ({ page }) => {
  const previous = result({ id: 'first', agent: 'Pi', submitter_name: 'Mira Chen', specification: { repository: 'site', task: 'Add a greeting.' }, reply: 'Initial pass.', pull_request: undefined, download: true,
    changes: [{ path: 'first.ts', added: 1 }], verification: { checks: [{ name: 'build', outcome: 'passed' }] } });
  const current = result({ reply: undefined, specification: { repository: 'site', task: 'Add a greeting.' },
    verification: { checks: [{ name: 'lint', outcome: 'failed', output: 'Unexpected variable' }] } });
  await openReview(page, { jobs: [previous, current] });
  const sheet = review(page);
  const run = sheet.locator('.thread-block').filter({ has: page.getByRole('region', { name: 'Outcome and next action' }) });
  await expect(run.locator('.discussion-byline')).toHaveText([/Codex/]);
  await expect(run.getByRole('region', { name: 'Project lint check output' })).toHaveText('Unexpected variable');
  await run.getByRole('button', { name: '2 files' }).click();
  await expect(run.locator('.result-files li')).toHaveText(['src/greet.go', 'README.md']);
  const reply = sheet.locator('.thread-block').filter({ hasText: 'Initial pass.' });
  await expect(reply.locator('.discussion-byline')).toHaveText([/Pi/]);
  await expect(reply.getByRole('img', { name: 'Pi', exact: true })).toHaveCount(1);
  await sheet.locator('.technical-details > summary').click();
  await sheet.getByText('Earlier attempts', { exact: true }).click();
  const earlier = sheet.locator('.earlier-attempts');
  await expect(earlier).not.toContainText('Initial pass.');
  await expect(earlier.locator('.check-mark')).toContainText('Project build');
  await expect(earlier.getByRole('link', { name: /Download/ })).toBeVisible();
  await earlier.getByRole('button', { name: '1 file' }).click();
  await expect(earlier.locator('.result-files li')).toHaveText(['first.ts']);
  await expect(sheet.locator('.discussion-byline')).toHaveCount(3);
});

test('a question, answer and two more runs appear newest first, once each', async ({ page }) => {
  const words = ['Which colour?', 'Use blue.', 'Changed the header.', 'Updated the footer too.'];
  const jobs = [result({ id: 'ask', pull_request: undefined, reply: undefined, awaiting_answer: { question: words[0] } }),
    result({ id: 'header', pull_request: undefined, reply: words[2] }), result({ id: 'footer', reply: words[3] })];
  const entries = ['question', 'comment', 'result', 'result'].map((kind, i) => ({
    id: String(i), job_id: jobs[[0, 1, 1, 2][i]].id, kind, body: words[i], author: i === 1 ? 'Mira' : 'Codex',
    author_kind: i === 1 ? 'person' : 'agent', created_at: jobs[0].created_at,
  }));
  await openReview(page, { jobs, entries });
  const sheet = review(page);
  await expect(sheet.locator('.thread-block')).toHaveCount(words.length);
  await expect(sheet.locator('.thread-block')).toContainText([...words].reverse());
  for (const text of words) await expect(sheet.getByText(text, { exact: true })).toBeVisible();
  await expect(sheet.locator('.answer-block')).toHaveCount(0);
});

test('a late request byline keeps focus on Complete', async ({ page }, info) => {
  const row = todoRow('paint', 'Order more paint');
  await mockTickets(page, [row]);
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/threads/paint/entries?*', async route => {
    await held;
    await route.fulfill({ json: { entries: [{ id: 'request', kind: 'request', author: 'Mira', author_kind: 'person', body: row.title, created_at: row.created_at }] } });
  });
  await signIn(page, info);
  await page.locator('[data-thread-id="paint"]').click();
  const complete = review(page).getByRole('button', { name: 'Complete' });
  await complete.focus();
  release();
  await expect(review(page).locator('.discussion-byline')).toContainText('Mira');
  await expect(complete).toBeFocused();
});

test('the phone keeps the review tools on one row above the decision', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const changes = Array.from({ length: 5 }, (_, i) => ({ path: 'page-' + i + '.ts', added: 1 }));
  await openReview(page, { jobs: [result({ changes, verification: { checks: [{ name: 'build', outcome: 'failed' }] } })] });
  const tools = review(page).locator('.ticket-choice .decision-actions :is(.check-mark, .result-place)');
  await expect(tools).toHaveCount(2);
  const sizes = await tools.evaluateAll(elements => elements.map(element => {
    const { y, height } = element.getBoundingClientRect();
    return { y: Math.round(y), height: Math.round(height) };
  }));
  expect(sizes).toEqual(sizes.map(() => ({ y: sizes[0].y, height: 44 })));
});

test('separate comments leave a visible gap at every ticket width', async ({ page }, info) => {
  await mockTickets(page, [ticket]);
  await page.route('**/threads/*/entries?*', route => route.fulfill({ json: timeline }));
  await signIn(page, info);
  await page.locator('[data-thread-id="spring"]').click();
  const blocks = review(page).locator('.thread-block');
  await expect(blocks).toHaveCount(5);
  for (const view of ['sheet', 'page']) {
    if (view === 'page') await page.getByRole('link', { name: 'Open full page' }).click();
    await expect(blocks).toHaveCount(5);
    for (const width of [390, 820, 1180, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      const boxes = await blocks.evaluateAll(items => items.map(item => {
        const { top, bottom, left, right } = item.getBoundingClientRect();
        return { top, bottom, left, right, edge: getComputedStyle(item).borderTopWidth };
      }));
      for (const [index, box] of boxes.entries()) {
        expect(box.edge).toBe('1px');
        expect(box.left).toBeGreaterThanOrEqual(0);
        expect(box.right).toBeLessThanOrEqual(width);
        if (index) expect(box.top - boxes[index - 1].bottom).toBeGreaterThanOrEqual(8);
      }
    }
  }
});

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
  await expect(page.locator('.ticket-discussion')).toContainText('Not sent yet');
  await expect(page.getByText('Not sent', { exact: true })).toBeVisible();
  await page.reload();
  await expect(field).toHaveValue('');
  await expect(page.locator('.ticket-discussion')).toContainText('Not sent yet');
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
  const heading = (await dialog.getByRole('heading', { level: 2 }).boundingBox())!;
  expect.soft((await dialog.boundingBox())!.y).toBeGreaterThanOrEqual(title.y + title.height);
  expect((await complete.boundingBox())!.y - heading.y - heading.height).toBeGreaterThanOrEqual(8);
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
  await expect(page.getByRole('button', { name: /^(Mention|@)$/ })).toHaveCount(0);
  await expect(field).toHaveValue('Check this');
  await field.press('End');
  await field.pressSequentially(' @');
  const option = page.getByRole('option', { name: /Codex/ });
  await expect(option).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(field).toHaveValue('Check this @');
  await field.press('Backspace');
  await field.pressSequentially('@');
  await option.click();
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

test('later comments never fold away the run that waits for a decision', async ({ page }) => {
  const comments = Array.from({ length: 6 }, (_, i) => ({ id: `later-${i}`, kind: 'comment', body: `Later comment ${i}`, author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: '2026-12-22T10:00:00Z' }));
  const job = result();
  await openReview(page, { jobs: [job], entries: [
    ...comments.map(entry => ({ ...entry, id: 'before-' + entry.id, body: 'Before: ' + entry.body, created_at: '2026-12-01T10:00:00Z' })),
    { id: 'reply', kind: 'result', job_id: job.id, body: 'Done.', author: 'codex', author_name: 'Codex', author_kind: 'agent', created_at: '2026-12-21T10:00:00Z' }, ...comments] });
  await expect(review(page).getByText('Later comment 0', { exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(review(page).getByText('Before: Later comment 5', { exact: true })).toBeHidden();
  await expect(review(page).getByRole('button', { name: 'Show 6 earlier' })).toBeVisible();
});

test('an answered question does not ask again while the next run starts', async ({ page }) => {
  await openReview(page, { thread: { status: 'needs_answer' }, jobs: [
    result({ id: 'ask', reply: undefined, pull_request: undefined, verification: undefined, changes: undefined, awaiting_answer: { question: 'Close at four?' } }),
    result({ id: 'next', status: 'running', reply: undefined, pull_request: undefined, verification: undefined, changes: undefined })] });
  await expect(review(page).getByText('Close at four?', { exact: true })).toHaveCount(1);
  await expect(review(page).locator('.answer-block')).toHaveCount(0);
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
