import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page, type Route } from './fixture.js';
import { mockEvents } from './tickets-mock.js';
import { openReview, requestID, result, review } from './review-mock.js';
import { expectNothingBroken } from './awkward-samples.js';

// Keep stands in the decision row at the bottom of the ticket, as Approve does (ticket-decision.spec.ts has the row itself).
//
// | Awkward case                                        | Test                                                         |
// | --------------------------------------------------- | ------------------------------------------------------------ |
// | A long page, every width and place                  | Keep stays in sight while a long page scrolls                |
// | 40 pages, very long names, 30 criteria              | a crowded ticket shows Keep at once                          |
// | Two places to keep                                  | only the row offers Keep, the own page of the review has its own |
// | Kept with the mouse or the keyboard                 | Keep asks in the row, finishes the ticket and moves the focus |
// | A second press of Enter, a double click             | a second press keeps nothing                                 |
// | Undo; Undo when nothing was kept                    | Undo takes the pages back and the row does not offer them again |
// | Kept, but the ticket stays open                     | a ticket that stays open after Keep offers Complete          |
// | Review still loading                                | the row does not move while the review loads                 |
// | Review failed to load                               | a review that did not load says so in the row                |
// | Discarded earlier                                   | a discarded result leaves nothing to decide                  |
// | Clash with a newer page                             | a clash is said in the row and offers Combine                |
// | Combine reached its limit: mine, factory, both      | hand choices stay beside the changes                         |
// | Some pages can be kept; no page can be kept         | the row offers only what can be kept                         |
// | Kept or discarded elsewhere, question open or not   | a result settled elsewhere cannot be kept here               |
// | Refused for good, also with only comments shown     | a refusal that ends the review stays in the row              |
// | Refused for good while a code change waits          | a refusal stands above Approve                               |
// | Refused for good, then the ticket is finished       | a refusal leaves the row when the ticket is finished         |
// | An answer about a combine arrives late              | a late combine answer closes the question                    |
// | The request fails                                   | a failed Keep is said in the row and can be tried again      |
// | A new run starts or finishes while the question is open | a newer run closes the question                          |
// | A late answer of the older result                   | a late answer about the older result changes nothing         |
// | Follow-up that failed or changed nothing            | an earlier result stays in sight after a run without changes |
// | That earlier result is slow, fails to load or is settled | an earlier result that is not read yet keeps the row    |
// | Several results                                     | the row keeps the newest result                              |
// | A change to code and a change to notes              | notes are decided before an earlier change to code           |
// | Running agent, reader, no changes, finished, question | nothing is pinned when nothing is to keep                  |
// | Only comments are shown                             | Review changes brings the changes back                       |
// | Send back, with and without a draft                 | Send back is in the row and not beside the empty field       |
// | Low window; keyboard of a phone                     | on a low window the row is the last line                     |
// | Text at 200%, 320px                                 | the row fits larger text and a very narrow page              |
// | 11 pages to keep, or a clash, on a phone            | the button words stay on one line                            |
// | A problem disappears, or the new read fails        | the pages changed: ask again only after a fresh read        |
// | Finished then reopened, or a clash settled elsewhere | the old question and clash stay gone                       |
// | Tab behind the row; screen reader words             | the row is usable by keyboard and named                      |
const at = '2026-12-21T11:00:00Z';
const reply = Array.from({ length: 8 }, (_, i) => `Paragraph ${i + 1}. ` + 'I wrote down what to plant and when, and kept your own list. '.repeat(3)).join('\n\n');
const text = (lines: number) => Array.from({ length: lines }, (_, i) => `${i + 1}. Sow the beans in week ${i + 1}, two finger deep and a hand apart, and water them in the evening.`).join('\n');
type PageChange = { path: string; title: string; status: string; problem?: string; regions: object[] };
const changed = (name: string, lines = 3, fields: Partial<PageChange> = {}): PageChange => ({ path: `pages/${name.toLowerCase().replaceAll(' ', '-')}.md`, title: name, status: 'added',
  regions: [{ before_start: 0, before_end: 0, after_start: 1, after_end: lines, before: '', after: text(lines) }], ...fields });
const note = (fields: object = {}) => result({ reply, specification: { repository: 'garden', task: 'Plan the beans' }, pull_request: undefined, changes: [{ path: 'pages/beans.md', added: 40, deleted: 0 }],
  verification: { checks: [], limitations: ['Factory did not run checks because this is a notebook.'] }, folder_result: { project: 'garden', branch: 'factory/run-1' }, ...fields });
const code = (id: string, fields: object = {}) => result({ id, reply: 'Changed the greeting.', ...fields });
const said = (job_id: string, body: string) => ({ id: 'said-' + job_id, kind: 'result', body, job_id, author: 'codex', author_name: 'Codex', author_kind: 'agent', created_at: at });
const remark = { id: 'remark', kind: 'comment', body: 'Remember the slugs', author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at };
const criteria = (count: number, open = 1) => Array.from({ length: count }, (_, i) => ({ id: 'c' + i, text: 'Name week ' + (i + 1), revision: 1, checked: i >= open }));
const refusal = (code: string, message: string, pages?: string[]) => ({ status: 409, json: { error: { code, message, ...(pages && { pages }) } } });

