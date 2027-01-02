import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from './fixture.js';
import { mockEvents } from './tickets-mock.js';
import { oldContainers, openReview as openMock, requestID, result, review, runningJob } from './review-mock.js';
import { awkwardReview, expectNothingBroken } from './awkward-samples.js';

// The decision row: checks, "Review PR #3", Send back and Approve stay at the bottom of the reading column.
//
// | Awkward case                                   | Test                                                         |
// | ---------------------------------------------- | ------------------------------------------------------------ |
// | 20-paragraph reply, every width and place       | the decision stays while a long reply scrolls                |
// | Crowded ticket, 24 files, failed check         | a crowded ticket shows its decision at once                  |
// | No pull request                                | without a pull request there is no link                      |
// | GitLab; the link is also in Changed            | the link says what it does wherever else the change is named |
// | Checks failed, not run, not finished           | the question before approving opens in sight                 |
// | A check with a long output                     | opened checks scroll inside the row                          |
// | Merge conflict, checks still running, closed   | a refusal stands beside the buttons                          |
// | Two results                                    | the row acts on the change that waits                        |
// | Approved with the mouse or the keyboard        | after approving, focus is on the outcome                     |
// | Merged by someone else while open              | a ticket finished elsewhere keeps the focus on the page      |
// | Typing while it is merged                      | a ticket finished elsewhere keeps the focus on the page      |
// | Notes without changes (with changes: keep-in-sight.spec.ts); Todo, working, failed, done, a question, a reader | nothing is pinned when nothing is to decide |
// | Work that was finished but not sent            | work that is held back keeps its choice in sight             |
// | The owner of someone else's ticket             | the owner of a teammate's ticket gets the same row           |
// | Very narrow; larger text                       | the row fits a very narrow page and larger text              |
// | Landscape phone; rotation with a draft         | on a short screen the row scrolls away and the draft stays   |
// | Touch keyboard open                            | the row leaves when a touch keyboard takes the room          |
// | Touch keyboard on a tablet, field near the row | tablet field stays clear                                     |
// | Destination changed on GitHub before Approve   | a changed base shows the refusal and the new destination     |
// | Home indicator on a phone                      | the row keeps clear of the home indicator                    |
// | Keyboard only                                  | no focused control hides behind the row                      |
// | A press on a field half behind the row         | only Tab moves a half covered field                          |
// | Tab in the column beside the row               | Tab beside the row does not move the discussion              |
// | Last line of the thread                        | the last line ends above the row                             |
// | Simulated containment                          | the row stays with simulated containing blocks                                |
// | A message comes up                             | a message does not lie on the row                            |
// | Double click on Approve anyway                 | a double click on Approve anyway approves once               |
// | Print                                          | print puts the row at the end                                |
const at = '2026-12-21T11:00:00Z';
const pull = 'https://github.com/example/site/pull/3';
const reply = Array.from({ length: 20 }, (_, i) => `Paragraph ${i + 1}. ` + 'The greeting now names the reader and keeps the links it had before. '.repeat(4)).join('\n\n');
const entry = (id: string, fields: object = {}) => ({ id, kind: 'comment', body: 'Remark ' + id, author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at, ...fields });
const said = (body: string, job_id = 'run-1') => entry('reply-' + job_id, { kind: 'result', body, job_id, author: 'codex', author_name: 'Codex', author_kind: 'agent' });
const criteria = ['Greet by name', 'Works on a phone', 'Keep the links'].map((text, i) => ({ id: 'c' + i, text, revision: 1, checked: i < 2 }));
const long = { criteria, jobs: [result({ reply })], entries: [entry('first'), said(reply)] };
const unchecked = { checks: [], limitations: [] };
const failedChecks = { checks: [{ name: 'tests', outcome: 'failed', detail: '2 tests failed.' }, { name: 'lint', outcome: 'passed' }] };

// The pop-up slides in on a phone, so it has to stand still before anything is measured.
const openReview = async (page: Page, options: Parameters<typeof openMock>[1]) => {
  const mock = await openMock(page, options);
  await page.locator('.request-peek').evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
  return mock;
};
const button = (page: Page, name: string) => review(page).getByRole('button', { name, exact: true });
const approve = (page: Page) => button(page, 'Approve');
const link = (page: Page) => review(page).getByRole('link', { name: /^Review changes/ });
const row = (page: Page) => review(page).locator('.ticket-choice');
const outcome = (page: Page) => review(page).locator('.ticket-state');
const question = (page: Page) => page.getByRole('group', { name: 'Approve anyway?', exact: true });
const box = async (target: ReturnType<Page['locator']>) => (await target.boundingBox())!;
const fullPage = async (page: Page) => {
  await page.evaluate(id => { location.hash = '#request/' + id + '/page'; }, requestID);
  await expect(page.locator('.ticket-page')).toBeVisible();
  await expect(review(page).getByRole('heading', { level: 2 })).toBeVisible();
};
const scrollTo = (page: Page, part: number) => page.evaluate(part => {
  const area = document.querySelector('.request-peek') ?? document.scrollingElement!;
  area.scrollTop = (area.scrollHeight - area.clientHeight) * part;
}, part);
const scrolled = (page: Page) => page.evaluate(() => (document.querySelector('.request-peek') ?? document.scrollingElement!).scrollTop);
// inSight says that a control is whole, in the window, and what a press at its middle reaches.
const inSight = (page: Page, target: ReturnType<Page['locator']>) => target.evaluate(node => {
  const box = node.getBoundingClientRect();
  const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
  return box.top >= 0 && box.bottom <= innerHeight && !!hit && node.contains(hit);
});
// press uses the mouse where the control stands, as a click() of the test would first scroll to it.
const press = async (page: Page, target: ReturnType<Page['locator']>) => {
  expect(await inSight(page, target)).toBe(true);
  const at = await box(target);
  await page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
};
const sizes = [[390, 844], [820, 1180], [1180, 820], [1440, 900]] as const;

