import { test, expect, type Page } from './fixture.js';
import { openReview, requestID, result, review } from './review-mock.js';
import { mockEvents } from './tickets-mock.js';

const note = { group: 'mentioned', kind: 'page', asset_id: 'A-42', project: 'site', title: '🌱 Release plan', file: 'plan.md', type: 'decision', removable: true, at: '2026-12-28T10:00:00Z' };
const brief = { ...note, title: 'Brief', asset_id: 'A-8' };
const todo = { status: 'todo', task: 'Say hello\nWelcome new readers.' };
const mentioned = (page: Page) => review(page).getByRole('region', { name: 'Mentioned' });
const add = (page: Page) => review(page).getByRole('button', { name: 'Add asset', exact: true });
const path = `**/ui/api/v1/threads/${requestID}/assets/A-42`;

function gate() {
  let resolve = () => {};
  return { promise: new Promise<void>(done => { resolve = done; }), resolve: () => resolve() };
}

async function search(page: Page) {
  await page.route('**/ui/api/v1/assets?project=site', route => route.fulfill({ json: { assets: [note] } }));
  await add(page).press('Enter');
  const input = page.getByRole('searchbox', { name: 'Find asset' });
  await expect(input).toBeFocused();
  await input.fill('42');
  await expect(page.getByRole('option', { name: /Release plan/ })).toBeVisible();
  await input.press('Enter');
}

test('a Todo without assets can be edited entirely by keyboard, without duplicates', async ({ page }) => {
  const mock = await openReview(page, { thread: todo, jobs: [] });
  await expect(mentioned(page)).toHaveCount(0);
  const methods: string[] = [];
  await page.route(path, route => {
    expect(route.request().headers()['x-csrf-token']).toBeTruthy();
    expect(route.request().postData()).toBeNull();
    const method = route.request().method();
    methods.push(method);
    mock.assets = method === 'PUT' ? [note] : [];
    return route.fulfill(method === 'PUT' ? { json: note } : { status: 204 });
  });
  await search(page);
  const link = mentioned(page).getByRole('link');
  await expect(link).toHaveAttribute('href', '#notebook/site/plan.md');
  await expect(review(page).locator('.ticket-story + .ticket-side')).toContainText('Mentioned');
  // The link appears optimistically, before the first save enables Add again.
  await expect(add(page)).toBeEnabled();
  await add(page).press('Enter');
  await page.getByRole('searchbox').fill('release');
  await expect(page.getByRole('option')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(add(page)).toBeFocused();
  await mentioned(page).getByRole('button', { name: /Remove .*Release plan/ }).press('Enter');
  await expect(link).toHaveCount(0);
  await review(page).getByRole('button', { name: 'Undo', exact: true }).press('Enter');
  await expect(link).toHaveCount(1);
  await expect.poll(() => methods).toEqual(['PUT', 'DELETE', 'PUT']);
});

for (const failure of ['404', 'offline']) test(`failed add rolls back: ${failure}`, async ({ page }) => {
  await openReview(page, { thread: todo, jobs: [] });
  const hold = gate();
  await page.route(path, async route => {
    await hold.promise;
    return failure === '404' ? route.fulfill({ status: 404 }) : route.abort();
  });
  await search(page);
  await expect(mentioned(page).getByRole('link')).toBeVisible();
  hold.resolve();
  await expect(mentioned(page)).toHaveCount(0);
  await expect(review(page).getByText(/Could not add/)).toBeVisible();
});

test('removal survives a live read and Undo keeps the new arrival', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { assets: [note] });
  const hold = gate();
  await page.route(path, async route => {
    await hold.promise;
    const put = route.request().method() === 'PUT';
    mock.assets = [brief, ...(put ? [note] : [])];
    return route.fulfill(put ? { json: note } : { status: 204 });
  });
  await mentioned(page).getByRole('button', { name: /Remove/ }).click();
  await expect(mentioned(page)).toHaveCount(0);
  mock.assets = [brief, note];
  await events.send([requestID]);
  await expect(mentioned(page).getByText('Brief', { exact: true })).toBeVisible();
  await expect(mentioned(page).getByRole('link')).toHaveCount(1);
  hold.resolve();
  await review(page).getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(mentioned(page).getByRole('link')).toHaveCount(2);
});

