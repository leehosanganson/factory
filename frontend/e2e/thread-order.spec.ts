import { expect, test, type Page } from './fixture.js';
import { openReview, result, review, runningJob } from './review-mock.js';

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
const newestLabel = 'Newest first. Switch to oldest first';
const oldestLabel = 'Oldest first. Switch to newest first';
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
  await expect(review(page).locator('.ticket-story ~ .ticket-talk > .composer-slot ~ .discussion-tools ~ .ticket-discussion')).toBeVisible();
  await expect(review(page).locator('.ticket-story')).toContainText('Greet people by name');
  await ordered(page, newest);
});

test('order changes in the document and on screen and survives reload', async ({ page }) => {
  await crowded(page);
  await expect(button(page, newestLabel)).toHaveAttribute('title', newestLabel);
  await expect(button(page, newestLabel)).toHaveText('Newest first');
  await button(page, newestLabel).click();
  await expect(button(page, oldestLabel)).toHaveAttribute('title', oldestLabel);
  await expect(button(page, oldestLabel)).toHaveText('Oldest first');
  await ordered(page, [...newest].reverse());
  await page.reload();
  await ordered(page, [...newest].reverse());
  await button(page, oldestLabel).click();
  await ordered(page, newest);
});

test('two fast changes finish at the original order', async ({ page }) => {
  await crowded(page);
  await button(page, newestLabel).dblclick();
  await ordered(page, newest);
  await expect(button(page, newestLabel)).toBeVisible();
});