for (const [width, height] of sizes) test(`the decision stays while a long reply scrolls at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await openReview(page, long);
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await expect(review(page).getByText('Paragraph 20.')).toBeAttached();
    for (const part of [0, .5, 1]) {
      await scrollTo(page, part);
      for (const target of [row(page).locator('.check-mark'), link(page), button(page, 'Send back'), approve(page)]) expect(await inSight(page, target), `${place} ${part}`).toBe(true);
    }
    await expect(link(page)).toHaveText('Review PR #3');
    await expect(link(page)).toHaveAttribute('href', pull);
    await expect(link(page)).toHaveAttribute('target', '_blank');
    const area = await box(row(page));
    const tools = await box(row(page).locator('.check-mark'));
    const decision = await box(approve(page));
    // One line where it fits, two on a phone.
    if (width === 390) {
      expect(decision.y).toBeGreaterThanOrEqual(tools.y + tools.height);
      expect(area.height).toBeLessThan(125);
    } else {
      expect(Math.abs(tools.y + tools.height / 2 - decision.y - decision.height / 2)).toBeLessThan(2);
      expect(area.height).toBeLessThan(66);
    }
    if (width >= 1180) expect(area.x + area.width).toBeLessThan((await box(review(page).locator('.ticket-side'))).x);
    await expectNothingBroken(page, '.thread-result');
  }
});

for (const [width, height] of sizes) test(`a crowded ticket shows its decision at once at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await openReview(page, awkwardReview());
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await expect(review(page).getByText('Looks good on my phone.')).toBeAttached();
    for (const target of [link(page), button(page, 'Send back'), approve(page)]) await expect.poll(() => inSight(page, target), place).toBe(true);
    await expectNothingBroken(page, '.thread-result');
  }
});

test('without a pull request there is no link', async ({ page }) => {
  await openReview(page, { ...long, jobs: [result({ reply, pull_request: undefined, can_accept: true, download: true })] });
  expect(await inSight(page, approve(page))).toBe(true);
  await expect(link(page)).toHaveCount(0);
  await expect(row(page).getByRole('link')).toHaveCount(0);
});

test('the link says what it does wherever else the change is named', async ({ page }) => {
  await openReview(page, { ...long, assets: [{ kind: 'pull_request', group: 'changed', title: 'Pull request #3', url: pull, href: pull, job_id: 'run-1', project: 'site', at }],
    jobs: [result({ reply, pull_request: { url: pull, number: 3, can_merge: true, review: { state: 'waiting', base: 'main' } } })] });
  await expect(row(page).getByRole('link')).toHaveText(['Review PR #3']);
  await expect(row(page).getByRole('link')).toHaveAccessibleName('Review changes, pull request #3 into main');
  await expect(review(page).getByRole('link', { name: '#3', exact: true })).toHaveCount(0);
});

