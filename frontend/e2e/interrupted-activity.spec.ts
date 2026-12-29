import { signInAs } from './agents-mock.js';
import { expect, test, type Page } from './fixture.js';
import { visitSettings } from './navigation.js';

const run = { id: 'lost', title: 'Plant herbs', thread_id: 'garden', agent: 'Robin', computer: 'Studio', updated_at: '2026-01-02T12:00:00Z' };
const list = '**/ui/api/v1/jobs?interrupted=true*';
const heading = (page: Page) => page.getByRole('heading', { name: /^Interrupted runs/ });

async function details(page: Page, canClose?: boolean) {
  await page.route('**/ui/api/v1/jobs/lost', route => route.fulfill({ json: { ...run, status: 'running', created_at: run.updated_at, recovery_state: 'needs_operator', can_close: canClose, worker: { worker_id: run.computer } } }));
  await page.route('**/ui/api/v1/jobs/lost/history', route => route.fulfill({ json: { events: [] } }));
  await page.route('**/ui/api/v1/jobs/lost/events', route => route.fulfill({ status: 204 }));
}

async function confirmFailure(page: Page) {
  await page.getByRole('button', { name: 'Mark as failed' }).click();
  await page.getByRole('dialog', { name: 'Mark this run as failed?' }).getByRole('button', { name: 'Mark as failed' }).click();
}

test('two admins see new interruptions and the winner of a simultaneous close across loaded pages', async ({ browser, page }, info) => {
  const other = await browser.newPage();
  const posts: Page[] = [];
  let arrived = false;
  let release!: () => void;
  const closed = new Promise<void>(resolve => { release = resolve; });
  try {
    for (const admin of [page, other]) {
      await details(admin, true);
      await admin.route(list, route => {
        const rows = [{ ...run, id: 'first', title: 'Order seeds' }];
        if (arrived && posts.length < 2) rows.push(run);
        if (arrived) rows.push({ ...run, id: 'last', title: 'Water plants' });
        const start = route.request().url().endsWith('&after=first') ? 1 : 0;
        return route.fulfill({ json: { jobs: start ? rows.slice(1) : rows.slice(0, 1), has_more: !start && rows.length > 1, recovery_needed: rows.length } });
      });
      await admin.route('**/ui/api/v1/jobs/lost/disposition/failed', async route => {
        posts.push(admin);
        if (posts.length === 2) release();
        await closed;
        await route.fulfill({ status: posts[0] === admin ? 204 : 409 });
      });
      await signInAs(admin, info);
      await visitSettings(admin, 'activity');
      await expect(heading(admin)).toHaveText('Interrupted runs (1)');
      await heading(admin).click();
    }
    arrived = true;
    await Promise.all([page, other].map(async admin => {
      await expect(heading(admin)).toHaveText('Interrupted runs (3)', { timeout: 12000 });
      await admin.getByRole('button', { name: 'Show more runs' }).click();
      await admin.getByRole('button', { name: /Plant herbs/ }).click();
      await confirmFailure(admin);
    }));
    for (const admin of [page, other]) {
      await expect(admin.getByRole('main')).toContainText(posts[0] === admin ? 'Run marked as failed.' : 'This run changed');
      await expect(heading(admin)).toHaveText('Interrupted runs (2)');
      await expect(admin.getByRole('button', { name: /Water plants/ })).toBeVisible();
      await expect(admin.getByRole('button', { name: /Plant herbs/ })).toHaveCount(0);
    }
    expect(posts).toHaveLength(2);
  } finally {
    release();
    await other.close();
  }
});

test('a slow close survives Escape and reload checks an uncertain result without repeating it', async ({ page }, info) => {
  let release!: () => void;
  const response = new Promise<void>(resolve => { release = resolve; });
  let writes = 0;
  let done = false;
  await details(page, true);
  await page.route(list, route => route.fulfill({ json: { recovery_needed: done ? 0 : 1, jobs: done ? [] : [run] } }));
  await page.route('**/ui/api/v1/jobs/lost/disposition/failed', async route => {
    writes++;
    await response;
    done = true;
    await route.abort();
  });
  await signInAs(page, info);
  await visitSettings(page, 'activity');
  await heading(page).click();
  await page.getByRole('button', { name: /Plant herbs/ }).click();
  await confirmFailure(page);
  try {
    await expect.poll(() => writes).toBe(1);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeDisabled();
  } finally { release(); }
  await expect(page.getByRole('dialog')).toContainText('Factory could not confirm');
  await Promise.all([page.waitForResponse(list), page.reload()]);
  await expect(heading(page)).toHaveCount(0);
  expect(writes).toBe(1);
});

