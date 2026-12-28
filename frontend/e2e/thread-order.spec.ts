import { expect, test, type Page } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const note = (id: string, body: string, kind = 'comment') => ({ id, kind, body, author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: '2026-12-21T11:00:00Z' });
const agent = { author: 'pi', author_name: 'Pi', author_kind: 'agent' };
const reply = 'I changed the greeting and kept the command line example.\n\n```go\nfunc greet() {\n    print("hello")\n}\n```\n\n' +
  'The greeting now uses the name from the profile. Without a name it still says hello.\n\n' + 'These are the cases I checked:\n\n- no saved profile\n- a name with spaces\n- a team account';
const entriesForReview = () => [
  { ...note('start', 'Greet people by name on the welcome page.', 'request'), job_id: 'failed' },
  ...Array.from({ length: 7 }, (_, i) => note('c' + i, i === 2 ? 'Long reference: ' + 'abcdefgh'.repeat(28) : 'Review pass ' + (i + 1))),
  { ...note('failure', 'The name was missing.', 'result'), ...agent, job_id: 'failed' },
  note('steer', 'Try the profile instead.', 'steer_note'),
  { ...note('done', reply, 'result'), ...agent, job_id: 'run-1' },
  note('event', 'Checks passed', 'status'),
  note('check', 'Can you check the fallback?'),
  { ...note('pending', '', 'agent_reply'), ...agent, requested_by_name: 'Bob Lee', reply_state: 'pending' },
  note('last', 'Looks good on my phone.'),
];
async function crowded(page: Page) {
  const entries = entriesForReview();
  await openReview(page, { entries, jobs: [result({ id: 'failed', status: 'failed', pull_request: undefined, reply: 'The name was missing.' }), result({ reply })] });
  await expect(review(page).getByText('Replying…')).toBeVisible();
  return entries;
}
const list = (page: Page) => review(page).getByRole('list', { name: 'Discussion' });
const blocks = (page: Page) => list(page).locator(':scope > .thread-block');
const button = (page: Page, name: string) => review(page).getByRole('button', { name, exact: true });
const newest = ['Looks good on my phone.', 'Replying…', 'Can you check the fallback?', 'I changed the greeting'];
async function settled(page: Page) {
  await expect.poll(() => list(page).evaluate(el => el.getAnimations({ subtree: true }).filter(a => a.effect?.getComputedTiming().iterations !== Infinity).length)).toBe(0);
}
async function ordered(page: Page, words: string[]) {
  await expect(blocks(page)).toContainText(words);
  await settled(page);
  const y = await blocks(page).evaluateAll(rows => rows.map(row => row.getBoundingClientRect().top));
  expect(y).toEqual([...y].sort((a, b) => a - b));
}

test('description, composer, controls, then newest messages', async ({ page }) => {
  await crowded(page);
  await expect(review(page).locator('.ticket-story ~ .composer-slot ~ .discussion-tools ~ .ticket-discussion')).toBeVisible();
  await expect(review(page).locator('.ticket-story')).toContainText('Greet people by name');
  await ordered(page, newest);
});

test('order changes in the document and on screen and survives reload', async ({ page }) => {
  await crowded(page);
  await button(page, 'Newest first').click();
  await ordered(page, [...newest].reverse());
  await page.reload();
  await ordered(page, [...newest].reverse());
  await button(page, 'Oldest first').click();
  await ordered(page, newest);
});

test('two fast changes finish at the original order', async ({ page }) => {
  await crowded(page);
  await button(page, 'Newest first').dblclick();
  await ordered(page, newest);
  await expect(button(page, 'Newest first')).toBeVisible();
});

for (const reducedMotion of ['reduce', 'no-preference'] as const) test(`sort animation: ${reducedMotion}`, async ({ page }) => {
  await page.emulateMedia({ reducedMotion });
  await crowded(page);
  const moves = await button(page, 'Newest first').evaluate(async el => {
    (el as HTMLButtonElement).click();
    await Promise.resolve();
    return Array.from(document.querySelectorAll('.ticket-discussion > li')).some(row => row.getAnimations().some(a =>
      (a.effect as KeyframeEffect).getKeyframes().some(frame => String(frame.transform).includes('translateY'))));
  });
  expect(moves).toBe(reducedMotion === 'no-preference');
  await ordered(page, [...newest].reverse());
});

for (const full of [false, true]) for (const native of [false, true]) test(`new comments preserve the reading position: ${full ? 'page' : 'peek'}, native anchoring ${native}`, async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 540 });
  const entries = await crowded(page);
  if (full) await page.getByRole('link', { name: 'Open full page' }).click();
  if (!native) await list(page).evaluate(el => {
    const scroller = el.closest<HTMLElement>('.request-peek') ?? document.documentElement;
    scroller.style.setProperty('overflow-anchor', 'none');
  });
  await button(page, 'Show 9 earlier').click();
  await settled(page);
  const text = list(page).getByText('Review pass 5');
  await text.evaluate(el => el.scrollIntoView({ block: 'center' }));
  await expect(text).toBeInViewport();
  const before = (await text.boundingBox())!.y;
  entries.push(note('fresh', 'New comment'));
  await expect(list(page).getByText('New comment')).toBeVisible({ timeout: 8000 });
  await settled(page);
  expect((await text.boundingBox())!.y).toBeCloseTo(before, 0);
});

test('the fold follows the old end in both orders', async ({ page }) => {
  await crowded(page);
  await expect(list(page).locator('li:last-child > button')).toHaveText('Show 9 earlier');
  await button(page, 'Newest first').click();
  await list(page).locator('li:first-child > button').click();
  await expect(blocks(page).first()).toContainText('Review pass 1');
  await button(page, 'Show recent').click();
  await ordered(page, [...newest].reverse());
});