test('after an add the list is the one the server has, also when the asset may no longer be opened', async ({ page }) => {
  const mock = await openReview(page, { thread: todo, jobs: [], assets: [brief] });
  const hold = gate();
  await page.route(path, async route => {
    await hold.promise;
    return route.fulfill({ json: note });
  });
  await search(page);
  await expect(mentioned(page).getByRole('link')).toHaveCount(2);
  // While the change is saved, somebody else adds an asset and this person loses the project of the note.
  mock.assets = [{ ...note, title: 'Budget', asset_id: 'A-9' }, brief];
  hold.resolve();
  await expect(mentioned(page).getByRole('link')).toHaveText([/Budget/, /Brief/]);
  await expect(mentioned(page).getByRole('button', { name: /Remove Budget/ })).toBeEnabled();
  await expect(review(page).getByText('Release plan')).toHaveCount(0);
});

test('a saved change stays when the ticket cannot be read again, until it can', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { thread: todo, jobs: [], assets: [note] });
  let broken = true;
  let refused = 0;
  await page.route(`**/ui/api/v1/threads/${requestID}`, route => {
    if (!broken) return route.fallback();
    refused++;
    return route.fulfill({ status: 500 });
  });
  await page.route(path, route => route.fulfill({ status: 204 }));
  await mentioned(page).getByRole('button', { name: /Remove/ }).click();
  await expect.poll(() => refused).toBeGreaterThan(0);
  await expect(add(page)).toHaveAttribute('aria-disabled', 'false');
  await expect(mentioned(page)).toHaveCount(0);
  await expect(review(page).getByRole('button', { name: 'Undo', exact: true })).toBeVisible();
  broken = false;
  mock.assets = [brief];
  await events.send([requestID]);
  await expect(mentioned(page).getByRole('link')).toHaveText([/Brief/]);
});

test('focus stays on the ticket when Undo goes away', async ({ page }) => {
  const mock = await openReview(page, { thread: todo, jobs: [], assets: [note] });
  await page.route(path, route => {
    mock.assets = [];
    return route.fulfill({ status: 204 });
  });
  await mentioned(page).getByRole('button', { name: /Remove/ }).press('Enter');
  const undo = review(page).getByRole('button', { name: 'Undo', exact: true });
  await expect(undo).toBeFocused();
  await expect(undo).toHaveCount(0, { timeout: 12_000 });
  await expect(add(page)).toBeFocused();
});

test('phone: new assets leave the draft and the reading position alone', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 390, height: 844 });
  const events = await mockEvents(page);
  const entries = Array.from({ length: 4 }, (_, i) => ({ id: String(i), kind: 'comment', author: 'Mira', author_kind: 'person', body: 'Read this line.\n'.repeat(20), created_at: note.at }));
  const mock = await openReview(page, { entries });
  const field = review(page).locator('textarea').first();
  await field.fill('Keep this draft');
  const top = await field.evaluate(el => el.getBoundingClientRect().top);
  mock.assets = [note];
  await events.send([requestID]);
  await expect(mentioned(page)).toBeVisible();
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Keep this draft');
  await expect.poll(() => field.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(top, 0);
  const row = review(page).locator('[data-kind=comment]').nth(1);
  const before = await row.evaluate(el => { el.scrollIntoView(); return el.getBoundingClientRect().top; });
  mock.assets = [{ ...note, asset_id: 'A-8' }, note];
  await events.send([requestID]);
  await expect(mentioned(page).getByRole('link')).toHaveCount(2);
  await expect.poll(() => row.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(before, 0);
});