test('retry a failed eligibility check and read plain run history', async ({ page }, info) => {
  let retry = false;
  await details(page);
  await page.route(list, route => route.fulfill({ json: { recovery_needed: 1, jobs: [run] } }));
  await page.route('**/ui/api/v1/jobs/lost', route => route.fulfill({ json: { ...run, status: 'running', created_at: run.updated_at, recovery_state: 'needs_operator', close_check_failed: !retry, can_close: retry } }));
  await page.route('**/ui/api/v1/jobs/lost/history', route => route.fulfill({ json: { events: [{ at: run.updated_at, type: 'workflow_progress' }] } }));
  await signInAs(page, info);
  await visitSettings(page, 'activity');
  await heading(page).click();
  await page.getByRole('button', { name: /Plant herbs/ }).click();
  const sheet = page.getByRole('dialog');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(sheet).toContainText('Factory could not check whether this run can be closed.');
  await expect(sheet.getByRole('button', { name: /Mark as/ })).toHaveCount(0);
  retry = true;
  await sheet.getByRole('button', { name: 'Try again' }).click();
  await expect(sheet.getByRole('button', { name: 'Mark as failed' })).toBeVisible();
  await expect(sheet.getByRole('button', { name: 'Mark as stopped' })).toBeInViewport({ ratio: 1 });
  expect(await sheet.evaluate(el => el.clientWidth === innerWidth)).toBe(true);
  await expect(sheet).toContainText('Progress update');
  await expect(sheet).not.toContainText('workflow_progress');
});

for (const outcome of ['failed', 'stopped', 'conflict']) {
  test(`review and confirm a single interrupted run: ${outcome}`, async ({ page }, info) => {
    await details(page, true);
    const posts: string[] = [];
    await page.route(list, route => route.fulfill({ json: { recovery_needed: posts.length ? 0 : 1, jobs: posts.length ? [] : [run] } }));
    await page.route('**/ui/api/v1/jobs/lost/disposition/*', route => {
      const request = route.request();
      expect(request.postData()).toBeNull();
      expect(!!request.headers()['x-csrf-token']).toBe(true);
      posts.push(`${request.method()} ${request.url().split('/').at(-1)}`);
      return route.fulfill({ status: outcome === 'conflict' ? 409 : 204 });
    });
    await signInAs(page, info);
    await visitSettings(page, 'activity');
    await expect(heading(page)).toHaveText('Interrupted runs (1)');
    await page.locator('summary').filter({ hasText: 'Interrupted runs' }).press('Enter');
    await expect(page.getByRole('link', { name: 'Open ticket: Plant herbs' })).toHaveAttribute('href', '#request/garden');
    const row = page.getByRole('button', { name: /Plant herbs.*Robin.*Studio/ });
    await expect(row.locator('time')).toHaveAttribute('datetime', run.updated_at);
    await row.press('Enter');
    await expect(page.getByRole('button', { name: 'Request cancellation' })).toHaveCount(0);
    const word = outcome === 'stopped' ? outcome : 'failed';
    const mark = page.getByRole('button', { name: `Mark as ${word}` });
    await mark.click();
    await page.getByRole('button', { name: 'Cancel', exact: true }).click();
    expect(posts).toHaveLength(0);
    await mark.click();
    await page.getByRole('dialog', { name: `Mark this run as ${word}?` }).getByRole('button', { name: `Mark as ${word}` }).click();
    await expect(page.getByRole('main')).toContainText(outcome === 'conflict' ? 'This run changed' : `Run marked as ${word}.`);
    await expect(heading(page)).toHaveCount(0);
    expect(posts).toEqual([`POST ${word === 'stopped' ? 'canceled' : 'failed'}`]);
  });
}

test('retry a failed list, then inspect older runs without a known computer or permission to close', async ({ page }, info) => {
  let failed = false;
  await details(page);
  await page.route(list, route => {
    if (!failed) { failed = true; return route.fulfill({ status: 500 }); }
    const more = !route.request().url().endsWith('&after=first');
    const first = { ...run, id: 'first', title: 'X'.repeat(140), computer: 'Y'.repeat(120) };
    return route.fulfill({ json: { recovery_needed: 2, jobs: more ? [first] : [{ id: run.id, title: run.title, updated_at: run.updated_at }], has_more: more } });
  });
  await signInAs(page, info);
  await visitSettings(page, 'activity');
  await expect(page.getByRole('main')).toContainText('Factory could not load interrupted runs.');
  await page.getByRole('button', { name: 'Try again' }).click();
  await heading(page).click();
  await page.getByRole('button', { name: 'Show more runs' }).click();
  const row = page.getByRole('button', { name: /Plant herbs.*Unknown agent.*Unknown computer/ });
  await expect(row).toBeVisible();
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    for (const [width, height] of [[390, 844], [820, 1180], [1133, 665], [1280, 800]]) {
      await page.setViewportSize({ width, height });
      expect(await page.getByRole('button', { name: /XXXXX/ }).evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
    }
  }
  await row.click();
  await expect(page.getByRole('dialog')).toContainText('can’t be closed here');
  await expect(page.getByRole('button', { name: /Mark as|Request cancellation/ })).toHaveCount(0);
});

test('a list slower than the refresh still shows new runs and keeps Show more usable', async ({ page }, info) => {
  let reads = 0;
  let stopped = 0;
  page.on('requestfailed', request => { if (request.url().includes('interrupted=true')) stopped++; });
  await page.route(list, async route => {
    const read = ++reads;
    if (read > 1) await new Promise(resolve => setTimeout(resolve, 6500));
    await route.fulfill({ json: { jobs: [{ ...run, title: 'Read ' + read }], has_more: true, recovery_needed: read } }).catch(() => {});
  });
  await signInAs(page, info);
  await visitSettings(page, 'activity');
  await heading(page).click();
  await expect(page.getByRole('button', { name: /Read [2-9]/ })).toBeVisible({ timeout: 20000 });
  await expect(page.getByRole('button', { name: 'Show more runs' })).toBeEnabled();
  expect(stopped).toBe(0);
});
