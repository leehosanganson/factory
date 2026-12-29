import { colour } from './colours.js';
import { expect, test } from './fixture.js';
import { openReview, result, review, savedNotes } from './review-mock.js';

const code = { path: 'app.ts', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+const total = 3;\n' };
const changes = [code, { ...code, path: 'build.ts' }, { path: 'logo.png', binary: true, added: 0, deleted: 0 }];
const noChecks = { verification: { checks: [] } };

test('Details shows only reported tokens for each run', async ({ page }) => {
  const model = 'm'.repeat(128);
  const run = { isolation: 'process', service_label: 'OpenAI', model: 'configured' };
  await openReview(page, { jobs: [result({ run }), result({ run: { ...run, usage: { model, input: 41, cached: 0 } } })] });
  const details = review(page).locator('.technical-details').filter({ hasText: 'First run' });
  await details.locator('summary').first().press('Enter');
  const line = details.getByText(/Tokens:/);
  await expect(line).toHaveText('OpenAI · ' + model + ' · Ran without a sandbox · Tokens: 41 input · 0 cached');
  await expect(details.getByText(/OpenAI · configured/)).toBeVisible();
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    for (const [width, height] of [[390, 844], [820, 1180], [1133, 665], [1440, 900]]) {
      await page.setViewportSize({ width, height });
      await expect(line).toBeVisible();
      expect(await line.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    }
  }
});

test('one file total beside the links opens names only from the keyboard', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await openReview(page, { jobs: [result({ changes, download: true })] });
  const sheet = review(page);
  await expect(sheet.locator('.decision-actions').getByText('3 files', { exact: true })).toBeVisible();
  await expect(sheet.locator('a[href$="/pull/3"]')).toHaveCount(1);
  await expect(sheet.locator('a[download]')).toHaveCount(1);
  await expect(sheet).not.toContainText(/app.ts|logo.png|const total/);
  const count = sheet.locator('button.file-total');
  await count.focus();
  await page.keyboard.press('Enter');
  await expect(sheet.locator('.result-files li')).toHaveText(['app.ts', 'build.ts', 'logo.png']);
  await expect(sheet).not.toContainText('const total');
  await page.keyboard.press('Space');
  await expect(sheet.locator('.result-files li')).toHaveCount(0);
  await expect(sheet.locator('.diff-line, .changed-files, .change-bar, .line-note-add')).toHaveCount(0);
  await expect(sheet.getByRole('button', { name: 'Send back' })).toBeInViewport();
});

test('the run that Approve will merge supplies its summary, project and checks before the decision', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 390, height: 844 });
  const earlier = result({ changes, reply: '**Replaced** the logo.\nMore detail.', run: { isolation: 'process', service_label: 'OpenAI' } });
  const latest = result({ id: 'run-2', changes: [], pull_request: undefined, reply: 'Later answer.', ...noChecks });
  await openReview(page, { jobs: [earlier, latest] });
  const block = review(page).locator('.decision-block');
  await expect(block.locator('.result-summary')).toHaveText('Replaced the logo.');
  await expect(block.locator('.result-project')).toHaveText('Project: site');
  await expect(review(page).locator('.ticket-choice .check-mark')).toHaveAttribute('data-check', 'passed');
  await expect(review(page).getByText('Latest run', { exact: true })).toBeVisible();
  const top = async (selector: string) => (await review(page).locator(selector).boundingBox())!.y;
  expect(await top('.approve-note')).toBeLessThan(await top('.ticket-choice .check-mark'));
  expect(await top('.result-summary')).toBeLessThan(await top('.ticket-choice .check-mark'));
  expect(await top('.pr-link')).toBeLessThanOrEqual(await top('.approve-button'));
});

