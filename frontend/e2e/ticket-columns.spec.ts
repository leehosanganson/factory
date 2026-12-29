import { expect, test, type Page } from './fixture.js';
import { mockEvents } from './tickets-mock.js';
import { oldContainers, openReview, requestID, result, review, runningJob } from './review-mock.js';
import { awkwardReview, expectNothingBroken, longTitle, longWord } from './awkward-samples.js';

// A ticket has two columns when it has the room, and one otherwise.
//
// | Awkward case                                     | Test                                                    |
// | ------------------------------------------------ | ------------------------------------------------------- |
// | Every screen size, pop-up and full page          | one or two columns by the room                          |
// | Long title, labels, names; 30 criteria, 60 assets | a full ticket: the side stays while the discussion moves|
// | 100 assets, wider text                           | the side scrolls by itself, also with wider text        |
// | No criteria, assets or description               | an almost empty ticket has a short side                 |
// | Todo, started, working, question, failed, done, merged| each state keeps its decision beside its result         |
// | Reader without rights                            | a reader sees the same places without controls          |
// | Menus from the side                              | menus are not cut off by the side                       |
// | Dates, goal and asset search in a narrow place   | forms fit in the side                                   |
// | Drag with a mouse, finger and keyboard           | criteria move inside the narrow side                    |
// | Editing while live updates arrive                | a live update keeps the words and the place             |
// | Window made narrower, iPad turned while typing   | words and focus stay when the columns change            |
// | Work starts while the side is in use             | work that starts keeps the focus on the assignee        |
// | Sticky Approve row                               | the decision stays in sight over the left column only   |
// | Touch keyboard shrinks the viewport              | the editor stays above the keyboard                    |
// | Print; reduced motion                            | print shows the whole side                              |
// | Older Safari                                     | a message stays in the window on older Safari           |
// | Coming back from a link                          | back from a link restores the place                     |
// | Keyboard and screen reader order                 | Tab goes through the ticket in one order                |
const at = '2026-12-21T11:00:00Z';
const side = (page: Page) => review(page).locator('.ticket-side');
const title = (page: Page) => review(page).getByRole('heading', { level: 2 });
const facts = (page: Page) => review(page).locator('.ticket-facts');
const criteriaList = (page: Page) => review(page).getByRole('region', { name: 'Success criteria' });
const comment = (page: Page) => review(page).locator('#thread-comment');
const criterion = (id: string, text: string, checked = false) => ({ id, text, revision: 1, checked });
const three = [criterion('a', 'Greet by name'), criterion('b', 'Works on a phone'), criterion('c', 'Keep the links')];
const asset = (i: number, group = 'mentioned') => ({ kind: 'page', group, asset_id: 'A-' + i, project: 'site', title: 'Plan ' + i, file: `plan-${i}.md`, removable: true, at });
const remark = (i: number) => ({ id: 'c' + i, kind: 'comment', body: 'Remark ' + i, author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at });
const story = { id: 'start', kind: 'request', job_id: 'run-1', body: 'Say hello\nWelcome new readers to the site.', author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at };
const long = { criteria: three, assets: [asset(1)], entries: [story, ...Array.from({ length: 30 }, (_, i) => remark(i))] };

async function box(target: ReturnType<typeof side>) {
  const found = await target.boundingBox();
  expect(found).not.toBeNull();
  return found!;
}
const columns = (page: Page) => side(page).evaluate(node => getComputedStyle(node).display === 'contents' ? 1 : 2);
async function fullPage(page: Page) {
  await page.evaluate(hash => { window.location.hash = hash; }, `#request/${requestID}/page`);
  await expect(page.locator('.request-top')).toBeVisible();
  await expect(title(page)).toBeVisible();
}
const scroller = (page: Page) => page.evaluate(() => {
  const sheet = document.querySelector('.request-peek');
  if (sheet) sheet.scrollTop = sheet.scrollHeight; else window.scrollTo(0, document.documentElement.scrollHeight);
});

