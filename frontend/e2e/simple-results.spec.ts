import { expect, test } from './fixture.js';
import { openReview, result, review, savedNotes } from './review-mock.js';

const code = { path: 'app.ts', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+const total = 3;\n' };
const changes = [code, { ...code, path: 'build.ts' }, { path: 'logo.png', binary: true, added: 0, deleted: 0 }];
const noChecks = { verification: { checks: [] } };

test('one file total beside the links replaces all code rows', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await openReview(page, { jobs: [result({ changes, download: true })] });
  const sheet = review(page);
  await expect(sheet.locator('.decision-actions').getByText('3 files', { exact: true })).toBeVisible();
  await expect(sheet.locator('a[href$="/pull/3"]')).toHaveCount(1);
  await expect(sheet.locator('a[download]')).toHaveCount(1);
  await expect(sheet).not.toContainText(/app.ts|logo.png|const total/);
  await expect(sheet.locator('.diff-line, .changed-files, .change-bar, .line-note-add')).toHaveCount(0);
  await expect(sheet.getByRole('button', { name: 'Send back' })).toBeInViewport();
});

for (const folder of [false, true]) {
  test(`plain names without links${folder ? ' when Approve applies to the project' : ''}`, async ({ page }) => {
    const folder_result = folder ? { project: 'site', branch: 'factory/work', can_approve: true } : undefined;
    await openReview(page, { jobs: [result({ changes, pull_request: undefined, folder_result })] });
    await expect(review(page).locator('.changed-files > li')).toHaveText(['app.ts', 'build.ts', 'logo.png']);
    await expect(review(page).locator('.file-total, .diff-line, .line-note-add')).toHaveCount(0);
  });
}

test('a folder change with a pull request shows the link and the count, not names', async ({ page }) => {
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