for (const [name, verification, words] of [
  ['failed', failedChecks, 'Not every check passed: Project tests failed.'],
  ['not run', unchecked, 'No tests or checks ran on this work.'],
  ['not finished', { checks: [{ name: 'tests', outcome: 'not_completed' }] }, 'Not every check passed: Project tests did not finish.'],
] as const) for (const width of [390, 1180]) test(`the question before approving opens in sight: ${name} at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 820 });
  const mock = await openReview(page, { ...long, jobs: [result({ reply, verification })] });
  await scrollTo(page, .4);
  const before = await scrolled(page);
  await press(page, approve(page));
  await expect(question(page)).toBeFocused();
  await expect(question(page)).toContainText(words);
  await expect(question(page)).toBeInViewport({ ratio: 1 });
  for (const label of ['Check this work', 'Cancel', 'Approve anyway']) expect(await inSight(page, question(page).getByRole('button', { name: label, exact: true }))).toBe(true);
  await press(page, question(page).getByRole('button', { name: 'Cancel', exact: true }));
  await expect(approve(page)).toBeFocused();
  expect(Math.abs(await scrolled(page) - before)).toBeLessThan(2);
  expect(mock.merges).toBe(0);
  await expectNothingBroken(page, '.thread-result');
});

test('opened checks scroll inside the row', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, { ...long, jobs: [result({ reply, verification: { checks: Array.from({ length: 30 }, (_, i) => ({ name: 'check-' + (i + 1), outcome: 'passed' })) } })] });
  await press(page, row(page).locator('.check-mark'));
  const list = row(page).locator('.safe-outcome');
  await list.getByText('25 more checks').click();
  await expect(list.getByText('Project check 30')).toBeAttached();
  expect(await list.evaluate(node => node.scrollHeight > node.clientHeight)).toBe(true);
  expect((await box(row(page))).height).toBeLessThan(844 * .7);
  await expect(list).toHaveAttribute('tabindex', '0');
  await page.keyboard.press('Shift+Tab');
  await expect(list).toBeFocused();
  await page.keyboard.press('End');
  await expect.poll(() => list.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
  expect(await inSight(page, approve(page))).toBe(true);
  expect((await new AxeBuilder({ page }).include('.ticket-choice').withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  await press(page, row(page).locator('.check-mark'));
  await expect(list).toHaveCount(0);
});

for (const [code, message, stays] of [
  ['merge_conflict', 'This change does not fit the newest version. Send it back.', true],
  ['checks_running', 'Checks are still running. Try again in a minute.', true],
  ['pr_closed', 'This pull request was closed on GitHub.', false],
] as const) test(`a refusal stands beside the buttons: ${code}`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, long);
  await page.route('**/ui/api/v1/threads/*/merge', route => route.fulfill({ status: 409, json: { error: { code, message } } }));
  await scrollTo(page, .5);
  await press(page, approve(page));
  const error = review(page).locator('[data-message="error"]');
  await expect(error).toHaveText(message);
  await expect(error).toBeInViewport({ ratio: 1 });
  await expect(approve(page)).toHaveCount(stays ? 1 : 0);
  expect(await inSight(page, link(page))).toBe(true);
  expect(await inSight(page, button(page, 'Send back'))).toBe(true);
  if (stays) await expect(approve(page)).toBeFocused();
  else await expect(link(page)).toBeFocused();
});

const change = (base: string) => ({ url: pull, number: 3, can_merge: true, review: { state: 'waiting', base } });
const earlier = { ...long, thread: { status: 'done', outcome: 'failed', failure_reason: 'The agent stopped.' }, jobs: [
  result({ reply, pull_request: change('main') }), result({ id: 'run-2', status: 'failed', reply: 'The second try stopped.', pull_request: undefined, changes: undefined, verification: undefined }),
], entries: [...long.entries, said('The second try stopped.', 'run-2')] };
for (const comments of [false, true]) test('the row acts on the change that waits from ' + (comments ? 'Comments' : 'the failed reply'), async ({ page }) => {
  const mock = await openReview(page, earlier);
  const previous = row(page).getByRole('link', { name: 'Earlier result' });
  const action = row(page).getByRole('button', { name: 'Approve earlier result', exact: true });
  const filter = async () => {
    if (comments) await button(page, 'Comments').click();
    else await review(page).getByText('The second try stopped.').first().scrollIntoViewIfNeeded();
    await expect(review(page).getByText(comments ? 'Remark first' : 'The second try stopped.').first()).toBeInViewport();
    await expect(previous).toBeInViewport();
    await expect(row(page).getByRole('link', { name: /Review changes/ })).toHaveAttribute('href', pull);
    await expect(row(page).getByText('Into main')).toBeInViewport();
    await expect(action).toBeInViewport();
  };
  await filter();
  await previous.click();
  await expect(button(page, 'All')).toHaveAttribute('aria-pressed', 'true');
  await expect(review(page).getByText('Paragraph 1.', { exact: false }).first()).toBeInViewport();
  await filter();
  const request = page.waitForRequest('**/threads/' + requestID + '/merge');
  await action.click();
  // If-Match guards the latest run, not the merge target. The server selects the only can_merge result.
  expect((await request).headers()['if-match']).toBe('"run-2"');
  expect(mock.jobs.filter(job => (job.pull_request as typeof earlier.jobs[number] | undefined)?.can_merge).map(job => job.id)).toEqual(['run-1']);
  await expect.poll(() => mock.merges).toBe(1);
});

test('the destination fits in two lines at 320px', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 844 });
  const base = 'release/' + 'very-long-'.repeat(12);
  await openReview(page, { ...long, jobs: [result({ reply, pull_request: change(base) })] });
  const into = row(page).getByText('Into ' + base, { exact: true });
  await expect(into).toHaveAttribute('title', 'Into ' + base);
  await expect(into).toHaveCSS('text-overflow', 'ellipsis');
  expect(await into.evaluate(node => node.scrollWidth > node.clientWidth)).toBe(true);
  await expect(link(page)).toHaveAccessibleName('Review changes, pull request #3 into ' + base);
  expect((await box(row(page))).height).toBeLessThan(125);
});

test('a folder destination replaces the link', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { project: 'site', branch: 'factory/x', can_approve: true } })] });
  await expect(row(page).getByText('Into site')).toBeInViewport();
  await expect(link(page)).toHaveCount(0);
});

const manyChecks = (failures: number) => ({ checks: Array.from({ length: 30 }, (_, i) => ({ name: 'check-' + (i + 1), outcome: i < failures ? 'failed' : 'passed' })) });
test('a short summary names the failed count', async ({ page }) => {
  await openReview(page, { jobs: [result({ verification: manyChecks(2) })] });
  await expect(row(page).locator('.check-mark')).toHaveAccessibleName('2 of 30 failed');
});

test('long warnings scroll by keyboard without hiding the effect', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  await openReview(page, { ...long, jobs: [result({ reply, verification: manyChecks(30), pull_request: change('main') })] });
  await approve(page).click();
  await expect(question(page)).toHaveAccessibleDescription('30 of 30 failed. If you approve, pull request #3 is merged into main.');
  const why = question(page).locator('#approve-question-why');
  await expect(why).toContainText('Project check 30');
  const effect = question(page).getByText(/is merged into main/);
  expect(await inSight(page, effect)).toBe(true);
  await page.keyboard.press('Tab');
  await expect(why).toBeFocused();
  await page.keyboard.press('End');
  await expect.poll(() => why.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
  expect(await inSight(page, effect)).toBe(true);
  expect(await inSight(page, button(page, 'Approve anyway'))).toBe(true);
});

test.describe('touch', () => {
  test.use({ hasTouch: true });
  for (const width of [390, 820, 1180]) test('touch areas stay large at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 820 });
    await openReview(page, { ...long, jobs: [result({ verification: failedChecks })] });
    for (const open of [false, true]) {
      if (open) await approve(page).click();
      // The criteria shortcut is only a touch target when the column is folded.
      for (const control of await row(page).locator('button, a').filter({ visible: true }).all()) {
        const size = await box(control);
        expect(Math.min(size.width, size.height), await control.innerText()).toBeGreaterThanOrEqual(44);
      }
    }
  });
});

for (const place of ['pop-up', 'page']) for (const by of ['mouse', 'keyboard']) test(`after approving, focus is on the outcome: ${place}, ${by}`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, long);
  if (place === 'page') await fullPage(page);
  await scrollTo(page, .5);
  if (by === 'mouse') await press(page, approve(page));
  else { await approve(page).focus(); await page.keyboard.press('Enter'); }
  await expect(approve(page)).toHaveCount(0);
  await expect(outcome(page)).toBeFocused();
  await expect(outcome(page)).toHaveText('Done');
  await expect(outcome(page)).toBeInViewport({ ratio: 1 });
  await expect(row(page)).toHaveCount(0);
});

test('a final refusal without a link leaves a visible focus ring', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: undefined, can_accept: true })] });
  await page.route('**/merge', route => route.fulfill({ status: 409, json: { error: { code: 'not_available', message: 'Approve is not available.' } } }));
  await approve(page).press('Enter');
  await expect(row(page)).toBeFocused();
  await expect(row(page)).not.toHaveCSS('outline-style', 'none');
});

test('a different destination closes the question on the same run', async ({ page }) => {
  const events = await mockEvents(page);
  const job = (base: string) => result({ verification: unchecked, pull_request: change(base) });
  const mock = await openReview(page, { jobs: [job('main')] });
  await approve(page).click();
  await expect(question(page)).toContainText('into main');
  await button(page, 'Approve anyway').focus();
  mock.jobs = [job('release')];
  await events.send([requestID]);
  await expect(row(page).getByText('Into release')).toBeVisible();
  await expect(question(page)).toHaveCount(0);
  await approve(page).click();
  await expect(question(page)).toContainText('into release');
  expect(mock.merges).toBe(0);
});

test('a different destination during a press requires a new press', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { jobs: [result({ pull_request: change('main') })] });
  await approve(page).hover();
  await page.mouse.down();
  mock.jobs = [result({ pull_request: change('release') })];
  await events.send([requestID]);
  await expect(row(page).getByText('Into release')).toBeVisible();
  await page.mouse.up();
  await expect(approve(page)).toBeEnabled();
  expect(mock.merges).toBe(0);
  await approve(page).click();
  await expect.poll(() => mock.merges).toBe(1);
});

test('a changed base shows the refusal and the new destination', async ({ page }) => {
  const mock = await openReview(page, { jobs: [result({ pull_request: change('main') })] });
  const message = 'This change now goes into release. Check it and approve again.';
  await page.route('**/merge', async route => {
    mock.jobs = [result({ pull_request: change('release') })];
    await route.fulfill({ status: 409, json: { error: { code: 'base_changed', message } } });
  });
  await expect(row(page)).toContainText('Into main');
  const sent = page.waitForRequest('**/merge');
  await approve(page).click();
  expect.soft(await (await sent).headerValue('Factory-Expected-Base')).toBe('main');
  await expect(row(page)).toContainText('Into release');
  await expect(row(page)).toContainText(message);
  await expect(approve(page)).toBeEnabled();
});

test('a late success stays silent on a new run', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, long);
  let release!: () => void;
  const waiting = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/merge', async route => {
    await waiting;
    await route.fulfill({ json: { merged: true } });
  });
  await approve(page).click();
  await expect(button(page, 'Merging…')).toBeVisible();
  mock.jobs = [result({ id: 'run-2', pull_request: change('release') })];
  await events.send([requestID]);
  await expect(row(page).getByText('Into release')).toBeVisible();
  const refreshed = page.waitForResponse('**/threads/' + requestID);
  release();
  await refreshed;
  // The announcer gathers messages for 250ms before it speaks.
  await page.waitForTimeout(400);
  expect(await page.locator('[data-announcer="polite"]').textContent()).not.toContain('Approved.');
  const details = review(page).locator('.technical-details > summary');
  await details.focus();
  mock.thread = { ...mock.thread, completed_at: at };
  await events.send([requestID]);
  await expect(row(page)).toHaveCount(0);
  await expect.soft(details).toBeFocused({ timeout: 1000 });
  await expect(outcome(page)).not.toHaveAttribute('data-approved', 'true', { timeout: 1000 });
});

test('a late success of an older run keeps the approval of the new one', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { ...long, jobs: [result({ pull_request: change('main') })] });
  let release!: () => void;
  const waiting = new Promise<void>(resolve => { release = resolve; });
  let calls = 0;
  await page.route('**/merge', async route => {
    if (++calls === 1) await waiting;
    else mock.thread = { ...mock.thread, completed_at: at };
    await route.fulfill({ json: { merged: true } });
  });
  await approve(page).click();
  await expect(button(page, 'Merging…')).toBeVisible();
  mock.jobs = [result({ id: 'run-2', pull_request: change('release') })];
  await events.send([requestID]);
  await expect(row(page).getByText('Into release')).toBeVisible();
  await approve(page).click();
  await expect(outcome(page)).toHaveAttribute('data-approved', 'true');
  const finished = page.waitForResponse('**/merge');
  release();
  await (await finished).finished();
  await page.waitForTimeout(400);
  await expect(outcome(page)).toHaveAttribute('data-approved', 'true');
});

test('passing checks hide while confirming a different open branch', async ({ page }) => {
  const folder_result = { project: 'site', branch: 'factory/x', can_approve: true, other_branch: { open: 'release', expected: 'main' } };
  await openReview(page, { jobs: [result({ pull_request: undefined, folder_result })] });
  const mark = row(page).locator('.check-mark');
  await expect(mark).toBeVisible();
  await approve(page).click();
  await expect(question(page)).toBeVisible();
  await expect(mark).toHaveCount(0);
  await button(page, 'Cancel').click();
  await expect(mark).toHaveAttribute('aria-expanded', 'false');
});

for (const changed of ['run', 'destination', 'reviewer']) test('a late refusal cannot replace a newer decision: ' + changed, async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { ...long, jobs: [result({ pull_request: change('main') })] });
  let release!: () => void;
  const waiting = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/merge', async route => {
    await waiting;
    await route.fulfill({ status: 409, json: { error: { code: 'pr_closed', message: 'Old request closed.' } } });
  });
  await approve(page).click();
  await expect(button(page, 'Merging…')).toBeVisible();
  mock.thread = { ...mock.thread, title: 'Updated ticket', ...(changed === 'reviewer' && { owner: 'bob', owner_name: 'Bob Lee' }) };
  if (changed !== 'reviewer') mock.jobs = [result({ id: changed === 'run' ? 'run-2' : 'run-1', pull_request: change(changed === 'run' ? 'main' : 'release') })];
  await events.send([requestID]);
  await expect(review(page).getByRole('heading', { level: 2 })).toContainText('Updated ticket');
  expect.soft(await button(page, 'Merging…').count()).toBe(0);
  const finished = page.waitForResponse('**/merge');
  release();
  await (await finished).finished();
  await page.waitForTimeout(400);
  expect(await page.locator('[data-announcer="assertive"]').textContent()).not.toContain('Old request closed.');
  await expect(approve(page)).toBeEnabled();
  await expect(row(page)).not.toContainText('Old request closed.');
});

test('a ticket finished elsewhere keeps the focus on the page', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, long);
  const waiting = mock.thread;
  await approve(page).focus();
  mock.thread = { ...waiting, completed_at: at };
  await events.send([requestID]);
  await expect(row(page)).toHaveCount(0);
  await expect(outcome(page)).toBeFocused();
});

test('a ticket finished elsewhere leaves someone who types alone', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, long);
  const field = page.locator('#thread-comment');
  await field.fill('One more thing');
  mock.thread = { ...mock.thread, completed_at: at };
  await events.send([requestID]);
  await expect(approve(page)).toHaveCount(0);
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('One more thing');
});

const quiet: Record<string, Parameters<typeof openReview>[1]> = {
  'notes without changes': { jobs: [result({ reply, pull_request: undefined, changes: undefined, can_accept: true, verification: { checks: [], limitations: ['Factory did not run checks because this is a notebook.'] } })] },
  Todo: { thread: { status: 'todo', task: 'Say hello' }, jobs: [] },
  Working: { thread: { status: 'in_progress' }, jobs: [runningJob()] },
  Failed: { thread: { outcome: 'failed' }, jobs: [result({ status: 'failed', pull_request: undefined, changes: undefined })] },
  Done: { thread: { completed_at: at }, jobs: [result({ reply, pull_request: { url: pull, number: 3, review: { state: 'merged' } } })] },
  'a question': { thread: { status: 'needs_answer' }, jobs: [result({ reply: undefined, pull_request: undefined, changes: undefined, awaiting_answer: { question: 'Which greeting?' } })] },
  'a reader': { readOnly: true, jobs: [result({ specification: undefined })] },
};
for (const [name, set] of Object.entries(quiet)) test(`nothing is pinned when nothing is to decide: ${name}`, async ({ page }) => {
  await openReview(page, set);
  await expect(review(page).locator('.ticket-talk')).toBeVisible();
  await expect(approve(page)).toHaveCount(0);
  await expect(row(page)).toHaveCount(0);
});

test('the owner of a teammate\'s ticket gets the same row', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, { ...long, readOnly: true, thread: { owner: 'alice', owner_name: 'Alice', owner_mine: true }, jobs: [result({ specification: undefined, reply: undefined })] });
  await scrollTo(page, .5);
  for (const target of [row(page).locator('.check-mark'), link(page), approve(page)]) expect(await inSight(page, target)).toBe(true);
  await expect(button(page, 'Send back')).toHaveCount(0);
  await press(page, approve(page));
  await expect(outcome(page)).toBeFocused();
});

test('work that is held back keeps its choice in sight', async ({ page }) => {
  const delivery = { state: 'held', provider: 'github', reason: 'secret', tries: 0, at, job_id: 'run-1', computer: { name: 'mac-mini', online: true }, can_allow: true, commit: 'b'.repeat(40), checked: true,
    findings_total: 1, findings: [{ kind: 'Password', path: 'app.env', line: 4 }] };
  await openReview(page, { ...long, thread: { mine: true, delivery, outcome: 'failed' }, jobs: [result({ status: 'failed', delivery, download: true, pull_request: undefined, reply })] });
  await scrollTo(page, .5);
  expect(await inSight(page, button(page, 'Send anyway'))).toBe(true);
  expect(await inSight(page, button(page, 'Send back'))).toBe(true);
  await expect(link(page)).toHaveCount(0);
});

for (const [width, size] of [[320, 16], [390, 32], [1180, 24], [1180, 32]]) test(`the row fits a very narrow page and larger text: ${width}, ${size}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openReview(page, long);
  await page.evaluate(size => { document.documentElement.style.fontSize = size + 'px'; }, size);
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await scrollTo(page, .5);
    for (const target of [link(page), button(page, 'Send back'), approve(page)]) await expect.poll(() => inSight(page, target)).toBe(true);
    expect((await box(row(page))).height).toBeLessThan(844 / 3);
    await expectNothingBroken(page, '.ticket-choice');
  }
});