test('a long check wraps and the process mark uses neutral ink', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const verification = { checks: [{ name: 'integration-'.repeat(10), outcome: 'passed' }] };
  await openReview(page, { jobs: [result({ verification, run: { isolation: 'process', service_label: 'OpenAI' } })] });
  const sheet = review(page);
  await expect(sheet.locator('.run-place')).toHaveCSS('color', await colour(page, 'muted'));
  await expect(sheet.locator('.check-mark svg').last()).toBeInViewport();
  expect(await sheet.locator('.check-mark').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('a downloadable page is ready to preview before approval, with index first and no duplicate', async ({ page }) => {
  const pages = ['contact.html', 'index.html'].map(path => ({ ...code, path }));
  await openReview(page, { jobs: [result({ changes: pages, pull_request: undefined, download: true, can_accept: true })] });
  await expect(review(page).locator('.html-preview-row > span')).toHaveText(['index.html', 'contact.html']);
  await expect(review(page).locator('.decision-block > .html-preview-row')).toContainText('index.html');
  const main = await colour(page, 'action');
  await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toHaveCSS('background-color', main);
  const download = review(page).getByRole('link', { name: 'Download the changed files (.zip)' });
  await expect(download).toBeVisible();
  await expect(download).not.toHaveCSS('background-color', main);
});

for (const folder of [false, true]) {
  test(`plain names without links${folder ? ' when Approve applies to the project' : ''}`, async ({ page }) => {
    const folder_result = folder ? { project: 'site', branch: 'factory/work', can_approve: true } : undefined;
    await openReview(page, { jobs: [result({ changes, pull_request: undefined, folder_result })] });
    await expect(review(page).locator('.changed-files > li')).toHaveText(['app.ts', 'build.ts', 'logo.png']);
    await expect(review(page).locator('.file-total, .diff-line, .line-note-add')).toHaveCount(0);
  });
}

test('a folder change with a pull request shows the link and the count with names folded', async ({ page }) => {
  await openReview(page, { jobs: [result({ changes, folder_result: { project: 'site', branch: 'factory/work', can_approve: true } })] });
  await expect(review(page).locator('a[href$="/pull/3"]').first()).toBeVisible();
  await expect(review(page).locator('.file-total')).toHaveText('3 files');
  await expect(review(page).locator('.changed-files')).toHaveCount(0);
});

test('names stand in for an address that is not https, read as plain text and say when the list was cut', async ({ page }) => {
  const odd = '<b>a&b</b> `%2e%2e/名前.ts';
  await openReview(page, { jobs: [result({ changes: [{ ...code, path: odd }], changes_truncated: true, pull_request: { number: 3, url: 'javascript:alert(1)' } })] });
  await expect(review(page).locator('.changed-files > li')).toHaveText([odd]);
  await expect(review(page).getByText('More files not shown')).toBeVisible();
  await expect(review(page).locator('.file-total, a[href^="javascript"], .changed-files b')).toHaveCount(0);
});

test('a merge request that waits for review is not said to be on GitHub', async ({ page }) => {
  await page.route(/\/ui\/(login|session)$/, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), provider: 'gitlab' } });
  });
  await openReview(page, { jobs: [result({ changes, pull_request: { number: 3, url: 'https://gitlab.com/example/site/-/merge_requests/3', review: { state: 'waiting' } } })] });
  await expect(review(page).locator('a[href$="/merge_requests/3"]').first()).toHaveAccessibleName(/^Open merge request !3/);
  await expect(review(page)).not.toContainText('GitHub');
});

test('a teammate gets the same summary without actions or private downloads', async ({ page }) => {
  await openReview(page, { readOnly: true, jobs: [result({ changes, download: true })] });
  await expect(review(page).getByText('3 files')).toBeVisible();
  await expect(review(page).locator('a[href$="/pull/3"]')).toBeVisible();
  await expect(review(page).locator('.approve-button, .line-note-add, a[download], .changed-files')).toHaveCount(0);
});