type Notes = { pages: PageChange[]; kept: boolean; gone: boolean; stays: boolean; calls: string[]; refuse: Record<string, object>; load?: object; hold?: Promise<void>; combine?: string; mock?: Awaited<ReturnType<typeof openReview>> };
// openNotes opens a ticket whose agent changed notes. Keep finishes the ticket, as the server does.
async function openNotes(page: Page, options: Parameters<typeof openReview>[1] = {}, fields: Partial<Notes> = {}) {
  const notes: Notes = { pages: [changed('Beans', 40)], kept: false, gone: false, stays: false, calls: [], refuse: {}, ...fields };
  await page.route('**/ui/api/v1/folder/notebooks**', async (route: Route) => {
    const parts = new URL(route.request().url()).pathname.split('/folder/notebooks')[1].split('/').filter(Boolean);
    if (!parts.length) return route.fulfill({ json: { notebooks: [{ name: 'garden', title: 'Garden' }] } });
    if (parts[1] !== 'results') return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not here.' } } });
    const action = parts[3] ?? 'read';
    notes.calls.push(parts[2] + ' ' + action);
    if (action === 'read') {
      await notes.hold;
      if (notes.load) return route.fulfill(notes.load);
      if (notes.gone) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'This result is no longer saved.' } } });
      return route.fulfill({ json: { kept: notes.kept, pages: notes.pages, truncated: false, combine_job: notes.combine } });
    }
    await notes.hold;
    if (notes.refuse[action]) return route.fulfill(notes.refuse[action]);
    if (action === 'keep' || action === 'choose' && route.request().postDataJSON().choice !== 'mine') {
      notes.kept = true;
      if (!notes.stays) notes.mock!.thread = { ...notes.mock!.thread, completed_at: at };
    }
    if (action === 'restore-before') { notes.kept = false; notes.mock!.thread = { ...notes.mock!.thread, completed_at: undefined }; }
    if (action === 'discard') notes.gone = true;
    return route.fulfill({ json: { done: true } });
  });
  notes.mock = await openReview(page, { criteria: criteria(3), jobs: [note()], entries: [remark, said('run-1', reply)], ...options });
  await page.locator('.request-peek').evaluate(node => Promise.all(node.getAnimations().map(animation => animation.finished)));
  return { ...notes, notes, mock: notes.mock };
}
const row = (page: Page) => review(page).locator('.ticket-choice');
const inRow = (page: Page, name: string) => row(page).getByRole('button', { name, exact: true });
const keep = (page: Page) => inRow(page, 'Keep these changes');
const link = (page: Page) => row(page).getByRole('link', { name: 'Review changes', exact: true });
const question = (page: Page) => row(page).getByRole('group');
const changes = (page: Page) => review(page).getByRole('region', { name: 'Review', exact: true });
const outcome = (page: Page) => review(page).locator('.ticket-state');
const toast = (page: Page) => page.locator('.action-toast');
const kept = 'Kept. These changes are now in your notes.';
const box = async (target: ReturnType<Page['locator']>) => (await target.boundingBox())!;
const fullPage = async (page: Page) => {
  await page.evaluate(id => { location.hash = '#request/' + id + '/page'; }, requestID);
  await expect(page.locator('.ticket-page')).toBeVisible();
  await expect(keep(page)).toBeEnabled();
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

for (const [width, height] of sizes) test(`Keep stays in sight while a long page scrolls at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await openNotes(page);
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    await expect(changes(page).getByText('in week 40,')).toBeAttached();
    for (const part of [0, .5, 1]) {
      await scrollTo(page, part);
      for (const target of [link(page), inRow(page, 'Send back'), keep(page)]) expect(await inSight(page, target), `${place} ${part}`).toBe(true);
    }
    await expect(row(page)).toContainText('Success criteria 2 of 3');
    await expect(keep(page)).toHaveText('Keep');
    expect((await box(row(page))).height).toBeLessThan(width === 390 ? 125 : 66);
    await scrollTo(page, 0);
    await press(page, link(page));
    await expect(changes(page)).toBeFocused();
    await expect(changes(page).getByText('in week 1,')).toBeInViewport({ ratio: 1 });
    await expectNothingBroken(page, '.thread-result');
  }
});

for (const [width, height] of sizes) test(`a crowded ticket shows Keep at once at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  const pages = Array.from({ length: 40 }, (_, i) => changed('Beans ' + (i + 1), 2, { title: i % 2 ? 'Beans' + 'andpeas'.repeat(20) + i : 'What to sow in week ' + (i + 1) + ' when the last frost comes late this year' }));
  await openNotes(page, { criteria: criteria(30, 12), thread: { title: 'Plan the beans '.repeat(12) } }, { pages });
  for (const place of ['pop-up', 'page']) {
    if (place === 'page') await fullPage(page);
    for (const target of [link(page), inRow(page, 'Send back'), keep(page)]) await expect.poll(() => inSight(page, target), place).toBe(true);
    await expect(row(page)).toContainText('Success criteria 18 of 30');
    await expectNothingBroken(page, '.thread-result');
  }
});