test('on a short screen the row scrolls away and the draft stays', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, long);
  const field = page.locator('#thread-comment');
  await field.fill('Say it shorter');
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') { await fullPage(page); await field.focus(); }
    for (const [width, height] of [[844, 390], [390, 844], [844, 390]]) {
      await page.setViewportSize({ width, height });
      // The viewport resize handler scrolls the focused field into view. Let it finish before scrolling away.
      await expect(page.locator(place === 'pop-up' ? '.request-peek' : '.ticket-page')).toHaveCSS('--visible-height', `${height}px`);
      await expect(field).toBeFocused();
      await expect(field).toHaveValue('Say it shorter');
      await scrollTo(page, .3);
      await expect.poll(() => inSight(page, approve(page)), `${place} ${width}`).toBe(height > 480);
    }
    await scrollTo(page, 1);
    expect(await inSight(page, approve(page))).toBe(true);
    await page.setViewportSize({ width: 390, height: 844 });
  }
});

for (const place of ['pop-up', 'page']) {
  test('the short screen reveals the question in the ' + place, async ({ page }) => {
    await page.setViewportSize({ width: 844, height: 390 });
    await openReview(page, { ...long, jobs: [result({ reply, verification: unchecked })] });
    if (place === 'page') await fullPage(page);
    await expect(review(page).getByText('Remark first')).toBeAttached();
    await scrollTo(page, 1);
    await press(page, approve(page));
    await expect(question(page)).toBeInViewport({ ratio: 1 });
    for (const name of ['Check this work', 'Cancel', 'Approve anyway']) expect(await inSight(page, button(page, name))).toBe(true);
  });
  for (const width of [390, 820]) test('the row leaves when a touch keyboard takes the room in the ' + place + ' at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openReview(page, { ...long, jobs: [result({ reply, verification: unchecked })] });
    if (place === 'page') await fullPage(page);
    await expect(review(page).getByText('Remark first')).toBeAttached();
    const field = page.locator('#thread-comment');
    await field.fill('Shorter');
    const keyboard = (height: number) => page.evaluate(height => {
      Object.defineProperty(visualViewport, 'height', { configurable: true, get: () => height });
      visualViewport!.dispatchEvent(new Event('resize'));
    }, height);
    await keyboard(420);
    await expect(row(page)).toHaveCSS('position', 'static');
    await expect(field).toBeFocused();
    await page.keyboard.type(' please');
    await expect(field).toHaveValue('Shorter please');
    await expect.poll(() => field.evaluate(node => node.getBoundingClientRect().bottom)).toBeLessThanOrEqual(420);
    await scrollTo(page, 1);
    expect(await approve(page).evaluate(node => node.getBoundingClientRect().bottom)).toBeLessThanOrEqual(420);
    await press(page, approve(page));
    await expect.poll(() => question(page).evaluate(node => node.getBoundingClientRect().bottom)).toBeLessThanOrEqual(420);
    expect(await inSight(page, button(page, 'Approve anyway'))).toBe(true);
    await button(page, 'Cancel').click();
    await keyboard(844);
    await expect(row(page)).toHaveCSS('position', 'sticky');
    await expect(field).toHaveValue('Shorter please');
  });
}

