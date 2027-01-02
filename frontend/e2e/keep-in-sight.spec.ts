import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page, type Route } from './fixture.js';
import { mockEvents } from './tickets-mock.js';
import { openReview, requestID, result, review } from './review-mock.js';
import { expectNothingBroken } from './awkward-samples.js';
import { noteChange, noteReview, receipt, type NoteChange } from './note-result.js';

// Confirm stands in the decision row at the bottom of the ticket, as Approve does (ticket-decision.spec.ts has the row itself).
//
// | Awkward case                                             | Test                                                                |
// | -------------------------------------------------------- | ------------------------------------------------------------------- |
// | A long page, every width and place                       | Confirm stays in sight while a long page scrolls                    |
// | 40 notes, very long names, 30 criteria                   | a crowded ticket shows Confirm at once                              |
// | Two places to confirm                                    | only the row offers Confirm; the own page of the review has its own |
// | Confirmed with the mouse or the keyboard                 | Confirm saves in the row, finishes the ticket and moves the focus   |
// | A second press of Enter, a double click                  | a double press saves only once                                      |
// | Saved, but the ticket stays open                         | a ticket that stays open after Confirm offers Complete              |
// | Review still loading                                     | the row does not move while the review loads                        |
// | Review failed to load                                    | a review that did not load says so in the row                       |
// | Result no longer saved                                   | a result that is gone leaves nothing to decide                      |
// | A note changed before Confirm                            | a note that changed is marked and nothing is saved                  |
// | Decided elsewhere, before or during Confirm              | a result settled elsewhere cannot be confirmed here                 |
// | Gone at Confirm, also with only comments shown           | a refusal that ends the review stays in the row                     |
// | Gone at Confirm while a code change waits                | a refusal stands above Approve                                      |
// | Gone at Confirm, then the ticket is finished             | a refusal leaves the row when the ticket is finished                |
// | The request fails                                        | a failed Confirm is said in the row and can be tried again          |
// | A new run starts or finishes                             | a newer run takes the row                                           |
// | A late answer of the older result                        | a late answer about the older result changes nothing                |
// | Follow-up that failed or changed nothing                 | an earlier result stays in sight after a run without changes        |
// | That earlier result is slow, fails to load or is settled | an earlier result that is not read yet keeps the row                |
// | Several results                                          | the row keeps the newest result                                     |
// | A change to code and a change to notes                   | notes are decided before an earlier change to code                  |
// | Running agent, reader, no changes, finished, question    | nothing is pinned when nothing is to keep                           |
// | Only comments are shown                                  | Review changes brings the changes back                              |
// | Send back, with and without a draft                      | Send back is in the row and not beside the empty field              |
// | Low window; keyboard of a phone                          | on a low window the row is the last line                            |
// | Text at 200%, 320px                                      | the row fits larger text and a very narrow page                     |
// | Tab behind the row; screen reader words                  | the row is usable by keyboard and named                             |
const at = '2026-12-21T11:00:00Z';
const reply = Array.from({ length: 8 }, (_, i) => `Paragraph ${i + 1}. ` + 'I wrote down what to plant and when, and kept your own list. '.repeat(3)).join('\n\n');
const text = (lines: number) => Array.from({ length: lines }, (_, i) => `${i + 1}. Sow the beans in week ${i + 1}, two finger deep and a hand apart, and water them in the evening.`).join('\n');
const changed = (name: string, lines = 3) => noteChange(name, null, text(lines));
const note = (fields: object = {}) => result({ reply, specification: { repository: 'garden', task: 'Plan the beans' }, pull_request: undefined, changes: [{ path: 'pages/beans.md', added: 40, deleted: 0 }],
  verification: { checks: [], limitations: ['Factory did not run checks because this is a notebook.'] }, folder_result: { project: 'garden', branch: 'factory/run-1' }, ...fields });
const code = (id: string, fields: object = {}) => result({ id, reply: 'Changed the greeting.', ...fields });
const said = (job_id: string, body: string) => ({ id: 'said-' + job_id, kind: 'result', body, job_id, author: 'codex', author_name: 'Codex', author_kind: 'agent', created_at: at });
const remark = { id: 'remark', kind: 'comment', body: 'Remember the slugs', author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at };
const criteria = (count: number, open = 1) => Array.from({ length: count }, (_, i) => ({ id: 'c' + i, text: 'Name week ' + (i + 1), revision: 1, checked: i >= open }));
const missing = { status: 404, json: { error: { code: 'not_found', message: 'Not here.' } } };