test('only the row offers Keep, the own page of the review has its own', async ({ page }) => {
  await openNotes(page);
  await expect(keep(page)).toBeVisible();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(1);
  // The rarer choices stay beside the changes.
  await expect(changes(page).getByRole('button', { name: 'Discard these changes', exact: true })).toBeVisible();
  await expect(row(page).getByRole('button', { name: /Discard/ })).toHaveCount(0);
  await changes(page).getByRole('button', { name: 'Discard these changes', exact: true }).click();
  await expect(changes(page).getByText("Discard these changes? This can't be undone.")).toBeVisible();
  await expect(question(page)).toHaveCount(0);
  await expect(changes(page).getByRole('button', { name: 'Yes, discard these changes', exact: true })).toBeFocused();
  await changes(page).getByRole('button', { name: 'Yes, discard these changes', exact: true }).click();
  await expect(row(page)).toHaveCount(0);
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#notebook/garden/result/run-1'; });
  await expect(page.locator('.review-screen')).toBeVisible();
});

test('the review on its own page keeps its button', async ({ page }) => {
  const { notes } = await openNotes(page);
  await page.evaluate(() => { location.hash = '#notebook/garden/result/run-1'; });
  const own = page.locator('.review-screen');
  await own.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await own.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
  await expect.poll(() => notes.calls).toContain('run-1 keep');
});