test('Preview opens a separate sandboxed page without exposing source', async ({ page }) => {
  await page.route('**/jobs/run-1/files?**', route => route.fulfill({ contentType: 'text/html', body: '<h1>Shop</h1>' }));
  await openReview(page, { jobs: [result({ changes: [code, { ...code, path: 'index.html' }], download: true, pull_request: undefined })] });
  await review(page).getByRole('button', { name: 'Preview', exact: true }).click();
  const frame = review(page).locator('iframe');
  await expect(frame).toHaveAttribute('sandbox', '');
  await expect(frame).toHaveAttribute('src', '/ui/api/v1/jobs/run-1/files?path=index.html&view=page');
  await expect(frame.contentFrame().getByRole('heading', { name: 'Shop' })).toBeVisible();
  await expect(review(page)).not.toContainText(/app.ts|const total/);
});

test('saved code notes stay by Send back, warn before approval and can be removed or sent', async ({ page }) => {
  await savedNotes(page, changes.slice(0, 2).map(({ path }) => ({ path, line: 1, text: 'const total = 3;', note: 'Check ' + path })));
  const mock = await openReview(page, { jobs: [result({ changes })] });
  const composer = page.locator('.comment-composer');
  await expect(composer).toContainText('Check app.ts');
  await composer.getByRole('button', { name: 'Remove the note on line 1' }).last().click();
  await expect(composer).not.toContainText('Check build.ts');
  await review(page).getByRole('button', { name: 'Approve', exact: true }).click();
  await expect(review(page).getByRole('group', { name: 'Approve anyway?' })).toContainText('Your note was not sent.');
  expect(mock.merges).toBe(0);
  await page.keyboard.press('Escape');
  await composer.getByRole('button', { name: 'Send back with 1 note' }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `app.ts`, line 1: `const total = 3;`\n  Check app.ts']);
  await expect(composer).not.toContainText('Check app.ts');
});

for (const status of ['failed', 'canceled']) {
  test(`${status} keeps unfinished links behind the warning, not code`, async ({ page }) => {
    await openReview(page, { thread: { status: 'need_attention' }, jobs: [result({ status, changes, download: true, pull_request: { number: 3, url: 'https://github.com/example/site/pull/3' } })] });
    const links = review(page).locator('a[download], a[href$="/pull/3"]');
    await expect(links).toHaveCount(2);
    await expect(links.filter({ visible: true })).toHaveCount(0);
    await review(page).getByText('Show the unfinished changes').click();
    await expect(review(page).getByText("Don't use these changes yet. They are unfinished.")).toBeVisible();
    await expect(links.filter({ visible: true })).toHaveCount(2);
    await expect(review(page)).not.toContainText(/app.ts|const total/);
  });
}

for (const [reason, fields, warning] of [
  ['code with a document', { ...noChecks, changes: [code, { ...code, path: 'Guide.md' }] }, 'No tests or checks ran'],
  ['an unreadable document', { ...noChecks, changes: [{ ...code, path: 'Guide.md', preview: 'no hunk header' }] }, 'No tests or checks ran'],
  ['failed checks', { changes, verification: { checks: [{ name: 'tests', outcome: 'failed' }] } }, 'Not every check passed'],
] as const) {
  test(`Approve asks first for ${reason}`, async ({ page }) => {
    const mock = await openReview(page, { jobs: [result(fields)] });
    await review(page).getByRole('button', { name: 'Approve', exact: true }).click();
    await expect(review(page).getByRole('group', { name: 'Approve anyway?' })).toContainText(warning);
    expect(mock.merges).toBe(0);
  });
}


test('Send back opens the empty field, then sends what is typed there', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  const mock = await openReview(page, { jobs: [result({ changes, reply: 'Updated the trail guide.' })] });
  const decision = review(page).locator('.ticket-choice');
  const send = decision.getByRole('button', { name: 'Send back' });
  await expect(send).toBeInViewport();
  await expect(decision.getByRole('button', { name: 'Approve' })).toBeInViewport();
  await send.click();
  await expect(page.getByLabel('Add a comment')).toBeFocused();
  expect(mock.bodies).toEqual([]);
  await page.getByLabel('Add a comment').fill('Include the distance.');
  await send.click();
  await expect.poll(() => mock.bodies).toEqual(['Include the distance.']);
  expect(mock.merges).toBe(0);
});