for (const [width, height, count] of [[390, 844, 1], [820, 1180, 1], [1180, 820, 2], [1440, 900, 2], [1920, 1080, 2]] as const) test.describe(`${width}x${height}`, () => {
  test.use({ viewport: { width, height }, hasTouch: width < 1200 });
  test('one or two columns by the room', async ({ page }) => {
    await openReview(page, long);
    for (const place of ['pop-up', 'page']) {
      if (place === 'page') await fullPage(page);
      expect(await columns(page), place).toBe(count);
      const [head, fact, text, goals, mentioned, field] = await Promise.all([
        title(page), facts(page), review(page).locator('.ticket-story'), criteriaList(page), review(page).getByRole('region', { name: 'Mentioned' }), comment(page),
      ].map(box));
      const under = (a: typeof head, b: typeof head) => expect(b.y).toBeGreaterThanOrEqual(a.y + a.height - 1);
      if (count === 1) {
        under(head, fact); under(fact, text); under(text, goals); under(goals, mentioned); under(mentioned, field);
      } else {
        for (const row of [fact, goals, mentioned]) expect(row.x).toBeGreaterThan(text.x + text.width + 15);
        expect(fact.width).toBeGreaterThanOrEqual(280);
        expect(fact.width).toBeLessThanOrEqual(340);
        expect(text.width).toBeGreaterThan(fact.width * 1.4);
        expect(await review(page).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
        const state = await box(facts(page).locator('.ticket-state'));
        expect(Math.abs(state.y + state.height / 2 - head.y - head.height / 2), 'the state stands beside the title').toBeLessThan(2);
        under(head, text); under(text, field); under(fact, goals); under(goals, mentioned);
      }
      await expectNothingBroken(page, '.thread-result');
    }
  });

  test('a full ticket: the side stays while the discussion moves', async ({ page }) => {
    const full = awkwardReview();
    await openReview(page, { ...full, thread: { ...full.thread, position: 1 } });
    await expect(facts(page).getByText(full.thread.labels![2])).toBeVisible();
    await expect(review(page).getByText('Looks good on my phone.')).toBeVisible();
    for (const place of ['pop-up', 'page']) {
      if (place === 'page') await fullPage(page);
      await expectNothingBroken(page, '.thread-result');
      await scroller(page);
      const jump = page.getByRole('button', { name: 'Success criteria 10 of 30' });
      if (count === 1) {
        await expect(jump).toBeInViewport();
        continue;
      }
      await expect(jump).toHaveCount(0);
      await expect(criteriaList(page)).toBeInViewport();
      await expect(criteriaList(page).getByText('10 of 30', { exact: true })).toBeInViewport();
      const area = await box(side(page));
      expect(area.y + area.height).toBeLessThanOrEqual(height);
      const bar = await box(page.locator(place === 'page' ? '.request-top' : '.peek-actions'));
      expect((await box(facts(page).locator('.ticket-state > svg'))).y).toBeGreaterThanOrEqual(bar.y + bar.height - 1);
    }
  });
});

test.describe('two columns', () => {
  test.use({ viewport: { width: 1180, height: 820 } });

  test('the side scrolls by itself, also with wider text', async ({ page }) => {
    await openReview(page, { ...awkwardReview(), assets: Array.from({ length: 100 }, (_, i) => ({ ...asset(i, i % 2 ? 'changed' : 'mentioned'), title: i ? longWord : longTitle, by: { id: 'bob', name: 'Bob Lee', kind: 'person' } })) });
    await page.evaluate(() => { document.documentElement.style.fontSize = '107.5%'; document.querySelector<HTMLElement>('.request-peek')!.style.letterSpacing = '.02em'; });
    const more = side(page).getByRole('button', { name: /^Show \d+ more$/ });
    while (await more.count()) await more.last().click();
    const last = side(page).getByRole('link').last();
    await page.locator('.request-peek').evaluate(node => { node.scrollTop = 0; });
    await side(page).hover({ position: { x: 4, y: 300 } });
    await page.mouse.wheel(0, 20000);
    await expect(last).toBeInViewport();
    await expect(title(page)).toBeInViewport();
    expect(await side(page).evaluate(node => node.scrollTop)).toBeGreaterThan(0);
    expect(await side(page).evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(0);
    await expect(last).toHaveAttribute('title', new RegExp('A-98$'));
    const remove = side(page).getByRole('button', { name: /^Remove .* from ticket$/ }).last();
    await expect(remove).toBeInViewport({ ratio: 1 });
    await last.focus();
    await expect(last.getByRole('img', { name: 'Bob Lee' })).toBeInViewport({ ratio: 1 });
    expect(await last.locator('.asset-title > :last-child').evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
    await expectNothingBroken(page, '.thread-result');
  });

  test('the wheel continues into the discussion at the end of the side', async ({ page }) => {
    await openReview(page, awkwardReview());
    await expect(review(page).getByText('Looks good on my phone.')).toBeVisible();
    const ticket = page.locator('.request-peek');
    await side(page).hover({ position: { x: 4, y: 300 } });
    expect(await side(page).evaluate(node => { node.scrollTop = node.scrollHeight; return node.scrollTop; })).toBeGreaterThan(0);
    const before = await ticket.evaluate(node => node.scrollTop);
    await page.mouse.wheel(0, 500);
    await expect.poll(() => ticket.evaluate(node => node.scrollTop)).toBeGreaterThan(before);
  });

  test('the decision moves below the result links when they need the width', async ({ page }) => {
    await openReview(page, { criteria: three.map((row, i) => ({ ...row, checked: i < 2 })) });
    await fullPage(page);
    const choice = review(page).locator('.ticket-choice');
    await expect(choice).toContainText('2 of 3');
    const links = review(page).locator('.decision-actions:has(+ .ticket-choice)');
    const row = await box(links);
    expect((await box(choice)).y).toBeGreaterThanOrEqual(row.y + row.height);
    const tools = await Promise.all(['.check-mark', '.result-place', '.file-total'].map(selector => box(links.locator(selector))));
    for (const tool of tools) expect(Math.abs(tool.y + tool.height / 2 - row.y - row.height / 2)).toBeLessThan(2);
  });

  test('an almost empty ticket has a short side', async ({ page }) => {
    await openReview(page, { thread: { status: 'todo', task: 'Say hello' }, jobs: [] });
    expect(await columns(page)).toBe(2);
    const area = await box(side(page));
    expect(area.height).toBeLessThan(160);
    await expect(side(page).getByRole('heading')).toHaveCount(0);
    await expect(side(page).getByRole('button', { name: 'Add success criteria' })).toHaveCount(1);
    await expect(side(page).getByRole('button', { name: 'Add asset' })).toHaveCount(1);
  });

  const failed = result({ status: 'failed', changes: undefined, pull_request: undefined, verification: undefined, reply: 'The list was missing.' });
  const asks = result({ status: 'succeeded', changes: undefined, pull_request: undefined, verification: undefined, reply: undefined, awaiting_answer: { question: 'Which greeting?' } });
  const states: Record<string, { set: Parameters<typeof openReview>[1]; buttons: string[]; text: string }> = {
    Todo: { set: { thread: { status: 'todo', task: 'Say hello' }, jobs: [] }, buttons: ['Complete', 'Start'], text: 'Todo' },
    started: { set: { thread: { status: 'todo', state: 'working', started_at: at, owner: 'alice', owner_mine: true, task: 'Say hello' }, jobs: [] }, buttons: ['Complete'], text: 'Working' },
    Working: { set: { thread: { status: 'in_progress' }, jobs: [runningJob([{ code: 'running', at }])] }, buttons: ['Comment'], text: 'Working' },
    'Needs you': { set: { thread: { status: 'needs_answer' }, jobs: [asks] }, buttons: ['Answer'], text: 'Needs you' },
    'Ready to review': { set: {}, buttons: ['Send back', 'Approve'], text: 'Ready to review' },
    'Run failed': { set: { thread: { status: 'done', outcome: 'failed', failure_reason: 'The list was missing.' }, jobs: [failed] }, buttons: ['Send back'], text: 'Run failed' },
    merged: { set: { thread: { completed_at: at }, jobs: [result({ pull_request: { number: 3, url: 'https://github.com/example/site/pull/3', review: { state: 'merged', by: 'maya', at } } })] }, buttons: ['Comment'], text: 'Done' },
    Done: { set: { thread: { completed_at: at } }, buttons: ['Comment'], text: 'Done' },
  };
  for (const [name, { set, buttons, text }] of Object.entries(states)) test(`each state keeps its decision beside its result: ${name}`, async ({ page }) => {
    await openReview(page, { ...set, criteria: three });
    await expect(facts(page).locator('.ticket-state')).toContainText(text);
    if (name === 'merged') await expect(review(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
    const edge = (await box(side(page))).x;
    for (const label of buttons) {
      const button = review(page).getByRole('button', { name: label, exact: true });
      await expect(button).toHaveCount(1);
      const place = await box(button);
      expect(place.x + place.width).toBeLessThan(edge);
    }
    await expectNothingBroken(page, '.thread-result');
  });

  test('a reader sees the same places without controls', async ({ page }) => {
    await openReview(page, { ...long, readOnly: true });
    expect(await columns(page)).toBe(2);
    await expect(criteriaList(page).getByRole('checkbox').first()).toBeDisabled();
    await expect(side(page).getByRole('button', { name: /Add|Remove|Edit/ })).toHaveCount(0);
    await expect(side(page).getByRole('link', { name: /Plan 1/ })).toBeVisible();
    await expectNothingBroken(page, '.thread-result');
  });

  test('menus are not cut off by the side', async ({ page }) => {
    const full = awkwardReview();
    await openReview(page, { ...full, thread: { ...full.thread, position: 1 }, operator: true });
    await expect(review(page).getByText('Looks good on my phone.')).toBeVisible();
    const whole = async (menu: ReturnType<typeof side>) => {
      await expect(menu).toBeVisible();
      expect(await menu.evaluate(node => node.matches(':popover-open'))).toBe(true);
      const place = await box(menu);
      expect(place.x).toBeGreaterThanOrEqual(0);
      expect(place.x + place.width).toBeLessThanOrEqual(1180);
      expect(place.y + place.height).toBeLessThanOrEqual(820);
      // Nothing cuts a corner off: the menu itself is what lies at each of them.
      expect(await menu.evaluate(node => {
        const { left, right, top, bottom } = node.getBoundingClientRect();
        return [[left + 12, top + 12], [right - 12, top + 12], [left + 12, bottom - 12], [right - 12, bottom - 12]].every(([x, y]) => node.contains(document.elementFromPoint(x, y)));
      })).toBe(true);
    };
    const assignee = facts(page).locator('#thread-assignee');
    await assignee.click();
    await whole(page.locator('.assignee-menu'));
    await page.keyboard.press('Escape');
    await expect(assignee).toBeFocused();
    await facts(page).locator('[data-mark=priority]').click();
    await whole(page.locator('.card-popover'));
    await page.keyboard.press('Escape');
    await facts(page).locator('.mark-label').first().click();
    await whole(page.locator('.card-popover'));
    await page.keyboard.press('Escape');
    await expect(page.locator('.request-peek')).toBeVisible();
  });

  test('forms fit in the side', async ({ page }) => {
    await openReview(page, { ...long, thread: { due_date: '2027-01-02' } });
    const mark = facts(page).locator('.ticket-properties > svg');
    await expect(mark).toBeVisible();
    expect((await box(mark)).x, 'the due day has its mark on the line of marks').toBe((await box(facts(page).locator('.ticket-state > svg'))).x);
    await facts(page).locator('[data-ticket-dates]').click();
    await expect(side(page).getByLabel('Due date')).toBeVisible();
    await expectNothingBroken(page, '.thread-result');
    await facts(page).getByRole('button', { name: 'Add ticket fields' }).click();
    await facts(page).getByRole('button', { name: 'Goal', exact: true }).click();
    await expect(side(page).locator('.thread-goal')).toBeInViewport();
    await expectNothingBroken(page, '.thread-result');
    await side(page).getByRole('button', { name: 'Add asset' }).click();
    const search = side(page).getByRole('searchbox', { name: 'Find asset' });
    await expect(search).toBeFocused();
    await expect(search).toBeInViewport();
    expect(await side(page).evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(0);
  });

  test('criteria move inside the narrow side', async ({ page }) => {
    const mock = await openReview(page, long);
    const places: object[] = [];
    await page.route(`**/ui/api/v1/threads/${requestID}/criteria/*/position`, route => {
      const place = route.request().postDataJSON();
      places.push(place);
      const id = route.request().url().split('/').at(-2);
      const rows = mock.criteria!.filter(row => row.id !== id);
      const moved = { ...mock.criteria!.find(row => row.id === id)!, revision: 2 };
      rows.splice(rows.findIndex(row => row.id === (place.below ?? place.above)) + (place.below ? 1 : 0), 0, moved);
      mock.criteria = rows;
      return route.fulfill({ json: moved });
    });
    const first = criteriaList(page).getByRole('button', { name: 'Edit Greet by name' });
    await first.press('Alt+ArrowDown');
    await expect(criteriaList(page).getByRole('checkbox').nth(1)).toHaveAccessibleName('Greet by name');
    await expect(first).toBeFocused();
    const from = await box(first);
    const to = await box(criteriaList(page).getByRole('button', { name: 'Edit Keep the links' }));
    await page.mouse.move(from.x + 20, from.y + from.height / 2);
    await page.mouse.down();
    await page.mouse.move(to.x + 20, to.y + to.height - 2, { steps: 6 });
    await page.mouse.up();
    await expect(criteriaList(page).getByRole('checkbox').nth(2)).toHaveAccessibleName('Greet by name');
    expect(places).toEqual([{ below: 'b' }, { below: 'c' }]);
  });

  test('a live update keeps the words and the place', async ({ page }) => {
    const events = await mockEvents(page);
    const mock = await openReview(page, { ...awkwardReview() });
    const edit = criteriaList(page).getByRole('button', { name: 'Edit Check supplier 12' });
    await edit.click();
    const field = criteriaList(page).getByRole('textbox', { name: 'Criterion' });
    await field.fill('Half a sentence');
    const before = await side(page).evaluate(node => node.scrollTop);
    mock.assets = [...mock.assets!, asset(500, 'changed')];
    mock.criteria = mock.criteria!.map(row => row.id === 'criterion-3' ? { ...row, checked: false, revision: 2 } : row);
    await events.send([requestID]);
    await expect(criteriaList(page).getByText('9 of 30')).toHaveCount(1);
    await expect(field).toHaveValue('Half a sentence');
    await expect(field).toBeFocused();
    await expect(field).toBeInViewport();
    expect(await side(page).evaluate(node => node.scrollTop)).toBe(before);
  });

  test('words and focus stay when the columns change', async ({ page }) => {
    await openReview(page, long);
    for (const [target, words] of [['comment', 'Half a comment'], ['criterion', 'Half a criterion']]) {
      await page.setViewportSize({ width: 1180, height: 820 });
      if (target === 'criterion') await criteriaList(page).getByRole('button', { name: 'Add criterion' }).click();
      const field = target === 'comment' ? comment(page) : criteriaList(page).getByRole('textbox', { name: 'Criterion' });
      await field.fill(words);
      for (const [width, height, count] of [[820, 1180, 1], [1180, 820, 2], [390, 844, 1], [1180, 820, 2]]) {
        await page.setViewportSize({ width, height });
        await expect.poll(() => columns(page)).toBe(count);
        await expect(field).toHaveValue(words);
        await expect(field).toBeFocused();
      }
    }
  });

  test('work that starts keeps the focus on the assignee', async ({ page }) => {
    const events = await mockEvents(page);
    const mock = await openReview(page, { thread: { status: 'todo', task: 'Say hello' }, jobs: [], criteria: three });
    const assignee = page.locator('#thread-assignee');
    await assignee.focus();
    mock.thread = { ...mock.thread, status: 'in_progress' };
    mock.jobs = [runningJob()];
    await events.send([requestID]);
    await expect(facts(page).locator('.ticket-state')).toContainText('Working');
    await expect(assignee).toBeFocused();
  });

  test('the decision stays in sight over the left column only', async ({ page }) => {
    await page.setViewportSize({ width: 1180, height: 620 });
    await openReview(page, awkwardReview());
    const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
    await expect(approve).toBeAttached();
    await review(page).locator('.decision-block:has(.ticket-choice)').evaluate(node => node.scrollIntoView({ block: 'start' }));
    await expect(approve).toBeInViewport();
    const row = await box(review(page).locator('.ticket-choice'));
    expect(row.x + row.width).toBeLessThan((await box(side(page))).x);
  });

  test('back from a link restores the place', async ({ page }) => {
    await openReview(page, long);
    await fullPage(page);
    const link = review(page).locator('.ticket-discussion').getByRole('link', { name: 'Bob Lee' }).nth(20);
    await link.scrollIntoViewIfNeeded();
    const before = (await box(link)).y;
    await link.click();
    await expect(review(page)).toHaveCount(0);
    await page.goBack();
    await expect(link).toBeFocused();
    expect(Math.abs((await box(link)).y - before)).toBeLessThan(4);
    await expect(criteriaList(page)).toBeInViewport();
  });

  for (const width of [700, 1180]) test(`print shows the whole side at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await openReview(page, awkwardReview());
    await page.emulateMedia({ media: 'print', reducedMotion: 'reduce' });
    const sheet = page.locator('.request-peek');
    await expect(sheet).toHaveCSS('animation-name', 'none');
    await expect(sheet).toHaveCSS('position', 'static');
    await expect(side(page).getByRole('checkbox')).toHaveCount(30);
    await expect(page.locator('.peek-actions')).toBeHidden();
    expect(await sheet.evaluate(node => node.scrollHeight <= node.clientHeight + 1)).toBe(true);
    await fullPage(page);
    if (width === 1180) {
      await expect(side(page)).toHaveCSS('position', 'static');
      expect(await side(page).evaluate(node => node.scrollHeight <= node.clientHeight + 1)).toBe(true);
    }
    await expect(side(page).getByRole('checkbox')).toHaveCount(30);
  });
});

for (const [width, height] of [[820, 1180], [1180, 820]]) test(`Tab goes through the ticket in one order at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await openReview(page, long);
  await expect(review(page).getByText('Remark 1', { exact: true })).toBeVisible();
  await title(page).focus();
  const seen: string[] = [];
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press('Tab');
    const part = await page.evaluate(() => ['ticket-story', 'ticket-facts', 'success-criteria', 'ticket-asset-lists', 'comment-composer'].find(name => document.activeElement?.closest('.' + name)));
    if (part && seen.at(-1) !== part) seen.push(part);
    if (part === 'comment-composer') break;
  }
  // One order for both layouts. In one column the text comes before the facts here, although it stands below them.
  expect(seen).toEqual(['ticket-story', 'ticket-facts', 'success-criteria', 'ticket-asset-lists', 'comment-composer']);
});

for (const width of [820, 1440]) test(`Move to Todo stays in the ticket bar at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  await openReview(page, { thread: { status: 'todo', state: 'working', started_at: at, owner: 'alice', owner_mine: true, task: 'Say hello' }, jobs: [] });
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await page.locator('.ticket-header').getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByText('Move to Todo', { exact: true })).toBeInViewport();
    await page.keyboard.press('Escape');
  }
});

for (const place of ['pop-up', 'page']) test(`a message stays in the window on older Safari in the ${place}`, async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 600 });
  await openReview(page, { ...long, thread: { status: 'todo', state: 'working', started_at: at, owner: 'alice', owner_mine: true, task: 'Say hello' }, jobs: [] });
  await expect(review(page).getByText(/^Remark /).first()).toBeVisible();
  if (place === 'page') await fullPage(page);
  expect(await oldContainers(page)).toBe(1);
  await page.locator('.ticket-header').getByRole('button', { name: 'More actions' }).click();
  await page.getByText('Move to Todo', { exact: true }).click();
  const toast = page.locator('.action-toast');
  for (const end of [false, true]) {
    if (end) await scroller(page);
    await expect(toast).toBeInViewport({ ratio: 1 });
    expect(await toast.evaluate(node => window.innerHeight - node.getBoundingClientRect().bottom), 'the message stays at the foot of the window').toBeLessThan(40);
  }
});

test.describe('touch', () => {
  test.use({ viewport: { width: 1180, height: 820 }, hasTouch: true });
  test('the editor stays above the keyboard', async ({ page }) => {
    await openReview(page, long);
    await criteriaList(page).getByRole('button', { name: 'Add criterion' }).tap();
    const editor = criteriaList(page).getByRole('textbox', { name: 'Criterion' });
    await editor.fill('Keep typing');
    await page.setViewportSize({ width: 1180, height: 360 });
    await expect(editor).toBeInViewport({ ratio: 1 });
    await expect(editor).toBeFocused();
  });

  test('a long press moves a criterion inside the side', async ({ page }) => {
    const mock = await openReview(page, long);
    await page.route(`**/ui/api/v1/threads/${requestID}/criteria/b/position`, route => {
      const [a, b, c] = mock.criteria!;
      mock.criteria = [b, a, c];
      return route.fulfill({ json: b });
    });
    const middle = criteriaList(page).getByRole('button', { name: 'Edit Works on a phone' });
    await middle.dispatchEvent('pointerdown', { pointerType: 'touch', button: 0, bubbles: true, isPrimary: true });
    const up = criteriaList(page).getByRole('button', { name: 'Move up' });
    await expect(up).toBeVisible();
    const buttons = criteriaList(page).locator('[data-line=b] button');
    for (const button of await buttons.all()) expect((await box(button)).height).toBeGreaterThanOrEqual(44);
    await expectNothingBroken(page, '.thread-result');
    await middle.dispatchEvent('pointerup', { pointerType: 'touch', bubbles: true });
    await up.tap();
    await expect(criteriaList(page).getByRole('checkbox').first()).toHaveAccessibleName('Works on a phone');
  });
});