for (const keyboard of [false, true]) for (const width of [390, 1440]) test(`Keep asks in the row, finishes the ticket and moves the focus: ${keyboard ? 'keyboard' : 'mouse'} at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const { notes } = await openNotes(page);
  await scrollTo(page, .3);
  const use = async (name: string) => {
    if (!keyboard) return press(page, inRow(page, name));
    await inRow(page, name).focus();
    await page.keyboard.press('Enter');
  };
  await use('Keep these changes');
  await expect(question(page)).toBeFocused();
  await expect(question(page)).toHaveAccessibleName('Keep these changes in your notes. You can restore the version before this from History.');
  await expect(question(page)).toBeInViewport({ ratio: 1 });
  await expect(inRow(page, 'Send back')).toHaveCount(0);
  await expect(keep(page)).toHaveCount(0);
  await use('Cancel');
  await expect(keep(page)).toBeFocused();
  expect(notes.calls).not.toContain('run-1 keep');
  await use('Keep these changes');
  await use('Yes, keep these changes');
  await expect(outcome(page)).toHaveText('Done');
  await expect(row(page)).toHaveCount(0);
  // The words take the focus, so they are read, and Undo is the next stop.
  await expect(toast(page).getByText(kept)).toBeFocused();
  await expect(toast(page).getByRole('button', { name: 'Undo', exact: true })).toBeVisible();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  expect(notes.calls.filter(call => call === 'run-1 keep')).toHaveLength(1);
});

test('a second press keeps nothing', async ({ page }) => {
  const { notes } = await openNotes(page);
  const at = await box(keep(page));
  await page.mouse.dblclick(at.x + at.width / 2, at.y + at.height / 2);
  await expect(question(page)).toBeVisible();
  await inRow(page, 'Cancel').click();
  await keep(page).focus();
  await page.keyboard.press('Enter');
  await expect(question(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(question(page)).toBeVisible();
  expect(notes.calls).not.toContain('run-1 keep');
  const yes = await box(inRow(page, 'Yes, keep these changes'));
  await page.mouse.dblclick(yes.x + yes.width / 2, yes.y + yes.height / 2);
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls.filter(call => call === 'run-1 keep')).toHaveLength(1);
});

test('Undo takes the pages back and the row does not offer them again', async ({ page }) => {
  await openNotes(page);
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(outcome(page)).toHaveText('Ready to review');
  await expect(changes(page).getByText('The pages show the versions from before this was kept.')).toBeVisible();
  await expect(row(page)).toHaveCount(0);
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
});

test('Undo of nothing: the pages were restored by someone else', async ({ page }) => {
  const { notes } = await openNotes(page);
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  notes.refuse['restore-before'] = refusal('result_not_kept', 'These changes are not in your notes, so there is nothing to restore.');
  await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(toast(page)).toContainText('there is nothing to restore');
});

test('a ticket that stays open after Keep offers Complete', async ({ page }) => {
  await openNotes(page, {}, { stays: true });
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(toast(page)).toContainText(kept);
  await expect(toast(page).locator('[data-outcome]')).toBeFocused();
  await expect(inRow(page, 'Complete')).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByRole('button', { name: 'Complete', exact: true })).toHaveCount(1);
  await expect(keep(page)).toHaveCount(0);
  await expect(inRow(page, 'Send back')).toBeVisible();
  // The words stay after the message goes, also when the ticket is opened again.
  await page.reload();
  await expect(row(page).getByText('These changes are in your notes.')).toBeInViewport({ ratio: 1 });
  await expect(changes(page).getByText('These changes are in your notes.')).toHaveCount(0);
});

test('the row does not move while the review loads', async ({ page }) => {
  let go = () => {};
  await openNotes(page, {}, { hold: new Promise<void>(done => { go = done; }) });
  await expect(keep(page)).toBeDisabled();
  await expect(link(page)).toHaveCount(0);
  const before = await box(keep(page));
  go();
  await expect(keep(page)).toBeEnabled();
  await expect(link(page)).toBeVisible();
  expect(await box(keep(page))).toEqual(before);
});

test('a review that did not load says so in the row', async ({ page }) => {
  const { notes } = await openNotes(page, {}, { load: { status: 502, json: { error: { code: 'bad_gateway', message: 'x' } } } });
  await expect(row(page).getByText("Factory couldn't load this review. Try again.")).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByText("Factory couldn't load this review.")).toHaveCount(1);
  await expect(keep(page)).toHaveCount(0);
  await expect(inRow(page, 'Send back')).toBeVisible();
  notes.load = undefined;
  await inRow(page, 'Try again').click();
  await expect(keep(page)).toBeEnabled();
  await expect(row(page).locator('[data-message]')).toHaveCount(0);
});

test('a discarded result leaves nothing to decide', async ({ page }) => {
  await openNotes(page, {}, { gone: true });
  await expect(changes(page).getByText('This result is no longer saved. It may have been discarded.')).toBeVisible();
  await expect(row(page)).toHaveCount(0);
});

test('a clash is said in the row and offers Combine', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { notes } = await openNotes(page, {}, { refuse: { keep: refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md']) } });
  await press(page, keep(page));
  await press(page, inRow(page, 'Yes, keep these changes'));
  const clash = row(page).locator('[data-message="error"]');
  await expect(clash).toContainText('Your pages changed while Factory was working');
  await expect(clash).toBeFocused();
  await expect(clash).toBeInViewport({ ratio: 1 });
  await expect(clash.getByRole('link', { name: 'History for Beans' })).toBeVisible();
  await expect(review(page).getByText('Your pages changed while')).toHaveCount(1);
  await expect(keep(page)).toHaveCount(0);
  await page.route('**/ui/api/v1/jobs/combine-1', route => route.fulfill({ json: { id: 'combine-1', status: 'running', created_at: at, updated_at: at } }));
  await page.route('**/results/run-1/combine', route => { notes.calls.push('combine'); return route.fulfill({ status: 202, json: { job: { id: 'combine-1', status: 'queued', created_at: at, updated_at: at } } }); });
  await press(page, inRow(page, 'Combine the changes'));
  await expect(question(page)).toContainText('Nothing is kept until you say so.');
  await press(page, inRow(page, 'Yes, combine the changes'));
  await expect(changes(page).getByText("Combining your changes with Factory's…")).toBeInViewport();
  await expect(row(page)).toHaveCount(0);
  expect(notes.calls.filter(call => call === 'combine')).toHaveLength(1);
});

for (const [choice, name, yes, left] of [
  ['mine', 'Keep mine', 'Yes, keep mine', 'Ready to review'],
  ['factory', "Use Factory's", "Yes, use Factory's", 'Done'],
  ['both', 'Keep both', 'Yes, keep both', 'Done'],
] as const) test(`hand choices stay beside the changes: ${choice}`, async ({ page }) => {
  const { notes } = await openNotes(page, {}, { refuse: { keep: refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md']), combine: refusal('combine_limit', 'Twice.') } });
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await inRow(page, 'Combine the changes').click();
  await inRow(page, 'Yes, combine the changes').click();
  await expect(changes(page).getByRole('region')).toBeFocused();
  for (const name of ['Keep mine', "Use Factory's", 'Keep both']) {
    await expect(changes(page).getByRole('button', { name, exact: true })).toBeVisible();
    await expect(inRow(page, name)).toHaveCount(0);
  }
  await expect(inRow(page, 'Send back')).toBeVisible();
  await expect(row(page).locator('[data-action]')).toHaveCount(0);
  await expect(review(page).getByText('Factory has tried to combine these twice.')).toHaveCount(1);
  await changes(page).getByRole('button', { name, exact: true }).click();
  await expect(changes(page).getByRole('button', { name: yes, exact: true })).toBeFocused();
  await expect(question(page)).toHaveCount(0);
  const request = page.waitForRequest('**/results/run-1/choose');
  await changes(page).getByRole('button', { name: yes, exact: true }).click();
  expect((await request).postDataJSON()).toEqual({ choice });
  await expect(outcome(page)).toHaveText(left);
  await expect(row(page)).toHaveCount(0);
  await expect(toast(page)).toContainText({ mine: "Kept your pages. Factory's changes are not in your notes.", factory: 'Kept', both: 'Kept' }[choice]);
  await expect(toast(page).getByRole('button', { name: 'Undo', exact: true })).toHaveCount(choice === 'mine' ? 0 : 1);
  expect(notes.calls.filter(call => call === 'run-1 choose')).toHaveLength(1);
  if (choice !== 'mine') return;
  // The server leaves the ticket open and still has the result, but refuses to keep it from now on.
  notes.refuse = { keep: refusal('result_handled', 'You kept your own pages, so this result is done.') };
  await page.reload();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(row(page).getByText('You kept your own pages, so this result is done.')).toBeFocused();
  await expect(outcome(page)).toHaveText('Ready to review');
});

const problem = "This page can't be kept because it has a link outside the notebook. Discard these changes, then ask again.";
test('the row offers only what can be kept', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { notes } = await openNotes(page, {}, { pages: [changed('Beans'), changed('Peas'), changed('Links', 1, { problem })] });
  await expect(keep(page)).toHaveCount(0);
  await expect(inRow(page, 'Keep 2 pages that can be kept')).toHaveText('Keep 2 pages');
  await press(page, inRow(page, 'Keep 2 pages that can be kept'));
  await expect(question(page)).toContainText("Links can't be kept, so it is left out and not changed.");
  const request = page.waitForRequest('**/results/run-1/keep');
  await press(page, inRow(page, 'Yes, keep the 2 pages'));
  expect((await request).postDataJSON()).toEqual({ skip_pages_with_problems: true, expected_paths: ['pages/beans.md', 'pages/peas.md'] });
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-1 keep');
});

for (const fails of [false, true]) test(`the pages changed before Keep${fails ? ' and the new read fails' : ''}`, async ({ page }) => {
  const message = 'The changes are different now. Review them again.';
  const { notes } = await openNotes(page, {}, { pages: [changed('Beans', 1, { problem }), changed('Peas')], refuse: { keep: refusal('result_paths_changed', message) } });
  await inRow(page, 'Keep 1 page that can be kept').click();
  await expect(question(page)).toContainText("Beans can't be kept");
  notes.pages = [changed('Beans'), changed('Peas')];
  if (fails) notes.load = { status: 503, json: {} };
  await inRow(page, 'Yes, keep the 1 page').click();
  await expect(question(page)).toHaveCount(0);
  if (fails) {
    await expect(inRow(page, 'Try again')).toBeVisible();
    notes.load = undefined;
    await inRow(page, 'Try again').click();
  }
  await expect(keep(page)).toBeEnabled();
  await expect(row(page)).toContainText(message);
  await keep(page).click();
  await expect(question(page)).not.toContainText('left out');
  expect(notes.calls.filter(call => call.endsWith(' keep'))).toHaveLength(1);
});

test('when no page can be kept the row has only Send back', async ({ page }) => {
  await openNotes(page, {}, { pages: [changed('Links', 1, { problem })] });
  await expect(changes(page).getByText("so this result can't be kept")).toBeAttached();
  await expect(row(page).getByRole('button')).toHaveText(['Send back']);
  await expect(link(page)).toBeVisible();
});

for (const settled of ['kept', 'discarded'] as const) for (const asked of [false, true]) test(`a result settled elsewhere cannot be kept here: ${settled}${asked ? ', question open' : ''}`, async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await keep(page).click();
  if (!asked) await inRow(page, 'Cancel').click();
  if (settled === 'kept') { notes.kept = true; notes.stays = true; } else notes.gone = true;
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z' };
  await events.send([requestID]);
  await expect(question(page)).toHaveCount(0);
  await expect(keep(page)).toHaveCount(0);
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  if (settled === 'kept') await expect(row(page).getByText('These changes are in your notes.')).toBeVisible();
  else await expect(changes(page).getByText('It may have been discarded.')).toBeVisible();
  expect(await page.evaluate(() => document.activeElement !== document.body)).toBe(true);
  expect(notes.calls).not.toContain('run-1 keep');
});

test('reopening the ticket does not reopen the question', async ({ page }) => {
  const events = await mockEvents(page);
  const { mock } = await openNotes(page);
  await keep(page).click();
  await expect(question(page)).toBeVisible();
  mock.thread = { ...mock.thread, completed_at: at };
  await events.send([requestID]);
  await expect(row(page)).toHaveCount(0);
  mock.thread = { ...mock.thread, completed_at: undefined };
  await events.send([requestID]);
  await expect(outcome(page)).toHaveText('Ready to review');
  await expect(question(page)).toHaveCount(0);
  await expect(keep(page)).toBeVisible();
});

test('a clash settled elsewhere leaves only the kept outcome', async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page, {}, { refuse: { keep: refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md']) } });
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  const clash = page.getByText('Your pages changed while Factory was working');
  await expect(clash).toBeVisible();
  notes.kept = true;
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z' };
  await events.send([requestID]);
  await expect(row(page).getByText('These changes are in your notes.')).toBeVisible();
  await expect(clash).toHaveCount(0);
});

test('a ticket finished elsewhere closes the question', async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await keep(page).click();
  notes.kept = true;
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', completed_at: at };
  await events.send([requestID]);
  await expect(row(page)).toHaveCount(0);
  await expect(outcome(page)).toBeFocused();
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await expect(changes(page).getByText('These changes are in your notes.')).toBeAttached();
});

const ends: [string, string, object?][] = [
  ['result_superseded', 'A newer result took the place of this one.'],
  ['result_restored', 'These changes were taken back.'],
  ['result_handled', 'You kept your own pages, so this result is done.'],
  ['not_found', 'This result is no longer saved. It may have been discarded.', { status: 404, json: { error: { code: 'not_found', message: 'Not saved.' } } }],
];
for (const [code, words, answer] of ends) for (const shown of ['All', 'Comments']) test(`a refusal that ends the review stays in the row: ${code} with ${shown}`, async ({ page }) => {
  await openNotes(page, {}, { refuse: { keep: answer ?? refusal(code, words) } });
  await review(page).getByRole('button', { name: shown, exact: true }).click();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(row(page).getByText(words)).toBeFocused();
  await expect(row(page).getByText(words)).toBeInViewport({ ratio: 1 });
  await expect(review(page).getByText(words)).toHaveCount(1);
  await expect(review(page).getByRole('button', { name: shown, exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  await expect(row(page).getByRole('button')).toHaveText(['Send back']);
  await expect(link(page)).toHaveCount(code === 'not_found' ? 0 : 1);
});

test('a refusal because someone else kept it stays in the row of the finished ticket', async ({ page }) => {
  const words = 'These changes are already in your notes.';
  const { notes, mock } = await openNotes(page, {}, { refuse: { keep: refusal('result_kept', words) } });
  await review(page).getByRole('button', { name: 'Comments', exact: true }).click();
  await keep(page).click();
  notes.kept = true;
  mock.thread = { ...mock.thread, completed_at: at };
  await inRow(page, 'Yes, keep these changes').click();
  await expect(outcome(page)).toHaveText('Done');
  await expect(row(page).getByText(words)).toBeFocused();
  await expect(row(page).getByRole('button')).toHaveCount(0);
});

test('a refusal leaves the row when the ticket is finished', async ({ page }) => {
  const events = await mockEvents(page);
  const { mock } = await openNotes(page, {}, { refuse: { keep: refusal('result_superseded', 'A newer result took the place of this one.') } });
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(row(page).locator('[data-message="error"]')).toBeFocused();
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', completed_at: at };
  await events.send([requestID]);
  await expect(outcome(page)).toHaveText('Done');
  await expect(row(page)).toHaveCount(0);
  await expect(changes(page).getByText('A newer result took the place of this one.')).toBeAttached();
});

test('a refusal stands above Approve', async ({ page }) => {
  const { mock } = await openNotes(page, { jobs: [code('run-1'), note({ id: 'run-2' })], entries: [remark, said('run-1', 'Changed the greeting.'), said('run-2', reply)] },
    { refuse: { keep: refusal('result_superseded', 'A newer result took the place of this one.') } });
  await review(page).getByRole('button', { name: 'Comments', exact: true }).click();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(row(page).getByText('A newer result took the place of this one.')).toBeFocused();
  await row(page).getByRole('button', { name: 'Approve earlier result', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
  await expect(row(page)).toHaveCount(0);
});

test('a refused Combine is said while only comments are shown', async ({ page }) => {
  await openNotes(page, {}, { refuse: { keep: refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md']), combine: refusal('combine_limit', 'Twice.') } });
  await review(page).getByRole('button', { name: 'Comments', exact: true }).click();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await inRow(page, 'Combine the changes').click();
  await inRow(page, 'Yes, combine the changes').click();
  await expect(row(page).getByText('Factory has tried to combine these twice.')).toBeFocused();
  await link(page).click();
  await expect(changes(page).getByRole('button', { name: 'Keep mine', exact: true })).toBeVisible();
});

for (const status of ['running', 'failed'] as const) test(`a late combine answer closes the question: ${status}`, async ({ page }) => {
  let go = () => {};
  const held = new Promise<void>(done => { go = done; });
  await page.route('**/ui/api/v1/jobs/combine-1', async route => { await held; await route.fulfill({ json: { id: 'combine-1', status, created_at: at, updated_at: at } }); });
  const { notes } = await openNotes(page, {}, { combine: 'combine-1' });
  await keep(page).click();
  await expect(question(page)).toBeFocused();
  go();
  await expect(question(page)).toHaveCount(0);
  await expect(page.locator('[data-action="keep"]')).toHaveCount(0);
  if (status === 'running') await expect(row(page)).toHaveCount(0);
  else await expect(changes(page).getByRole('button', { name: 'Keep mine', exact: true })).toBeVisible();
  expect(await page.evaluate(() => document.activeElement !== document.body)).toBe(true);
  expect(notes.calls).not.toContain('run-1 keep');
});

test('a failed Keep is said in the row and can be tried again', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { notes } = await openNotes(page, {}, { refuse: { keep: { status: 503, json: { error: { code: 'unavailable', message: 'The computer with your notes is not connected.' } } } } });
  await press(page, keep(page));
  await press(page, inRow(page, 'Yes, keep these changes'));
  const error = row(page).locator('[data-message="error"]');
  await expect(error).toHaveText('The computer with your notes is not connected.');
  await expect(error).toBeFocused();
  await expect(review(page).locator('[data-message="error"]')).toHaveCount(1);
  notes.refuse = {};
  await press(page, keep(page));
  await press(page, inRow(page, 'Yes, keep these changes'));
  await expect(outcome(page)).toHaveText('Done');
});

for (const status of ['running', 'succeeded'] as const) test(`a newer run closes the question: ${status}`, async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await keep(page).click();
  await expect(question(page)).toBeVisible();
  notes.pages = [changed('Peas')];
  mock.jobs = [...mock.jobs, note({ id: 'run-2', status, reply: 'Wrote about peas.', ...(status === 'running' && { reply: undefined, changes: undefined }) })];
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z', ...(status === 'running' && { status: 'in_progress' }) };
  await events.send([requestID]);
  await expect(question(page)).toHaveCount(0);
  if (status === 'running') return expect(row(page)).toHaveCount(0);
  await expect(changes(page).filter({ hasText: 'Peas' })).toHaveCount(1);
  await expect(keep(page)).toBeEnabled();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-2 keep');
  expect(notes.calls).not.toContain('run-1 keep');
});

test('a late answer about the older result changes nothing', async ({ page }) => {
  const events = await mockEvents(page);
  const { notes, mock } = await openNotes(page);
  await keep(page).click();
  let go = () => {};
  await page.route('**/results/run-1/keep', async route => { await new Promise<void>(done => { go = done; }); await route.fulfill(refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md'])); });
  await inRow(page, 'Yes, keep these changes').click();
  mock.jobs = [...mock.jobs, note({ id: 'run-2', reply: 'Wrote about peas.' })];
  mock.thread = { ...mock.thread, updated_at: '2026-12-21T12:00:00Z' };
  await events.send([requestID]);
  await expect(keep(page)).toBeEnabled();
  const answer = page.waitForResponse('**/results/run-1/keep');
  go();
  await answer;
  await expect(keep(page)).toBeEnabled();
  await expect(row(page).locator('[data-message]')).toHaveCount(0);
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-2 keep');
});

for (const [name, last, thread] of [
  ['failed', { id: 'run-2', status: 'failed', changes: undefined, reply: 'I had to stop.' }, { outcome: 'failed', failure_reason: 'The agent stopped.' }],
  ['only an answer', { id: 'run-2', changes: undefined, reply: 'Yes, that is right.' }, {}],
] as const) test(`an earlier result stays in sight after a run without changes: ${name}`, async ({ page }) => {
  const { notes } = await openNotes(page, { thread, jobs: [note(), note(last)], entries: [remark, said('run-1', reply), said('run-2', last.reply)] });
  await expect(keep(page)).toBeInViewport({ ratio: 1 });
  await expect(changes(page)).toHaveCount(1);
  await link(page).click();
  await expect(changes(page)).toBeFocused();
  await expect(changes(page)).toBeInViewport();
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls).toContain('run-1 keep');
});

for (const [name, last, thread] of [
  ['a failed run', { id: 'run-3', status: 'failed', changes: undefined, reply: 'I had to stop.' }, { outcome: 'failed', failure_reason: 'The agent stopped.' }],
  ['only an answer', { id: 'run-3', changes: undefined, reply: 'Yes, that is right.' }, {}],
] as const) for (const change of [false, true]) test(`an earlier result that is not read yet keeps the row: ${name}${change ? ' and a change to code' : ''}`, async ({ page }) => {
  let go = () => {};
  const jobs = [...(change ? [code('run-1')] : []), note({ id: 'run-2' }), note(last)];
  const { notes } = await openNotes(page, { thread, jobs, entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply), said('run-3', last.reply)] },
    { load: { status: 502, json: { error: { code: 'bad_gateway', message: 'x' } } }, hold: new Promise<void>(done => { go = done; }) });
  const approve = review(page).getByRole('button', { name: /^Approve/ });
  await expect(keep(page)).toBeDisabled();
  await expect(approve).toHaveCount(0);
  go();
  await expect(row(page).getByText("Factory couldn't load this review. Try again.")).toBeInViewport({ ratio: 1 });
  await expect(inRow(page, 'Try again')).toBeEnabled();
  await expect(approve).toHaveCount(0);
  notes.load = undefined;
  await inRow(page, 'Try again').click();
  await expect(keep(page)).toBeEnabled();
  await expect(approve).toHaveCount(0);
});

for (const settled of ['kept', 'gone'] as const) for (const change of [false, true]) test(`an earlier result that is settled gives the row away: ${settled}${change ? ', a change to code waits' : ''}`, async ({ page }) => {
  const jobs = [...(change ? [code('run-1')] : []), note({ id: 'run-2' }), note({ id: 'run-3', changes: undefined, reply: 'Yes.' })];
  await openNotes(page, { jobs, entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply), said('run-3', 'Yes.')] }, { [settled]: true });
  await expect(keep(page)).toHaveCount(0);
  if (change) await expect(row(page).getByRole('button', { name: 'Approve earlier result', exact: true })).toBeEnabled();
  else await expect(row(page)).toHaveCount(0);
});

test('the row keeps the newest result', async ({ page }) => {
  const { notes } = await openNotes(page, { jobs: [note(), note({ id: 'run-2', reply: 'Second.' }), note({ id: 'run-3', reply: 'Third.' })], entries: [said('run-1', reply), said('run-2', 'Second.'), said('run-3', 'Third.')] });
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(outcome(page)).toHaveText('Done');
  expect(notes.calls.filter(call => call.endsWith(' keep'))).toEqual(['run-3 keep']);
});

test('notes are decided before an earlier change to code', async ({ page }) => {
  const { mock } = await openNotes(page, { jobs: [code('run-1'), note({ id: 'run-2' })], entries: [said('run-1', 'Changed the greeting.'), said('run-2', reply)] }, { stays: true });
  await expect(keep(page)).toBeVisible();
  await expect(review(page).getByRole('button', { name: /^Approve/ })).toHaveCount(0);
  await expect(row(page).locator('.check-mark')).toHaveCount(0);
  await keep(page).click();
  await inRow(page, 'Yes, keep these changes').click();
  await expect(keep(page)).toHaveCount(0);
  await row(page).getByRole('button', { name: 'Approve earlier result', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
});

test('a later change to code is approved, not the notes before it', async ({ page }) => {
  await openNotes(page, { jobs: [note(), code('run-2')], entries: [said('run-1', reply), said('run-2', 'Changed the greeting.')] });
  await expect(inRow(page, 'Approve')).toBeVisible();
  await expect(keep(page)).toHaveCount(0);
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
  await expect(keep(page)).toBeEnabled();
  await keep(page).click();
  await expect(question(page)).toBeFocused();
  await inRow(page, 'Cancel').click();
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
  await keep(page).click();
  await expect(question(page)).toBeInViewport({ ratio: 1 });
  await expect(inRow(page, 'Yes, keep these changes')).toBeInViewport({ ratio: 1 });
});

for (const [name, width, size] of [['text at 200%', 390, '32px'], ['320px', 320, '16px']] as const) test(`the row fits larger text and a very narrow page: ${name}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openNotes(page, { criteria: criteria(30, 12) }, { pages: [changed('Beans'), changed('Peas'), changed('Links', 1, { problem })] });
  await page.evaluate(size => { document.documentElement.style.fontSize = size; }, size);
  for (const target of [link(page), inRow(page, 'Send back'), inRow(page, 'Keep 2 pages that can be kept')]) expect(await inSight(page, target)).toBe(true);
  await press(page, inRow(page, 'Keep 2 pages that can be kept'));
  await expect(inRow(page, 'Yes, keep the 2 pages')).toBeInViewport({ ratio: 1 });
  await expect(inRow(page, 'Cancel')).toBeInViewport({ ratio: 1 });
  expect(await row(page).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

for (const [name, width, size] of [['390px', 390, '16px'], ['320px', 320, '16px'], ['200%', 390, '32px'], ['200% at 320px', 320, '32px'], ['1440px', 1440, '16px']] as const) for (const step of ['pages', 'clash']) test(`the button words stay on one line: ${step} at ${name}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const eleven = Array.from({ length: 11 }, (_, i) => changed('Beans ' + (i + 1)));
  await openNotes(page, { criteria: criteria(30, 12) }, step === 'pages' ? { pages: [...eleven, changed('Links', 1, { problem })] } : { refuse: { keep: refusal('notebook_changes_clash', 'Changed.', ['pages/beans.md']) } });
  await page.evaluate(size => { document.documentElement.style.fontSize = size; }, size);
  if (step === 'clash') { await keep(page).click(); await inRow(page, 'Yes, keep these changes').click(); }
  const button = inRow(page, step === 'clash' ? 'Combine the changes' : 'Keep 11 pages that can be kept');
  await expect(button).toHaveText(step === 'clash' ? 'Combine' : 'Keep 11 pages');
  if (step === 'clash') expect(await row(page).locator('.review-confirm p').evaluate(node => node.scrollHeight <= node.clientHeight)).toBe(true);
  for (const target of [button, inRow(page, 'Send back')]) {
    expect(await target.evaluate(node => { const words = document.createRange(); words.selectNodeContents(node); return new Set([...words.getClientRects()].map(line => Math.round(line.top))).size; })).toBe(1);
    expect(await inSight(page, target)).toBe(true);
  }
  expect(await row(page).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

test('the row is usable by keyboard and named', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openNotes(page, {}, { pages: [changed('Beans', 12)] });
  await expect(review(page).getByRole('region', { name: 'Decision', exact: true })).toBeVisible();
  const discard = changes(page).getByRole('button', { name: 'Discard these changes', exact: true });
  await changes(page).focus();
  for (let i = 0; i < 12 && !await discard.evaluate(node => node === document.activeElement); i++) await page.keyboard.press('Tab');
  await expect(discard).toBeFocused();
  await expect.poll(() => inSight(page, discard)).toBe(true);
  await link(page).focus();
  await page.keyboard.press('Tab');
  await expect(inRow(page, 'Send back')).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(keep(page)).toBeFocused();
  for (const ask of [false, true]) {
    if (ask) await page.keyboard.press('Enter');
    expect((await new AxeBuilder({ page }).include('.ticket-choice').withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  }
});