type Notes = { pages: NoteChange[]; decided?: ReturnType<typeof receipt>; gone: boolean; stays: boolean; calls: string[]; refuse?: object; load?: object; hold?: Promise<void>; mock?: Awaited<ReturnType<typeof openReview>> };
// openNotes opens a ticket whose agent changed notes. Confirm finishes the ticket, as the server does.
async function openNotes(page: Page, options: Parameters<typeof openReview>[1] = {}, fields: Partial<Notes> = {}) {
  const notes: Notes = { pages: [changed('Beans', 40)], gone: false, stays: false, calls: [], ...fields };
  await page.route('**/ui/api/v1/folder/notebooks**', async (route: Route) => {
    const parts = new URL(route.request().url()).pathname.split('/folder/notebooks')[1].split('/').filter(Boolean);
    if (!parts.length) return route.fulfill({ json: { notebooks: [{ name: 'garden', title: 'Garden' }] } });
    if (parts[1] !== 'results') return route.fulfill(missing);
    const action = parts[3] ?? 'read';
    notes.calls.push(parts[2] + ' ' + action);
    await notes.hold;
    if (action === 'read') {
      if (notes.load) return route.fulfill(notes.load);
      if (notes.gone) return route.fulfill(missing);
      return route.fulfill({ json: noteReview(notes.pages, { kept: !!notes.decided?.kept, result: notes.decided }) });
    }
    if (notes.refuse) return route.fulfill(notes.refuse);
    notes.decided = receipt(route);
    if (!notes.stays) notes.mock!.thread = { ...notes.mock!.thread, completed_at: at };
    return route.fulfill({ json: notes.decided });
  });
  notes.mock = await openReview(page, { criteria: criteria(3), jobs: [note()], entries: [remark, said('run-1', reply)], ...options });
  await page.locator('.request-peek').evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
  return { ...notes, notes, mock: notes.mock };
}
const row = (page: Page) => review(page).locator('.ticket-choice');
const inRow = (page: Page, name: string) => row(page).getByRole('button', { name, exact: true });
const confirm = (page: Page) => inRow(page, 'Confirm');
const loading = (page: Page) => inRow(page, 'Approve these changes');
const drop = (page: Page) => changes(page).getByRole('button', { name: 'Drop', exact: true });
const link = (page: Page) => row(page).getByRole('link', { name: 'Review changes', exact: true });
const changes = (page: Page) => review(page).getByRole('region', { name: 'Review', exact: true });
const outcome = (page: Page) => review(page).locator('.ticket-state');
const saved = (page: Page) => changes(page).getByText('Notes saved', { exact: true });
const box = async (target: ReturnType<Page['locator']>) => (await target.boundingBox())!;
const fullPage = async (page: Page) => {
  await page.evaluate(id => { location.hash = '#request/' + id + '/page'; }, requestID);
  await expect(page.locator('.ticket-page')).toBeVisible();
  await expect(confirm(page)).toBeEnabled();
};
const scrollTo = (page: Page, part: number) => page.evaluate(part => {
  const area = document.querySelector('.request-peek') ?? document.scrollingElement!;
  area.scrollTop = (area.scrollHeight - area.clientHeight) * part;
}, part);
// inSight says that a control is whole, in the window, and what a press at its middle reaches.
const inSight = (page: Page, target: ReturnType<Page['locator']>) => target.evaluate(node => {
  const box = node.getBoundingClientRect();
  const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
  return box.top >= 0 && box.bottom <= innerHeight && !!hit && node.contains(hit);
});
// press uses the mouse where the control stands, as a click() of the test would first scroll to it.
const press = async (page: Page, target: ReturnType<Page['locator']>) => {
  await expect(target).toBeEnabled();
  expect(await inSight(page, target)).toBe(true);
  const at = await box(target);
  await page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
};
const sizes = [[390, 844], [820, 1180], [1180, 820], [1440, 900]] as const;

