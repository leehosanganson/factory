import { expect, test, type Page } from './fixture.js';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

// A card in Needs you or Run failed says why in one short muted line under its meta row; no other card has that line.
// A stopped row of yours that is still open offers Restart, which sends its latest task again as the request page's
// Start again does: it shows with the card tools on a computer and always on a phone.
const longReason = 'The agent could not finish because the project tests kept failing after three attempts to repair the parser and its fixtures, so it left the change out and asks a person to look at the failing tests first';
const rows = () => [
  todoRow('ask', 'Switch the blog grammar', { status: 'needs_answer', agent: 'Codex' }),
  todoRow('lost', 'Rebuild the search index', { status: 'need_attention' }),
  todoRow('mate-ask', 'Teammate parser question', { status: 'needs_answer', mine: false, project: 'web-app' }),
  { ...todoRow('failed', 'Upgrade the payment client', { status: 'done' }), outcome: 'failed', failure_reason: longReason },
  todoRow('review', 'Write release notes', { status: 'done' }),
  todoRow('working', 'Tidy the onboarding copy', { status: 'in_progress' }),
  todoRow('todo', 'Audit feature flags'),
  { ...todoRow('stopped', 'Speed up the importer', { status: 'done' }), outcome: 'stopped' },
  { ...todoRow('stopped-closed', 'Retire the old cron', { status: 'done', completed_at: '2026-12-19T10:00:00Z' }), outcome: 'stopped' },
  { ...todoRow('mate-stopped', 'Teammate cleanup', { status: 'done', mine: false, project: 'web-app' }), outcome: 'stopped' },
] as never[];

const reason = (page: Page, id: string) => card(page, id).locator('.ticket-reason');
const restart = (page: Page, id: string) => card(page, id).getByRole('button', { name: /^Restart/ });

// The stopped request's detail carries the task Start again sends; jobs records each follow-up the board sent.
async function mockRestart(page: Page, answer: { status: number; code: string } | null = null) {
  const jobs: { id: string; body: unknown; key: string | undefined }[] = [];
  await page.route(/\/ui\/api\/v1\/threads\/stopped$/, (route) => route.fulfill({ json: {
    thread: { id: 'stopped', status: 'done', outcome: 'stopped', created_at: '2026-12-19T09:00:00Z', updated_at: '2026-12-19T09:00:00Z' },
    jobs: [{ id: 'job-stopped', status: 'canceled', created_at: '2026-12-19T09:00:00Z', updated_at: '2026-12-19T09:00:00Z', specification: { repository: 'fixture', task: 'Speed up the importer by batching writes.' } }],
  } }));
  await page.route('**/ui/api/v1/threads/*/jobs', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    jobs.push({ id: decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]), body: route.request().postDataJSON(), key: route.request().headers()['idempotency-key'] });
    if (answer) return route.fulfill({ status: answer.status, json: { error: { code: answer.code, message: 'Refused.' } } });
    return route.fulfill({ status: 202, json: { job: { id: 'job-again', status: 'queued', created_at: '2026-12-19T11:00:00Z', updated_at: '2026-12-19T11:00:00Z' }, replayed: false } });
  });
  return jobs;
}

test('every Needs you card says why, and only Needs you and Run failed cards have that line', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  await signIn(page, info);
  await expect(reason(page, 'ask')).toHaveText('The agent asked you a question');
  await expect(reason(page, 'lost')).toHaveText('Factory lost track of this run, so it did not finish');
  await expect(reason(page, 'mate-ask')).toHaveText('Waiting for an answer');
  await expect(reason(page, 'failed')).toHaveText(longReason);
  for (const id of ['ask', 'lost', 'mate-ask']) await expect(card(page, id).locator('xpath=ancestor::section[1]')).toHaveAttribute('data-lane', 'attention');
  // The reason is plain text in the card, so a screen reader reads it with the card; the lane already names the status.
  await expect(card(page, 'ask').getByText('The agent asked you a question')).toBeVisible();
  await expect(card(page, 'ask').locator('.status-chip')).toHaveCount(0);
  for (const id of ['review', 'working', 'todo', 'stopped', 'stopped-closed', 'mate-stopped']) await expect(reason(page, id)).toHaveCount(0);
});