for (const readOnly of [true, false]) test(readOnly ? 'readers can only open assets' : 'finished tickets show assets without edits', async ({ page }) => {
  const assets = Array.from({ length: 6 }, (_, i) => ({ ...note, title: i === 0 ? 'a'.repeat(200) : 'Plan ' + i, asset_id: `A-${10 + i}`,
    by: { name: i ? 'Mia Chan' : 'Mira Chen', kind: 'person', id: String(i) } }));
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, { readOnly, assets, thread: { completed_at: readOnly ? undefined : note.at } });
  await expect(add(page)).toHaveCount(0);
  await expect(mentioned(page).getByRole('link')).toHaveCount(5);
  await expect(mentioned(page).getByRole('img', { name: 'Mira Chen' })).toBeVisible();
  await expect(mentioned(page).getByRole('img', { name: 'Mia Chan' }).first()).toBeVisible();
  await expect(mentioned(page).getByRole('button', { name: /Remove/ })).toHaveCount(0);
  await mentioned(page).getByRole('button', { name: 'Show 1 more' }).click();
  await expect(mentioned(page).getByRole('link')).toHaveCount(6);
  expect(await review(page).evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('review keeps its decision and files, and only the row with Approve repeats a listed link', async ({ page }) => {
  const changed = (page: Page) => review(page).getByRole('region', { name: 'Changed' });
  const pull = { title: '', at: note.at, group: 'changed', kind: 'pull_request', number: 3, url: 'https://github.com/example/site/pull/3', state: 'open', removable: false };
  const assets = [pull, { group: 'changed', at: note.at, kind: 'download', files: 2, job_id: 'run-1', removable: false }, { ...pull, url: 'javascript:alert(1)' }, { kind: 'future' }];
  await openReview(page, { assets, jobs: [result({ download: true })] });
  await expect(changed(page).getByRole('link')).toHaveCount(2);
  await expect(changed(page).getByRole('button', { name: /Remove/ })).toHaveCount(0);
  await expect(changed(page).getByText('Open', { exact: true })).toBeVisible();
  await expect(review(page).locator(`.ticket-body a[href="${pull.url}"]`)).toHaveCount(1);
  await expect(review(page).locator(`.ticket-choice a[href="${pull.url}"]`)).toHaveText('Review changes');
  await expect(review(page).locator('a[download]')).toHaveCount(1);
  await expect(changed(page).getByRole('link', { name: 'Download 2 files' })).toHaveAttribute('href', '/ui/api/v1/jobs/run-1/download');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: '2 files' })).toBeVisible();
  await toggle(page, 'Changed 2').click();
  await expect(review(page).locator(`a[href="${pull.url}"]:visible`)).toHaveCount(1);
  await expect(review(page).locator('a[download]:visible')).toHaveCount(1);
});

test('the two lists expand separately by keyboard', async ({ page }) => {
  const assets = ['changed', 'mentioned'].flatMap((group, n) => Array.from({ length: 30 }, (_, i) => ({
    ...note, group, asset_id: 'A-' + (100 + n * 30 + i), title: group + i, removable: !n,
  })));
  await openReview(page, { assets });
  const changed = review(page).getByRole('region', { name: 'Changed' });
  await expect(changed.getByRole('link')).toHaveCount(5);
  await mentioned(page).getByRole('button', { name: 'Show 25 more' }).press('Enter');
  await expect(mentioned(page).getByRole('link')).toHaveCount(30);
  await expect(changed.getByRole('link')).toHaveCount(5);
  await changed.getByRole('button', { name: 'Show 25 more' }).press('Enter');
  await expect(changed.getByRole('link')).toHaveCount(30);
});

const changedNote = { ...brief, group: 'changed', removable: false };
const toggle = (page: Page, name: string) => review(page).getByRole('button', { name, exact: true });

test('heading controls its own list by keyboard without motion or losing focus', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const assets = Array.from({ length: 30 }, (_, i) => ({ ...note, asset_id: 'A-' + (100 + i) }));
  await openReview(page, { assets: [changedNote, ...assets], criteria: [{ id: 'first', text: 'Keep the links', revision: 1, checked: false }] });
  const button = toggle(page, 'Mentioned 30');
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  const id = await button.getAttribute('aria-controls');
  const panel = mentioned(page).locator('[id="' + id + '"]');
  await expect(panel.getByRole('link')).toHaveCount(5);
  await button.press('Enter');
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-expanded', 'false');
  await expect(button.locator('svg')).toHaveCSS('transition-duration', '0s');
  await expect(panel).toHaveCount(1);
  await expect(panel).toBeHidden();
  await expect(toggle(page, 'Show 25 more')).toHaveCount(0);
  await expect(toggle(page, 'Changed 1')).toHaveAttribute('aria-expanded', 'true');
  await expect(review(page).getByText('Keep the links', { exact: true })).toBeVisible();
  await button.press('Space');
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  await panel.getByRole('button', { name: 'Show 25 more' }).click();
  await expect(panel.getByRole('link')).toHaveCount(30);
  await expect(button).toBeVisible();
});