for (const [width, height] of sizes) test(`Confirm stays in sight while a long page scrolls at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await openNotes(page);
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await expect(changes(page).getByText('in week 40,')).toBeAttached();
    for (const part of [0, .5, 1]) {
      await scrollTo(page, part);
      for (const target of [link(page), inRow(page, 'Send back'), confirm(page)]) expect(await inSight(page, target), `${place} ${part}`).toBe(true);
    }
    await expect(row(page)).toContainText('Success criteria 2 of 3');
    expect((await box(row(page))).height).toBeLessThan(width === 390 ? 125 : 66);
    await scrollTo(page, 0);
    await press(page, link(page));
    await expect(changes(page)).toBeFocused();
    await expect(changes(page).getByText('in week 1,')).toBeInViewport({ ratio: 1 });
    await expectNothingBroken(page, '.thread-result');
  }
});

for (const [width, height] of sizes) test(`a crowded ticket shows Confirm at once at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  const pages = Array.from({ length: 40 }, (_, i) => changed(i % 2 ? 'Beans' + 'andpeas'.repeat(20) + i : 'What to sow in week ' + (i + 1) + ' when the last frost comes late this year', 2));
  await openNotes(page, { criteria: criteria(30, 12), thread: { title: 'Plan the beans '.repeat(12) } }, { pages });
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    for (const target of [link(page), inRow(page, 'Send back'), confirm(page)]) await expect.poll(() => inSight(page, target), place).toBe(true);
    await expect(row(page)).toContainText('Success criteria 18 of 30');
    await expectNothingBroken(page, '.thread-result');
  }
});

test('only the row offers Confirm', async ({ page }) => {
  await openNotes(page);
  await expect(confirm(page)).toBeVisible();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(1);
  // The choice for each note stays beside its changes.
  await expect(row(page).getByRole('button', { name: /^(Keep|Drop)$/ })).toHaveCount(0);
  await drop(page).click();
  await confirm(page).click();
  await expect(row(page)).toHaveCount(0);
  await expect(changes(page).getByText('Discarded. These changes are not in your notes.')).toBeFocused();
});

test('the review on its own page keeps its button', async ({ page }) => {
  const { notes } = await openNotes(page);
  await page.evaluate(() => { location.hash = '#notebook/garden/result/run-1'; });
  const own = page.locator('.review-screen');
  await own.getByRole('button', { name: 'Confirm', exact: true }).click();
  await expect.poll(() => notes.calls).toContain('run-1 decide');
});