for (const place of ['pop-up', 'page']) for (const kind of ['comment', 'answer', 'criterion']) test('tablet field stays clear: ' + kind + ' in the ' + place, async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 1180 });
  const lines = Array.from({ length: 18 }, (_, i) => ({ id: 'c' + i, text: 'Line ' + i, revision: 1, checked: false }));
  await openReview(page, { ...long, criteria: lines, ...(kind === 'answer' && {
    entries: Array.from({ length: 15 }, (_, i) => entry(String(i))),
    thread: { status: 'needs_answer' }, jobs: [result({ reply, pull_request: undefined, awaiting_answer: { question: 'Which greeting?' } })],
  }) });
  if (place === 'page') await fullPage(page);
  if (kind === 'criterion') await button(page, 'Edit Line 16').click();
  const field = kind === 'comment' ? page.locator('#thread-comment') : review(page).getByRole('textbox', { name: kind === 'answer' ? 'Your answer' : 'Criterion' });
  await field.fill('Hello');
  const bottom = () => field.evaluate(node => node.getBoundingClientRect().bottom);
  // The keyboard will reach up to 630. Nothing is to decide during a question, so there the field starts behind the keyboard, not behind the row.
  const start = kind === 'answer' ? 640 : 610;
  await field.evaluate((node, start) => {
    const area = document.querySelector('.request-peek') ?? document.scrollingElement!;
    area.scrollTop += node.getBoundingClientRect().bottom - start;
  }, start);
  expect(await bottom()).toBeCloseTo(start, 0);
  await page.evaluate(() => {
    Object.defineProperties(visualViewport, { height: { value: 550 }, offsetTop: { value: 80 } });
    visualViewport!.dispatchEvent(new Event('resize'));
  });
  const limit = kind === 'answer' ? 630 : (await box(row(page))).y;
  expect(await bottom()).toBeLessThanOrEqual(limit);
  await expect(field).toBeFocused();
  // Well above the row, where nothing has to move.
  await page.evaluate(() => { (document.querySelector('.request-peek') ?? document.scrollingElement!).scrollTop += 100; });
  const before = await scrolled(page);
  await page.evaluate(() => visualViewport!.dispatchEvent(new Event('resize')));
  expect(await scrolled(page)).toBe(before);
});

