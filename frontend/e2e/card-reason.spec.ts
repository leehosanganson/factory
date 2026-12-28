import { expect, test, type Page } from './fixture.js';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

// A card in Needs you or Run failed says why in one short muted line under its meta row; no other card has that line.
// A stopped row has no Restart button: Start again is in the ticket.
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

for (const width of [1440, 390]) test(`a stopped row carries no button and its reason line fits at ${width}px`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  await mockTickets(page, rows());
  await signIn(page, info);
  await expect(reason(page, 'ask')).toBeVisible();
  const stopped = card(page, 'stopped');
  await expect(stopped).toBeVisible();
  await expect(stopped.getByRole('button', { name: /Restart|Start again/ })).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test('on a computer a row\'s tools take their own place and never cover its face, project or time', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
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
  await expect(tools.locator(':focus')).toHaveCount(1);
  await clear();
});