test('the acting run and everything since it remain open', async ({ page }) => {
  const entries = entriesForReview();
  entries.push(...Array.from({ length: 6 }, (_, i) => note('later' + i, 'Later ' + i)));
  await openReview(page, { entries });
  await expect(list(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(blocks(page).filter({ hasText: /Later \d/ })).toHaveCount(6);
  await expect(blocks(page).last()).toContainText('I changed the greeting');
});

test('an open question and answer stay above the list', async ({ page }) => {
  const question = 'Which name?';
  await openReview(page, { thread: { status: 'needs_answer' }, jobs: [result({ reply: undefined, awaiting_answer: { question }, pull_request: undefined })], entries: [note('one', 'First'), note('two', 'Second')] });
  await button(page, 'Newest first').click();
  await expect(review(page).locator('.answer-block:has(~ .ticket-discussion)')).toContainText(question);
  await expect(review(page).locator('.answer-block').getByLabel('Your answer')).toBeEditable();
  await expect(list(page)).not.toContainText(question);
});

test('a refresh preserves the field, draft and focus', async ({ page }) => {
  const entries = await crowded(page);
  const field = page.locator('#thread-comment');
  await field.fill('Please keep this');
  entries.push(note('fresh', 'New comment'));
  await expect(blocks(page).first()).toContainText('New comment', { timeout: 8000 });
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Please keep this');
});

test('filters count their own messages, hide events and reset when a kind disappears', async ({ page }) => {
  const entries = await crowded(page);
  await expect(list(page).locator('.discussion-event')).toHaveText(/Checks passed/);
  await button(page, 'Results').click();
  await ordered(page, ['I changed the greeting', 'The name was missing']);
  await expect(list(page).locator('.discussion-event')).toHaveCount(0);
  await button(page, 'Comments').click();
  await ordered(page, [...newest.slice(0, 3), 'Try the profile instead.']);
  await expect(button(page, 'Show 7 earlier')).toBeVisible();
  entries.splice(0, entries.length, ...entries.filter(row => ['request', 'status', 'result'].includes(row.kind)));
  await expect(button(page, 'Comments')).toHaveCount(0, { timeout: 8000 });
  await expect(list(page).locator('.discussion-event')).toBeVisible();
  await ordered(page, ['I changed the greeting', 'The name was missing']);
});

test('Back restores the selected view, link and scroll position', async ({ page }) => {
  await page.route('**/users/person/bob/work', route => {
    const empty = { tickets: [], more: false };
    return route.fulfill({ json: { user: { kind: 'person', id: 'bob', name: 'Bob Lee' }, working: empty, next: empty, waiting: empty, finished: empty } });
  });
  await crowded(page);
  await button(page, 'Newest first').click();
  await button(page, 'Comments').click();
  await button(page, 'Show 7 earlier').click();
  await settled(page);
  const link = blocks(page).filter({ hasText: 'Review pass 6' }).getByRole('link');
  await link.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const before = (await link.boundingBox())!.y;
  await link.click();
  await expect(page.getByRole('heading', { name: 'Bob Lee' })).toBeVisible();
  await page.goBack();
  await expect(link).toBeFocused();
  await expect(button(page, 'Comments')).toHaveAttribute('aria-pressed', 'true');
  await expect(button(page, 'Oldest first')).toBeVisible();
  await settled(page);
  expect((await link.boundingBox())!.y).toBeCloseTo(before, 0);
});

for (const count of [0, 1]) test(`read-only ticket with ${count} messages needs no line or tools`, async ({ page }) => {
  await openReview(page, { readOnly: true, jobs: [], entries: [note('one', 'Only message')].slice(0, count) });
  await expect(review(page).getByText('Read only.')).toBeVisible();
  await expect(blocks(page)).toHaveCount(count);
  await expect(review(page).locator('.discussion-tools')).toHaveCount(0);
  if (count) expect(await blocks(page).evaluate(el => getComputedStyle(el, '::after').content)).toBe('none');
});

for (const width of [390, 820, 1180, 1440]) test(`faces and events line up without overlap at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await crowded(page);
  await button(page, 'Show 9 earlier').click();
  await settled(page);
  const rows = await list(page).evaluate(el => Array.from(el.querySelectorAll<HTMLElement>(':scope > :not(.discussion-history)'), row => {
    const rect = row.getBoundingClientRect();
    const face = row.querySelector('.discussion-byline [data-face]')?.getBoundingClientRect();
    const x = rect.left + row.clientLeft;
    return { top: rect.top, bottom: rect.bottom, right: rect.right, left: face?.left ?? rect.left,
      markTop: face ? face.y + face.height / 2 - rect.y : undefined,
      axis: x + parseFloat(getComputedStyle(row, '::after').left) + .5,
      center: face ? face.x + face.width / 2 : x + parseFloat(getComputedStyle(row, '::before').left),
      overflow: row.scrollWidth - row.clientWidth, overlap: face && face.right >= rect.left };
  }));
  expect(rows).toHaveLength(14);
  for (const [i, row] of rows.entries()) {
    expect(row.center).toBeCloseTo(rows[0].axis, 0);
    if (row.markTop !== undefined) expect(row.markTop).toBeCloseTo(24, 0);
    expect(row.overlap).toBeFalsy();
    expect(row.left).toBeGreaterThanOrEqual(0);
    expect(row.right).toBeLessThanOrEqual(width);
    expect(row.overflow).toBe(0);
    if (i) expect(row.top).toBeGreaterThanOrEqual(rows[i - 1].bottom);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
});