for (const place of ['pop-up', 'page']) test('tablet keyboard leaves the decision visible in the ' + place, async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 1180 });
  await openReview(page, long);
  if (place === 'page') await fullPage(page);
  await expect(review(page).getByText('Remark first')).toBeAttached();
  await scrollTo(page, .5);
  await page.evaluate(() => {
    Object.defineProperties(visualViewport, { height: { value: 550 }, offsetTop: { value: 80 } });
    visualViewport!.dispatchEvent(new Event('resize'));
  });
  if (place === 'pop-up') {
    const sheet = await box(page.locator('.request-peek'));
    expect(sheet.y).toBeGreaterThan(80);
    expect(sheet.y + sheet.height).toBeLessThanOrEqual(630);
  }
  for (const target of [link(page), button(page, 'Send back'), approve(page)]) {
    const bounds = await box(target);
    expect(bounds.y).toBeGreaterThanOrEqual(80);
    expect(bounds.y + bounds.height).toBeLessThanOrEqual(630);
    expect(await inSight(page, target)).toBe(true);
  }
});

test('the criteria icon has space and a common centre in both places', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, long);
  await scrollTo(page, .5);
  for (const count of [row(page).locator('.criteria-open'), page.locator('.criteria-jump')]) {
    await expect(count).toBeVisible();
    const geometry = await count.evaluate(node => {
      const icon = node.querySelector('svg')!.getBoundingClientRect();
      const range = document.createRange();
      range.selectNodeContents(node.lastChild!.parentNode!);
      range.setStartAfter(node.querySelector('.visually-hidden')!);
      const words = range.getBoundingClientRect();
      return { gap: words.left - icon.right, offset: words.y + words.height / 2 - icon.y - icon.height / 2 };
    });
    expect(geometry.gap).toBeGreaterThanOrEqual(4);
    expect(Math.abs(geometry.offset)).toBeLessThanOrEqual(1);
  }
});