for (const keyboard of [false, true]) for (const width of [390, 1440]) test(`Confirm saves in the row, finishes the ticket and moves the focus: ${keyboard ? 'keyboard' : 'mouse'} at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const { notes } = await openNotes(page);
  await scrollTo(page, .3);
  const use = async (name: string) => {
    if (!keyboard) return press(page, inRow(page, name));
    await inRow(page, name).focus();
    await page.keyboard.press('Enter');
  };
  await use('Confirm');
  await expect(outcome(page)).toHaveText('Done');
  await expect(row(page)).toHaveCount(0);
  await expect(saved(page)).toBeFocused();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  expect(notes.calls.filter(call => call === 'run-1 decide')).toHaveLength(1);
});

for (const keyboard of [false, true]) test(`a double press saves only once: ${keyboard ? 'keyboard' : 'mouse'}`, async ({ page }) => {
  const { notes } = await openNotes(page);
  if (keyboard) {
    await confirm(page).focus();
    await page.keyboard.press('Enter');
    await page.keyboard.press('Enter');
  } else await confirm(page).dblclick();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls.filter(call => call === 'run-1 decide')).toHaveLength(1);
});

test('a ticket that stays open after Confirm offers Complete', async ({ page }) => {
  await openNotes(page, {}, { stays: true });
  await confirm(page).click();
  await expect(saved(page)).toBeFocused();
  await expect(inRow(page, 'Complete')).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByRole('button', { name: 'Complete', exact: true })).toHaveCount(1);
  await expect(confirm(page)).toHaveCount(0);
  await expect(inRow(page, 'Send back')).toBeVisible();
  await page.reload();
  await expect(saved(page)).toBeAttached();
  await expect(inRow(page, 'Complete')).toBeInViewport({ ratio: 1 });
});

test('the row does not move while the review loads', async ({ page }) => {
  let go = () => {};
  await openNotes(page, {}, { hold: new Promise<void>(done => { go = done; }) });
  await expect(loading(page)).toBeDisabled();
  await expect(link(page)).toHaveCount(0);
  const place = async (button: ReturnType<Page['locator']>) => { const { x, y, width, height } = await box(button); return [x + width, y, height]; };
  const before = await place(loading(page));
  go();
  await expect(confirm(page)).toBeEnabled();
  await expect(link(page)).toBeVisible();
  expect(await place(confirm(page))).toEqual(before);
});

test('a review that did not load says so in the row', async ({ page }) => {
  const { notes } = await openNotes(page, {}, { load: { status: 502, json: { error: { code: 'bad_gateway', message: 'x' } } } });
  await expect(row(page).getByText("Factory couldn't load this review. Try again.")).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByText("Factory couldn't load this review.")).toHaveCount(1);
  await expect(confirm(page)).toHaveCount(0);
  await expect(inRow(page, 'Send back')).toBeVisible();
  notes.load = undefined;
  await inRow(page, 'Try again').click();
  await expect(confirm(page)).toBeEnabled();
  await expect(row(page).locator('[data-message]')).toHaveCount(0);
});

test('a result that is gone leaves nothing to decide', async ({ page }) => {
  await openNotes(page, {}, { gone: true });
  await expect(changes(page).getByText('This result is no longer saved. It may have been discarded.')).toBeVisible();
  await expect(row(page)).toHaveCount(0);
});

test('a note that changed is marked and nothing is saved', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { notes } = await openNotes(page, {}, { pages: [changed('Beans'), changed('Peas')], refuse: { status: 409, json: { error: { code: 'notes_changed', message: 'Changed.' }, notes: ['Peas'] } } });
  notes.pages = [changed('Beans'), { ...changed('Peas', 5), seen: 'newer' }];
  await press(page, confirm(page));
  const peas = changes(page).getByRole('listitem').filter({ has: page.getByRole('heading', { name: 'Peas', exact: true }) });
  await expect(peas).toBeFocused();
  await expect(peas).toBeInViewport();
  await expect(confirm(page)).toBeDisabled();
  await expect(outcome(page)).toHaveText('Ready to review');
  notes.refuse = undefined;
  await peas.getByRole('button', { name: 'Keep', exact: true }).click();
  await press(page, confirm(page));
  await expect(outcome(page)).toHaveText('Done');
});

for (const settled of ['kept', 'discarded', 'gone'] as const) test(`a result settled elsewhere cannot be confirmed here: ${settled}`, async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await confirm(page).focus();
  if (settled === 'gone') notes.gone = true;
  else notes.decided = { kept: settled === 'kept', decisions: [{ id: 'Beans', seen: 'seen-Beans', pick: settled === 'kept' ? 'keep' : 'drop' }] };
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z' };
  await events.send([requestID]);
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await expect(changes(page).getByText({ kept: 'Notes saved', discarded: 'Discarded. These changes are not in your notes.', gone: 'This review is no longer available.' }[settled])).toBeVisible();
  expect(await page.evaluate(() => document.activeElement !== document.body)).toBe(true);
  expect(notes.calls).not.toContain('run-1 decide');
});

test('a ticket finished elsewhere takes the row away', async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await confirm(page).focus();
  notes.decided = { kept: true, decisions: [{ id: 'Beans', seen: 'seen-Beans', pick: 'keep' }] };
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', completed_at: at };
  await events.send([requestID]);
  await expect(row(page)).toHaveCount(0);
  await expect(outcome(page)).toBeFocused();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await expect(saved(page)).toBeAttached();
});

const goneWords = 'This review is no longer available.';
for (const shown of ['All', 'Comments']) test(`a refusal that ends the review stays in the row with ${shown}`, async ({ page }) => {
  await openNotes(page, {}, { refuse: missing });
  await review(page).getByRole('button', { name: shown, exact: true }).click();
  await confirm(page).click();
  await expect(row(page).getByText(goneWords)).toBeFocused();
  await expect(row(page).getByText(goneWords)).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByText(goneWords)).toHaveCount(1);
  await expect(review(page).getByRole('button', { name: shown, exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await expect(row(page).getByRole('button')).toHaveText(['Send back']);
});

test('a result that someone else decided shows that decision', async ({ page }) => {
  const decided = { kept: true, decisions: [{ id: 'Beans', seen: 'seen-Beans', pick: 'keep' }] };
  const { notes, mock } = await openNotes(page, {}, { refuse: { status: 409, json: { error: { code: 'result_decided', message: 'Decided.' }, result: decided } } });
  notes.decided = decided;
  mock.thread = { ...mock.thread, completed_at: at };
  await confirm(page).click();
  await expect(outcome(page)).toHaveText('Done');
  await expect(saved(page)).toBeFocused();
  await expect(row(page)).toHaveCount(0);
});

test('a refusal leaves the row when the ticket is finished', async ({ page }) => {
  const events = await mockEvents(page);
  const { mock, notes } = await openNotes(page, {}, { refuse: missing });
  await confirm(page).click();
  await expect(row(page).locator('[data-message="error"]')).toBeFocused();
  notes.gone = true;
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', completed_at: at };
  await events.send([requestID]);
  await expect(outcome(page)).toHaveText('Done');
  await expect(row(page)).toHaveCount(0);
  await expect(changes(page).getByText(goneWords)).toBeAttached();
});

test('a refusal stands above Approve', async ({ page }) => {
  const { mock } = await openNotes(page, { jobs: [code('run-1'), note({ id: 'run-2' })], entries: [remark, said('run-1', 'Changed the greeting.'), said('run-2', reply)] }, { refuse: missing });
  await review(page).getByRole('button', { name: 'Comments', exact: true }).click();
  await confirm(page).click();
  await expect(row(page).getByText(goneWords)).toBeFocused();
  await row(page).getByRole('button', { name: 'Approve earlier result', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
  await expect(row(page)).toHaveCount(0);
});

test('a failed Confirm is said in the row and can be tried again', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { notes } = await openNotes(page, {}, { refuse: { status: 503, json: { error: { code: 'unavailable', message: 'The notes cannot be reached.' } } } });
  await press(page, confirm(page));
  const error = row(page).locator('[data-message="error"]');
  await expect(error).toHaveText('The notes cannot be reached.');
  await expect(error).toBeFocused();
  await expect(review(page).locator('[data-message="error"]')).toHaveCount(1);
  notes.refuse = undefined;
  await press(page, confirm(page));
  await expect(outcome(page)).toHaveText('Done');
});

for (const status of ['running', 'succeeded'] as const) test(`a newer run takes the row: ${status}`, async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await expect(confirm(page)).toBeEnabled();
  notes.pages = [changed('Peas')];
  mock.jobs = [...mock.jobs, note({ id: 'run-2', status, reply: 'Wrote about peas.', ...(status === 'running' && { reply: undefined, changes: undefined }) })];
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', ...(status === 'running' && { status: 'in_progress' }) };
  await events.send([requestID]);
  if (status === 'running') return expect(row(page)).toHaveCount(0);
  await expect(changes(page).filter({ hasText: 'Peas' })).toHaveCount(1);
  await expect(confirm(page)).toBeEnabled();
  await confirm(page).click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-2 decide');
  expect(notes.calls).not.toContain('run-1 decide');
});

test('a late answer about the older result changes nothing', async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  let go = () => {};
  await page.route('**/results/run-1/decide', async route => { await new Promise<void>(done => { go = done; }); await route.fulfill(missing); });
  const started = page.waitForRequest('**/results/run-1/decide');
  await confirm(page).click();
  await started;
  mock.jobs = [...mock.jobs, note({ id: 'run-2', reply: 'Wrote about peas.' })];
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z' };
  await events.send([requestID]);
  await expect(confirm(page)).toBeEnabled();
  const answer = page.waitForResponse('**/results/run-1/decide');
  go();
  await answer;
  await expect(confirm(page)).toBeEnabled();
  await expect(row(page).locator('[data-message]')).toHaveCount(0);
  await confirm(page).click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-2 decide');
});

for (const [name, last, thread] of [
  ['failed', { id: 'run-2', status: 'failed', changes: undefined, reply: 'I had to stop.' }, { outcome: 'failed', failure_reason: 'The agent stopped.' }],
  ['only an answer', { id: 'run-2', changes: undefined, reply: 'Yes, that is right.' }, {}],
] as const) test(`an earlier result stays in sight after a run without changes: ${name}`, async ({ page }) => {
  const { notes } = await openNotes(page, { thread, jobs: [note(), note(last)], entries: [remark, said('run-1', reply), said('run-2', last.reply)] });
  await expect(confirm(page)).toBeInViewport({ ratio: 1 });
  await expect(changes(page)).toHaveCount(1);
  await link(page).click();
  await expect(changes(page)).toBeFocused();
  await expect(changes(page)).toBeInViewport();
  await confirm(page).click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-1 decide');
});

for (const [name, last, thread] of [
  ['a failed run', { id: 'run-3', status: 'failed', changes: undefined, reply: 'I had to stop.' }, { outcome: 'failed', failure_reason: 'The agent stopped.' }],
  ['only an answer', { id: 'run-3', changes: undefined, reply: 'Yes, that is right.' }, {}],
] as const) for (const change of [false, true]) test(`an earlier result that is not read yet keeps the row: ${name}${change ? ' and a change to code' : ''}`, async ({ page }) => {
  let go = () => {};
  const jobs = [...(change ? [code('run-1')] : []), note({ id: 'run-2' }), note(last)];
  const { notes } = await openNotes(page, { thread, jobs, entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply), said('run-3', last.reply)] },
    { load: { status: 502, json: { error: { code: 'bad_gateway', message: 'x' } } }, hold: new Promise<void>(done => { go = done; }) });
  const approve = review(page).getByRole('button', { name: /^Approve earlier result/ });
  await expect(loading(page)).toBeDisabled();
  await expect(approve).toHaveCount(0);
  go();
  await expect(row(page).getByText("Factory couldn't load this review. Try again.")).toBeInViewport({ ratio: 1 });
  await expect(inRow(page, 'Try again')).toBeEnabled();
  await expect(approve).toHaveCount(0);
  notes.load = undefined;
  await inRow(page, 'Try again').click();
  await expect(confirm(page)).toBeEnabled();
  await expect(approve).toHaveCount(0);
});

for (const settled of ['kept', 'gone'] as const) for (const change of [false, true]) test(`an earlier result that is settled is not offered again: ${settled}${change ? ', a change to code waits' : ''}`, async ({ page }) => {
  const jobs = [...(change ? [code('run-1')] : []), note({ id: 'run-2' }), note({ id: 'run-3', changes: undefined, reply: 'Yes.' })];
  await openNotes(page, { jobs, entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply), said('run-3', 'Yes.')] }, settled === 'gone' ? { gone: true } : { decided: { kept: true, decisions: [{ id: 'Beans', seen: 'seen-Beans', pick: 'keep' }] } });
  await expect(loading(page)).toHaveCount(0);
  await expect(confirm(page)).toHaveCount(0);
  if (change) await expect(row(page).getByRole('button', { name: 'Approve earlier result', exact: true })).toBeEnabled();
  else if (settled === 'gone') await expect(row(page)).toHaveCount(0);
  else await expect(inRow(page, 'Complete')).toBeEnabled();
});

test('the row keeps the newest result', async ({ page }) => {
  const { notes } = await openNotes(page, { jobs: [note(), note({ id: 'run-2', reply: 'Second.' }), note({ id: 'run-3', reply: 'Third.' })], entries: [said('run-1', reply), said('run-2', 'Second.'), said('run-3', 'Third.')] });
  await confirm(page).click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls.filter(call => call.endsWith(' decide'))).toEqual(['run-3 decide']);
});

test('notes are decided before an earlier change to code', async ({ page }) => {
  const { mock } = await openNotes(page, { jobs: [code('run-1'), note({ id: 'run-2' })], entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply)] }, { stays: true });
  await expect(confirm(page)).toBeVisible();
  await expect(review(page).getByRole('button', { name: /^Approve earlier result/ })).toHaveCount(0);
  await expect(row(page).locator('.check-mark')).toHaveCount(0);
  await confirm(page).click();
  await expect(confirm(page)).toHaveCount(0);
  await row(page).getByRole('button', { name: 'Approve earlier result', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
});

test('a later change to code is approved, not the notes before it', async ({ page }) => {
  await openNotes(page, { jobs: [note(), code('run-2')], entries: [said('run-1', reply), said('run-2', 'Changed the greeting.')] });
  await expect(inRow(page, 'Approve')).toBeVisible();
  await expect(confirm(page)).toHaveCount(0);
});

const quiet: Record<string, Parameters<typeof openReview>[1]> = {
  'a running agent': { thread: { status: 'in_progress' }, jobs: [note(), note({ id: 'run-2', status: 'running', changes: undefined, reply: undefined })] },
  'a reader': { readOnly: true, jobs: [note({ specification: undefined })] },
  'no changes': { jobs: [note({ changes: undefined })] },
  finished: { thread: { completed_at: at } },
  'a question': { thread: { status: 'needs_answer' }, jobs: [note({ reply: undefined, awaiting_answer: { question: 'Which beans?' } })] },
};
for (const [name, set] of Object.entries(quiet)) test(`nothing is pinned when nothing is to keep: ${name}`, async ({ page }) => {
  await openNotes(page, set);
  await expect(review(page).locator('.ticket-talk')).toBeVisible();
  await expect(review(page).getByText('Remember the slugs')).toBeAttached();
  await expect(row(page)).toHaveCount(0);
});

test('Review changes brings the changes back', async ({ page }) => {
  await openNotes(page);
  await review(page).getByRole('button', { name: 'Comments', exact: true }).click();
  await expect(changes(page)).toHaveCount(0);
  await expect(confirm(page)).toBeEnabled();
  await link(page).click();
  await expect(changes(page)).toBeFocused();
  await expect(changes(page).getByText('in week 1,')).toBeInViewport({ ratio: 1 });
});

for (const [width, height] of sizes) test(`Send back is in the row and not beside the empty field at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  const { mock } = await openNotes(page);
  const form = review(page).getByRole('form', { name: 'Post to discussion' });
  await expect(form.getByRole('button', { name: 'Send back' })).toHaveCount(0);
  await expect(form.getByRole('button', { name: 'Send changes', exact: true })).toBeDisabled();
  await press(page, inRow(page, 'Send back'));
  await expect(form.getByRole('textbox')).toBeFocused();
  await form.getByRole('textbox').fill('Add the peas.');
  await expect(row(page)).toContainText('Draft');
  await inRow(page, 'Send back').click();
  await expect.poll(() => mock.bodies).toEqual(['Add the peas.']);
  await expect(row(page)).toHaveCount(0);
});