test('live assets update the folded count without moving the draft, even after an empty list', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { assets: [note] });
  await toggle(page, 'Mentioned 1').click();
  const field = review(page).locator('textarea').first();
  await field.fill('Keep this draft');
  const top = await field.evaluate(el => el.getBoundingClientRect().top);
  mock.assets = [brief, note];
  await events.send([requestID]);
  await expect(toggle(page, 'Mentioned 2')).toHaveAttribute('aria-expanded', 'false');
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Keep this draft');
  expect(await field.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(top, 0);
  mock.assets = [];
  await events.send([requestID]);
  await expect(mentioned(page)).toHaveCount(0);
  mock.assets = [note];
  await events.send([requestID]);
  await expect(toggle(page, 'Mentioned 1')).toHaveAttribute('aria-expanded', 'false');
});

test('readers can fold all 100 assets but cannot edit them', async ({ page }) => {
  const assets = Array.from({ length: 100 }, (_, i) => ({ ...note, asset_id: 'A-' + (100 + i) }));
  await openReview(page, { assets, readOnly: true });
  await expect(add(page)).toHaveCount(0);
  await toggle(page, 'Show 95 more').click();
  await expect(mentioned(page).getByRole('link')).toHaveCount(100);
  await expect(mentioned(page).getByRole('button', { name: /Remove/ })).toHaveCount(0);
  await toggle(page, 'Mentioned 100').click();
  await expect(mentioned(page).getByRole('link')).toHaveCount(0);
});

test('each list remembers its setting on the next ticket and after reload', async ({ page }) => {
  const assets = [changedNote, note];
  const mock = await openReview(page, { assets });
  await toggle(page, 'Changed 1').click();
  const thread = { ...mock.thread, id: 'second', title: 'Second ticket', status: 'todo', task: 'Second ticket' };
  await page.route('**/ui/api/v1/threads/second', route => route.fulfill({ json: { thread, jobs: [], assets } }));
  await page.route('**/ui/api/v1/threads/second/entries**', route => route.fulfill({ json: { entries: [] } }));
  await page.evaluate(() => { location.hash = '#request/second'; });
  await expect(review(page).getByRole('heading', { level: 2 })).toContainText('Second ticket');
  await expect(toggle(page, 'Changed 1')).toHaveAttribute('aria-expanded', 'false');
  await expect(toggle(page, 'Mentioned 1')).toHaveAttribute('aria-expanded', 'true');
  await toggle(page, 'Changed 1').click();
  await toggle(page, 'Mentioned 1').click();
  await page.reload();
  await expect(toggle(page, 'Changed 1')).toHaveAttribute('aria-expanded', 'true');
  await expect(toggle(page, 'Mentioned 1')).toHaveAttribute('aria-expanded', 'false');
});

test('lists open and still toggle when storage is refused', async ({ page }) => {
  await page.addInitScript(() => Object.defineProperty(window, 'localStorage', { get() { throw new DOMException('Blocked', 'SecurityError'); } }));
  await openReview(page, { assets: [note] });
  const button = toggle(page, 'Mentioned 1');
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  await button.click();
  await expect(button).toHaveAttribute('aria-expanded', 'false');
});

test('manual links open Mentioned and folding cannot hide Undo', async ({ page }) => {
  const mock = await openReview(page, { assets: [brief] });
  await page.route(path, route => {
    const put = route.request().method() === 'PUT';
    mock.assets = put ? [note, brief] : [brief];
    return route.fulfill(put ? { json: note } : { status: 204 });
  });
  await toggle(page, 'Mentioned 1').click();
  await search(page);
  await expect(toggle(page, 'Mentioned 2')).toHaveAttribute('aria-expanded', 'true');
  await mentioned(page).getByRole('button', { name: /Remove .*Release plan/ }).click();
  await toggle(page, 'Mentioned 1').click();
  await toggle(page, 'Undo').click();
  await expect(mentioned(page).getByRole('link')).toHaveCount(2);
});