test('a Needs you card gives its reason three lines and a failed run two, cut between words, at 900px', async ({ page }, info) => {
  await page.setViewportSize({ width: 900, height: 900 });
  await mockTickets(page, rows());
  await signIn(page, info);
  for (const id of ['ask', 'lost', 'failed']) {
    const line = reason(page, id);
    await expect(line).toBeVisible();
    const style = await line.evaluate((el) => { const css = getComputedStyle(el); return { clamp: css.webkitLineClamp, wrap: css.whiteSpace, height: el.clientHeight, line: parseFloat(css.lineHeight) || parseFloat(css.fontSize) * 1.6 }; });
    const lines = id === 'failed' ? 2 : 3;
    expect(style).toMatchObject({ clamp: String(lines), wrap: 'normal' });
    expect(style.height).toBeLessThan(style.line * (lines + 0.5));
  }
  expect(await reason(page, 'failed').evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  await expect(reason(page, 'failed')).toHaveAttribute('title', longReason);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test('Restart shows on focus on a computer and sends the stopped request again', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  const jobs = await mockRestart(page);
  await signIn(page, info);
  await expect(card(page, 'stopped')).toBeVisible();
  await expect(restart(page, 'stopped')).toBeHidden();
  // Only your own stopped request that is still open can start again.
  await expect(restart(page, 'stopped-closed')).toHaveCount(0);
  await expect(restart(page, 'mate-stopped')).toHaveCount(0);
  await expect(card(page, 'review').locator('.row-restart')).toHaveCount(0);
  await card(page, 'stopped').locator('.ticket-open').focus();
  await expect(restart(page, 'stopped')).toBeVisible();
  await expect(restart(page, 'stopped')).toHaveAccessibleName('Restart Speed up the importer');
  await page.keyboard.press('Tab');
  await expect(restart(page, 'stopped')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect.poll(() => jobs.length).toBe(1);
  expect(jobs[0]).toMatchObject({ id: 'stopped', body: { repository: 'fixture', task: 'Speed up the importer by batching writes.' } });
  expect(jobs[0].key).toBeTruthy();
});

test('a refused Restart says why on the card and can be pressed again', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  const jobs = await mockRestart(page, { status: 409, code: 'thread_closed' });
  await signIn(page, info);
  await card(page, 'stopped').hover();
  await restart(page, 'stopped').click();
  await expect(card(page, 'stopped').locator('.draft-error')).toHaveText('This request is already completed.');
  await card(page, 'stopped').hover();
  await restart(page, 'stopped').click();
  await expect.poll(() => jobs.length).toBe(2);
  // A retry of the same send keeps its key, so it cannot add a second run.
  expect(jobs[1].key).toBe(jobs[0].key);
});

test('on a phone Restart is always shown and the reason line fits at 390px', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockTickets(page, rows());
  const jobs = await mockRestart(page);
  await signIn(page, info);
  await expect(reason(page, 'ask')).toBeVisible();
  const button = restart(page, 'stopped');
  await button.scrollIntoViewIfNeeded();
  await expect(button).toBeVisible();
  const box = (await button.boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  // The button sits beside the row's words, never over its title or its time.
  for (const part of ['.ticket-open > span', '.ticket-when']) {
    const other = (await card(page, 'stopped').locator(part).boundingBox())!;
    expect(other.x + other.width).toBeLessThanOrEqual(box.x + 1);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await button.click();
  await expect.poll(() => jobs.length).toBe(1);
});

test('on a computer a row\'s tools take their own place and never cover its face, project or time', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  await mockRestart(page);
  await signIn(page, info);
  const row = card(page, 'stopped');
  const tools = row.locator('.card-tools');
  const meta = row.locator('.ticket-label');
  await expect(row.locator('.ticket-project')).toBeVisible();
  const height = (await row.boundingBox())!.height;
  const clear = async () => {
    await expect(tools).toBeVisible();
    const box = (await tools.boundingBox())!;
    for (const part of [meta, row.locator('.ticket-label > .ticket-progress'), row.locator('.ticket-project'), row.locator('.ticket-when')]) {
      const other = (await part.boundingBox())!;
      const overlap = box.x < other.x + other.width && other.x < box.x + box.width && box.y < other.y + other.height && other.y < box.y + box.height;
      expect(overlap).toBe(false);
    }
    expect((await row.boundingBox())!.height).toBe(height);
  };
  await row.hover();
  await clear();
  await page.mouse.move(0, 0);
  await expect(tools).toBeHidden();
  await row.locator('.ticket-open').focus();
  await page.keyboard.press('Tab');
  await expect(restart(page, 'stopped')).toBeFocused();
  await clear();
});

test('while Restart sends, its name still names the request', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  await mockRestart(page);
  let release: () => void = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads/*/jobs', async (route) => { await held; await route.fallback(); });
  await signIn(page, info);
  await card(page, 'stopped').hover();
  await restart(page, 'stopped').click();
  await expect(card(page, 'stopped').getByRole('button', { name: 'Restarting Speed up the importer…' })).toHaveText('Restarting…');
  release();
});
