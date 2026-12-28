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
  await expect(review(page).locator('.ticket-story + section')).toContainText('Mentioned');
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

test('review keeps its decision and files but does not repeat visible links', async ({ page }) => {
  const changed = (page: Page) => review(page).getByRole('region', { name: 'Changed' });
  const pull = { title: '', at: note.at, group: 'changed', kind: 'pull_request', number: 3, url: 'https://github.com/example/site/pull/3', state: 'open', removable: false };
  const assets = [pull, { group: 'changed', at: note.at, kind: 'download', files: 2, job_id: 'run-1', removable: false }, { ...pull, url: 'javascript:alert(1)' }, { kind: 'future' }];
  await openReview(page, { assets, jobs: [result({ download: true })] });
  await expect(changed(page).getByRole('link')).toHaveCount(2);
  await expect(changed(page).getByRole('button', { name: /Remove/ })).toHaveCount(0);
  await expect(changed(page).getByText('Open', { exact: true })).toBeVisible();
  await expect(review(page).locator(`a[href="${pull.url}"]`)).toHaveCount(1);
  await expect(review(page).locator('a[download]')).toHaveCount(1);
  await expect(changed(page).getByRole('link', { name: 'Download 2 files' })).toHaveAttribute('href', '/ui/api/v1/jobs/run-1/download');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: '2 files' })).toBeVisible();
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
  await expect(mentioned(page).getByRole('button')).toHaveCount(0);
  entries[0].body = '[Brief](#asset/A-8)';
  mock.assets = [{ ...brief, removable: false }];
  await events.send([requestID]);
  await expect(mentioned(page).getByRole('link')).toContainText('Brief');
  entries.pop();
  mock.assets = undefined;
  await events.send([requestID]);
  await expect(mentioned(page)).toHaveCount(0);
});