for (const width of [320, 390]) test('earlier links keep the destination with the review at ' + width, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openReview(page, earlier);
  const previous = await box(row(page).getByText('Earlier result'));
  const reviewLink = await box(link(page));
  const into = await box(row(page).getByText('Into main'));
  // Wider letters may need a second line; the review and the destination then stand there together.
  if (Math.abs(reviewLink.y - previous.y) < 2) expect(reviewLink.x - previous.x - previous.width).toBeGreaterThanOrEqual(8);
  expect(Math.abs(into.y + into.height / 2 - reviewLink.y - reviewLink.height / 2)).toBeLessThan(2);
  expect((await box(row(page))).height).toBeLessThan(180);
});

test('everyday decision fits one line on the full page at 1180', async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 820 });
  await openReview(page, { criteria, jobs: [result({ pull_request: change('main') })] });
  await fullPage(page);
  await expect(approve(page)).toBeVisible();
  const action = await box(approve(page));
  for (const target of [row(page).locator('.check-mark'), link(page), row(page).getByText('Into main'), row(page).locator('.criteria-open')]) {
    const item = await box(target);
    expect(Math.abs(item.y + item.height / 2 - action.y - action.height / 2)).toBeLessThan(2);
  }
});

test('the row keeps clear of the home indicator', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, long);
  const client = await page.context().newCDPSession(page);
  await client.send('Emulation.setSafeAreaInsetsOverride' as never, { insets: { bottom: 34, bottomMax: 34 } } as never);
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    for (const part of [.5, 1]) {
      await scrollTo(page, part);
      const area = await box(row(page));
      const action = await box(approve(page));
      expect(844 - action.y - action.height).toBeGreaterThanOrEqual(34);
      expect(Math.round(area.y + area.height)).toBe(844);
    }
  }
});

for (const place of ['pop-up', 'page']) test('expanded checks leave keyboard focus visible in the ' + place, async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 700 });
  const links = Array.from({ length: 18 }, (_, i) => '[Guide ' + i + '](https://example.com/' + i + ')').join('\n\n');
  await openReview(page, { ...long, entries: [entry('first'), said(links)], jobs: [result({ reply: links, verification: manyChecks(0) })] });
  if (place === 'page') await fullPage(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = '22px'; });
  await row(page).locator('.check-mark').click();
  await row(page).getByText('25 more checks').click();
  const guides = review(page).getByRole('link', { name: /^Guide / });
  await guides.first().focus();
  for (let i = 1; i < 18; i++) {
    await page.keyboard.press('Tab');
    await expect(guides.nth(i)).toBeFocused();
    expect(await inSight(page, guides.nth(i))).toBe(true);
  }
});

for (const place of ['pop-up', 'page']) test(`no focused control hides behind the row in the ${place}`, async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 700 });
  const links = Array.from({ length: 12 }, (_, i) => `[Guide ${i}](https://example.com/${i})\n\n` + 'A few more words about it. '.repeat(20)).join('\n\n');
  await openReview(page, { ...long, entries: [entry('first'), said(links)], jobs: [result({ reply: links })] });
  if (place === 'page') await fullPage(page);
  await review(page).getByRole('heading', { level: 2 }).focus();
  const inRow: string[] = [];
  for (let i = 0; i < 60; i++) {
    await page.keyboard.press('Tab');
    const seen = await page.evaluate(() => {
      const node = document.activeElement as HTMLElement;
      const bar = document.querySelector('.ticket-choice')!;
      const box = node.getBoundingClientRect();
      return { row: bar.contains(node), name: node.textContent!.trim(), hidden: !bar.contains(node) && !!node.closest('.thread-result') && box.bottom > bar.getBoundingClientRect().top + 1 };
    });
    expect(seen.hidden, seen.name).toBe(false);
    if (seen.row) inRow.push(seen.name);
    if (seen.name === 'Approve') break;
  }
  expect(inRow).toEqual(['Project tests', 'Review PR #3', 'Send back', 'Approve']);
});