for (const reducedMotion of ['reduce', 'no-preference'] as const) test(`sort animation: ${reducedMotion}`, async ({ page }) => {
  await page.emulateMedia({ reducedMotion });
  await crowded(page);
  const moves = await button(page, newestLabel).evaluate(async el => {
    (el as HTMLButtonElement).click();
    await Promise.resolve();
    return Array.from(document.querySelectorAll('.ticket-discussion > li')).some(row => row.getAnimations().some(a =>
      (a.effect as KeyframeEffect).getKeyframes().some(frame => String(frame.transform).startsWith('translate('))));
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

test('a read-only run does not hold the discussion open', async ({ page }) => {
  const entries = entriesForReview();
  entries.push(...Array.from({ length: 6 }, (_, i) => note('later' + i, 'Later ' + i)));
  await openReview(page, { entries, readOnly: true });
  await expect(blocks(page)).toHaveCount(4);
  await expect(blocks(page)).toContainText(['Later 5', 'Later 4', 'Later 3', 'Later 2']);
  await review(page).getByRole('button', { name: /Show .* earlier/ }).click();
  await expect(list(page)).toContainText('I changed the greeting');
});

test('stop instructions survive a filter, but not Keep going or sending', async ({ page }) => {
  const mock = await openReview(page, { jobs: [{ ...runningJob(), can_stop: true }], thread: { status: 'in_progress' }, entries: [note('one', 'First')] });
  const edit = button(page, 'Stop and send new instructions');
  const field = review(page).getByLabel('New instructions', { exact: true });
  await edit.click();
  await field.fill('Keep my draft');
  await button(page, 'Comments').click();
  await expect(field).toHaveCount(0);
  await button(page, 'All').click();
  await expect(field).toHaveValue('Keep my draft');
  await button(page, 'Keep going').click();
  await button(page, 'Comments').click();
  await button(page, 'All').click();
  await edit.click();
  await expect(field).toHaveValue('');
  await field.fill('Change direction');
  const original = mock.jobs;
  await button(page, 'Stop and send').click();
  await expect.poll(() => mock.bodies).toEqual(['Change direction']);
  await expect(edit).toHaveCount(0);
  // A reload before the server confirms would keep the words, and the field open.
  await expect(review(page).getByText('Stopping…')).toHaveCount(0);
  mock.jobs = original;
  await page.reload();
  await edit.click();
  await expect(field).toHaveValue('');
});

for (const touch of [false, true]) test.describe(touch ? 'touch' : 'mouse', () => {
  test.use({ hasTouch: touch });
  test('changing order and filter keeps the comment caret', async ({ page }) => {
    await crowded(page);
    const field = page.locator('#thread-comment');
    await field.fill('Keep typing');
    await field.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(4, 4));
    for (const name of [newestLabel, 'Comments']) {
      const control = button(page, name);
      if (touch) await control.tap();
      else await control.click();
      await expect(field).toBeFocused();
      expect(await field.evaluate((el: HTMLTextAreaElement) => el.selectionStart)).toBe(4);
    }
    await page.keyboard.type(' on');
    await expect(field).toHaveValue('Keep on typing');
    await button(page, oldestLabel).press('Enter');
    await expect(button(page, newestLabel)).toBeFocused();
  });
});

for (const width of [390, 820]) for (const native of [false, true]) test(`growth above the reader preserves the row at ${width}, native anchoring ${native}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 540 });
  const entries = await crowded(page);
  if (!native) await list(page).evaluate(el => el.closest<HTMLElement>('.request-peek')!.style.overflowAnchor = 'none');
  await button(page, 'Show 9 earlier').click();
  await settled(page);
  const text = list(page).getByText('Review pass 5');
  await text.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const before = (await text.boundingBox())!.y;
  Object.assign(entries.find(row => row.id === 'pending')!, { body: reply, reply_state: 'done' });
  await expect(list(page).getByText('Replying…')).toHaveCount(0, { timeout: 8000 });
  await expect.poll(async () => (await text.boundingBox())!.y).toBeCloseTo(before, 0);
  await blocks(page).first().evaluate(el => el.style.minHeight = '700px');
  await expect.poll(async () => (await text.boundingBox())!.y).toBeCloseTo(before, 0);
  await text.evaluate(el => el.style.minHeight = '500px');
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  expect((await text.boundingBox())!.y).toBeCloseTo(before, 0);
});

for (const width of [390, 820]) test(`a refresh cannot fold the comment being read at ${width}`, async ({ page }) => {
  // Low enough that the comment can reach the top on both layouts.
  await page.setViewportSize({ width, height: 380 });
  const entries = await crowded(page);
  await button(page, 'Comments').click();
  await settled(page);
  const text = list(page).getByText('Try the profile instead.');
  await text.evaluate(el => el.scrollIntoView({ block: 'start' }));
  const before = (await text.boundingBox())!.y;
  entries.push(note('fresh', 'New comment'));
  await expect(list(page).getByText('New comment')).toBeVisible({ timeout: 8000 });
  await expect(text).toBeInViewport();
  expect((await text.boundingBox())!.y).toBeCloseTo(before, 0);
  await review(page).evaluate(el => el.closest('.request-peek')!.scrollTo(0, 0));
  await expect(text).toHaveCount(0);
});

test('the fold follows the old end in both orders', async ({ page }) => {
  await crowded(page);
  await expect(list(page).locator('li:last-child > button')).toHaveText('Show 9 earlier');
  await button(page, newestLabel).click();
  await list(page).locator('li:first-child > button').click();
  await expect(blocks(page).first()).toContainText('Review pass 1');
  await button(page, 'Show recent').click();
  await ordered(page, [...newest].reverse());
});

test('the acting run and everything since it remain open', async ({ page }) => {
  const entries = entriesForReview();
  entries.push(...Array.from({ length: 6 }, (_, i) => note('later' + i, 'Later ' + i)));
  await openReview(page, { entries });
  await expect(list(page).getByText('README.md', { exact: true })).toBeVisible();
  await expect(blocks(page).filter({ hasText: /Later \d/ })).toHaveCount(6);
  await expect(blocks(page).last()).toContainText('I changed the greeting');
});

test('an open question and answer stay above the list', async ({ page }) => {
  const question = 'Which name?';
  await openReview(page, { thread: { status: 'needs_answer' }, jobs: [result({ reply: undefined, awaiting_answer: { question }, pull_request: undefined })], entries: [note('one', 'First'), note('two', 'Second')] });
  await button(page, newestLabel).click();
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

// On a phone the sheet slides in, so its rows are still moving when Back restores the place.
for (const width of [390, 1280]) test(`Back restores the selected view, link and scroll position at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 720 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.route('**/users/person/bob/work', route => {
    const empty = { tickets: [], more: false };
    return route.fulfill({ json: { user: { kind: 'person', id: 'bob', name: 'Bob Lee' }, working: empty, next: empty, waiting: empty, finished: empty } });
  });
  const entries = entriesForReview();
  Object.assign(entries[6], { body: 'Review pass 6 @bob', mentions: [{ kind: 'person', id: 'bob', name: 'Bob Lee' }] });
  await openReview(page, { entries });
  await button(page, 'Comments').click();
  await button(page, 'Show 8 earlier').click();
  await settled(page);
  const link = blocks(page).filter({ hasText: 'Review pass 6' }).getByRole('link').nth(1);
  await link.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const box = (await link.boundingBox())!, before = box.y;
  // A press by place: a second try of click() scrolls the link elsewhere first.
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  await expect(page.getByRole('heading', { name: 'Bob Lee' })).toBeVisible();
  entries.push(note('new', 'Another comment'));
  // Deliver the comments while the desktop sheet is still growing into place.
  if (width === 1280) await page.route('**/threads/*/entries**', async route => {
    await review(page).evaluate(el => {
      const sheet = el.closest('.request-peek')!;
      const zoom = sheet.animate([{ transform: 'scale(.96)' }, { transform: 'none' }], { duration: 1000 });
      zoom.pause();
      zoom.currentTime = 500;
    });
    await route.fallback();
  }, { times: 1 });
  await page.goBack();
  await expect(link).toBeFocused();
  if (width === 1280) await link.evaluate(el => {
    for (const animation of el.closest('.request-peek')!.getAnimations()) {
      if (animation.playState === 'paused') animation.finish();
    }
  });
  await expect(button(page, 'Show recent')).toBeVisible();
  await expect(button(page, 'Comments')).toHaveAttribute('aria-pressed', 'true');
  await expect(button(page, newestLabel)).toBeVisible();
  await expect.poll(() => list(page).evaluate(el => el.closest('.request-peek')!.getAnimations().length)).toBe(0);
  await settled(page);
  expect((await link.boundingBox())!.y).toBeCloseTo(before, 0);
});

test('the place stays when the list changes while the sheet slides in', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 720 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await openReview(page, { entries: entriesForReview() });
  await list(page).getByRole('button', { name: /^Show \d+ earlier$/ }).click();
  await settled(page);
  const place = () => list(page).evaluate(el => el.closest('.request-peek')!.scrollTop);
  const row = blocks(page).filter({ hasText: 'Review pass 6' });
  await row.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const before = await place();
  expect(before).toBeGreaterThan(0);
  // Hold the slide halfway, so that the change always falls into it.
  await list(page).evaluate(el => {
    const sheet = el.closest<HTMLElement>('.request-peek')!;
    const slide = sheet.animate([{ transform: 'translateY(300px)' }, { transform: 'none' }], { duration: 1000 });
    slide.pause();
    sheet.dispatchEvent(new Event('scroll'));
    slide.currentTime = 900;
    (el.lastElementChild as HTMLElement).style.paddingBottom = '40px';
  });
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
  expect(await place()).toBeCloseTo(before, 0);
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
  const line = await blocks(page).first().evaluate(el => getComputedStyle(el).borderLeftColor);
  const colours = await list(page).evaluate(el => Array.from(el.children).slice(0, -2).map(row => getComputedStyle(row, '::after').backgroundColor));
  expect(new Set(colours)).toEqual(new Set([line]));
  expect(await list(page).locator('.discussion-event').evaluate(el => getComputedStyle(el, '::before').backgroundColor)).toBe(line);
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