test('on a low window the row is the last line', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await openNotes(page);
  await expect(row(page)).toHaveCSS('position', 'static');
  await confirm(page).scrollIntoViewIfNeeded();
  await expect(confirm(page)).toBeInViewport({ ratio: 1 });
  expect((await box(row(page))).y).toBeGreaterThanOrEqual(await changes(page).evaluate(node => node.getBoundingClientRect().bottom));
});

for (const [name, width, size] of [['390px', 390, '16px'], ['320px', 320, '16px'], ['200%', 390, '32px'], ['200% at 320px', 320, '32px']] as const) test(`the row fits larger text and a very narrow page: ${name}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openNotes(page, { criteria: criteria(30, 12) }, { pages: [changed('Beans'), changed('Peas')] });
  await page.evaluate(size => { document.documentElement.style.fontSize = size; }, size);
  for (const target of [inRow(page, 'Send back'), confirm(page)]) {
    expect(await target.evaluate(node => { const words = document.createRange(); words.selectNodeContents(node); return new Set([...words.getClientRects()].map(line => Math.round(line.top))).size; })).toBe(1);
    expect(await inSight(page, target)).toBe(true);
  }
  expect(await inSight(page, link(page))).toBe(true);
  expect(await row(page).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

test('the row is usable by keyboard and named', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openNotes(page, {}, { pages: [changed('Beans', 12)] });
  await expect(review(page).getByRole('region', { name: 'Decision', exact: true })).toBeVisible();
  const choice = drop(page);
  await changes(page).focus();
  for (let i = 0; i < 12 && !await choice.evaluate(node => node === document.activeElement); i++) await page.keyboard.press('Tab');
  await expect(choice).toBeFocused();
  await expect.poll(() => inSight(page, choice)).toBe(true);
  await link(page).focus();
  await page.keyboard.press('Tab');
  await expect(inRow(page, 'Send back')).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(confirm(page)).toBeFocused();
  expect((await new AxeBuilder({ page }).include('.ticket-choice').withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
});
