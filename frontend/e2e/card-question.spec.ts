import { expect, test, type Page } from './fixture.js';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

// A Needs you card quotes the agent's question in at most three lines, as plain text, for the person who can answer it.
// Without the question it falls back to the general words, and a teammate's card never quotes one.
const longQuestion = 'Should the importer keep the old grammar for existing posts, or rewrite every one of them to the new syntax? '.repeat(2).trim().slice(0, 199) + '…';
const markup = '**Keep** <img src=x onerror=alert(1)> or [drop](https://example.com) it?';
const ask = (id: string, task: string, fields: Record<string, unknown> = {}) => ({ ...todoRow(id, task, { status: 'needs_answer', agent: 'Codex' }), ...fields });
const rows = () => [
  ask('long', 'Switch the blog grammar', { question: longQuestion }),
  ask('lines', 'Pick a release branch', { question: 'Which branch?\nmain\nor dev' }),
  ask('markup', 'Clean up the banner', { question: markup }),
  ask('missing', 'Rename the parser'),
  ask('empty', 'Tidy the footer', { question: '  ' }),
  ask('mate', 'Teammate parser question', { mine: false, question: 'Never shown?' }),
] as never[];

const reason = (page: Page, id: string) => card(page, id).locator('.ticket-reason');
const spoken = 'Question for you: ';

for (const [width, height] of [[390, 844], [1000, 800], [1440, 900]]) {
  test(`the question takes at most three lines at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height });
    await mockTickets(page, rows());
    await signIn(page, info);
    for (const id of ['long', 'lines', 'markup', 'missing']) {
      const line = reason(page, id);
      await expect(line).toBeVisible();
      const box = await line.evaluate((el) => ({ height: el.clientHeight, font: parseFloat(getComputedStyle(el).fontSize), right: el.getBoundingClientRect().right, card: el.closest('.ticket')!.getBoundingClientRect().right }));
      expect(box.height).toBeLessThan(box.font * 4.75);
      expect(box.right).toBeLessThanOrEqual(box.card);
    }
    expect(await reason(page, 'long').evaluate((el) => el.scrollHeight > el.clientHeight && getComputedStyle(el).webkitLineClamp === '3')).toBe(true);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test('the question is plain text, names itself to screen readers and falls back when missing', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, rows());
  await signIn(page, info);
  await expect(card(page, 'long')).toHaveAccessibleName('Needs you');
  await expect(reason(page, 'long')).toHaveText(spoken + longQuestion);
  await expect(reason(page, 'long')).toHaveAttribute('title', longQuestion);
  await expect(reason(page, 'long').locator('.visually-hidden')).toHaveText(spoken.trim());
  await expect(reason(page, 'lines')).toHaveText(spoken + 'Which branch? main or dev');
  await expect(reason(page, 'markup')).toHaveText(spoken + markup);
  await expect(reason(page, 'markup').locator('img, a, strong')).toHaveCount(0);
  for (const id of ['missing', 'empty']) await expect(reason(page, id)).toHaveText('The agent asked you a question');
  await expect(reason(page, 'mate')).toHaveText('Waiting for an answer');
});

test('the card follows the question on refresh', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const state = await mockTickets(page, [ask('live', 'Switch the blog grammar', { question: 'Keep the old grammar?' })] as never[]);
  await signIn(page, info);
  await expect(reason(page, 'live')).toHaveText(spoken + 'Keep the old grammar?');
  state.rows = [ask('live', 'Switch the blog grammar', { question: 'Which posts first?', updated_at: '2026-12-19T09:05:00Z' })] as never[];
  await expect(reason(page, 'live')).toHaveText(spoken + 'Which posts first?', { timeout: 30_000 });
  state.rows = [todoRow('live', 'Switch the blog grammar', { status: 'in_progress', updated_at: '2026-12-19T09:10:00Z' })];
  await expect(reason(page, 'live')).toHaveCount(0, { timeout: 30_000 });
});