test('only Tab moves a half covered field: a press or a closing dialog does not', async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 500 });
  await openReview(page, long);
  const field = review(page).getByRole('textbox', { name: 'Comment' });
  await page.evaluate(() => {
    const node = document.querySelector('.ticket-talk textarea')!;
    document.querySelector('.request-peek')!.scrollBy(0, node.getBoundingClientRect().top + 20 - document.querySelector('.ticket-choice')!.getBoundingClientRect().top);
  });
  const before = await box(field);
  expect(before.y + before.height).toBeGreaterThan((await box(row(page))).y);
  await page.mouse.click(before.x + 40, before.y + 10);
  await expect(field).toBeFocused();
  expect(Math.abs((await box(field)).y - before.y)).toBeLessThan(2);
  // A closing dialog gives the focus back in this way.
  await page.keyboard.press('Shift');
  await field.evaluate(node => { node.blur(); node.focus({ preventScroll: true }); });
  await page.evaluate(() => new Promise(done => setTimeout(done, 50)));
  expect(Math.abs((await box(field)).y - before.y)).toBeLessThan(2);
});

test('Tab beside the row does not move the discussion', async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 700 });
  const lines = Array.from({ length: 30 }, (_, i) => ({ id: 'c' + i, text: 'Line ' + (i + 1), revision: 1, checked: false }));
  await openReview(page, { ...long, criteria: lines, jobs: [result({ reply, verification: manyChecks(0) })] });
  await row(page).locator('.check-mark').click();
  const boxes = review(page).locator('.ticket-side').getByRole('checkbox');
  await boxes.first().focus();
  const start = await scrolled(page);
  expect(await page.locator('.request-peek').evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop)).toBeGreaterThan(200);
  let beside = false;
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press('Tab');
    beside ||= await page.evaluate(() => {
      const [at, edge] = [document.activeElement!, document.querySelector('.ticket-choice')!].map(node => node.getBoundingClientRect());
      return !!document.activeElement!.closest('.ticket-side') && at.bottom + 8 > edge.top && at.left > edge.right;
    });
    if (!await page.evaluate(() => !!document.activeElement!.closest('.ticket-side'))) break;
    expect(await scrolled(page)).toBe(start);
  }
  expect(beside).toBe(true);
});

for (const width of [390, 1180]) for (const place of ['pop-up', 'page']) test(`the last line ends above the row at ${width} in the ${place}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openReview(page, long);
  if (place === 'page') await fullPage(page);
  const details = review(page).getByText('Details', { exact: true });
  await details.click();
  await scrollTo(page, 1);
  const last = review(page).locator('.ticket-talk');
  const end = await box(last);
  expect(end.y + end.height).toBeLessThanOrEqual((await box(row(page))).y + 1);
  expect((await box(row(page))).y - end.y - end.height).toBeLessThan(40);
});

for (const place of ['pop-up', 'page']) test(`the row stays with simulated containing blocks in the ${place}`, async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 820 });
  await openReview(page, long);
  if (place === 'page') await fullPage(page);
  expect(await oldContainers(page)).toBe(1);
  for (const part of [0, .5, 1]) {
    await scrollTo(page, part);
    expect(await inSight(page, approve(page))).toBe(true);
  }
});

test('print puts the row at the end', async ({ page }) => {
  await openReview(page, long);
  await page.emulateMedia({ media: 'print', reducedMotion: 'reduce' });
  await expect(row(page)).toHaveCSS('position', 'static');
});

for (const width of [390, 1180]) test(`a message does not lie on the row at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 820 });
  await openReview(page, { ...long, jobs: [result({ reply, verification: manyChecks(10) })] });
  // The mock has no answer for a date, so saving one is refused.
  await review(page).getByRole('button', { name: 'Add ticket fields' }).click();
  await page.locator('[data-ticket-dates]').click();
  await page.getByRole('button', { name: 'Tomorrow', exact: true }).click();
  await expect(page.locator('.action-toast')).toBeVisible();
  for (const target of [null, row(page).locator('.check-mark'), approve(page)]) {
    if (target) await target.click();
    await expect.poll(async () => {
      const toast = await box(page.locator('.action-toast'));
      return toast.y + toast.height <= (await box(row(page))).y;
    }).toBe(true);
  }
});

for (const width of [390, 1180]) test(`a double click on Approve anyway approves once and reaches nothing else at ${width}`, async ({ page, context }) => {
  await page.setViewportSize({ width, height: 820 });
  const mock = await openReview(page, { jobs: [result({ verification: failedChecks })] });
  await page.route('**/merge', async route => { await new Promise(done => setTimeout(done, 300)); await route.fallback(); });
  await approve(page).dblclick();
  await expect(question(page)).toBeFocused();
  expect(mock.merges).toBe(0);
  await question(page).getByRole('button', { name: 'Approve anyway', exact: true }).dblclick();
  await expect(outcome(page)).toHaveText('Done');
  expect(mock.merges).toBe(1);
  expect(context.pages()).toHaveLength(1);
});