test('Undo puts a changed asset back under Changed and leaves the saved folds alone', async ({ page }) => {
  const row = { ...note, group: 'changed' };
  const mock = await openReview(page, { assets: [row, brief] });
  await page.route(path, route => {
    const put = route.request().method() === 'PUT';
    mock.assets = put ? [row, brief] : [brief];
    return route.fulfill(put ? { json: row } : { status: 204 });
  });
  await toggle(page, 'Mentioned 1').click();
  await review(page).getByRole('button', { name: /Remove .*Release plan/ }).click();
  await expect(toggle(page, 'Changed 1')).toHaveCount(0);
  await toggle(page, 'Undo').click();
  await expect(toggle(page, 'Changed 1')).toHaveAttribute('aria-expanded', 'true');
  await expect(toggle(page, 'Mentioned 1')).toHaveAttribute('aria-expanded', 'false');
  // Undo opens the list on this ticket only.
  await page.evaluate(() => localStorage.setItem('factory.ticket.folded.changed', '1'));
  await review(page).getByRole('button', { name: /Remove .*Release plan/ }).click();
  await toggle(page, 'Undo').click();
  await expect(toggle(page, 'Changed 1')).toHaveAttribute('aria-expanded', 'true');
  expect(await page.evaluate(() => localStorage.getItem('factory.ticket.folded.changed'))).toBe('1');
});

test('on the full page the heading fills the list up to the Add asset button', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openReview(page, { assets: [changedNote, note] });
  await page.getByRole('button', { name: 'Open full page' }).or(page.getByRole('link', { name: 'Open full page' })).click();
  await expect(page).toHaveURL(/\/page$/);
  // The address changes before the pop-up is gone.
  await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
  const right = async (part: ReturnType<typeof mentioned>) => { const box = (await part.boundingBox())!; return Math.round(box.x + box.width); };
  const list = page.getByRole('region', { name: 'Mentioned' });
  await expect(list).toBeVisible();
  const addButton = list.getByRole('button', { name: 'Add asset' });
  expect(await right(list.getByRole('button', { name: 'Mentioned 1' }))).toBe(Math.round((await addButton.boundingBox())!.x));
  expect(await right(addButton)).toBe(await right(list));
});

test.describe('touch targets', () => {
  test.use({ hasTouch: true, viewport: { width: 820, height: 1180 } });
  test('both headings stay tappable in either state', async ({ page }) => {
    await openReview(page, { assets: [changedNote, note] });
    for (const name of ['Changed 1', 'Mentioned 1']) {
      const button = toggle(page, name);
      for (const state of ['true', 'false']) {
        await expect(button).toHaveAttribute('aria-expanded', state);
        const box = await button.boundingBox();
        expect(box?.width).toBeGreaterThanOrEqual(44);
        expect(box?.height).toBeGreaterThanOrEqual(44);
        await button.tap();
      }
    }
  });
});

test('the latest comment text controls Mentioned after sending and on live reads', async ({ page }) => {
  const events = await mockEvents(page);
  const entries: { id: string; kind: string; body: string; author: string; author_kind: string; created_at: string }[] = [];
  const mock = await openReview(page, { thread: todo, jobs: [], entries });
  await page.route(`**/ui/api/v1/threads/${requestID}/comments`, route => {
    entries.push({ id: '1', kind: 'comment', body: route.request().postDataJSON().body, author: 'bob', author_kind: 'person', created_at: note.at });
    mock.assets = [{ ...note, removable: false }];
    return route.fulfill({ json: { entry: entries[0] } });
  });
  const box = review(page).getByRole('textbox', { name: 'Add a comment' });
  await box.fill('See [Release plan](#asset/A-42)');
  await box.press('Control+Enter');
  await expect(mentioned(page).getByRole('link')).toHaveCount(1);
  await expect(mentioned(page).getByRole('button', { name: /Remove/ })).toHaveCount(0);
  entries[0].body = '[Brief](#asset/A-8)';
  mock.assets = [{ ...brief, removable: false }];
  await events.send([requestID]);
  await expect(mentioned(page).getByRole('link')).toContainText('Brief');
  entries.pop();
  mock.assets = undefined;
  await events.send([requestID]);
  await expect(mentioned(page)).toHaveCount(0);
});
