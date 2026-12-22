import { test, expect, reopen } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

for (const width of [1440, 1024, 390]) {
  test(`owner outcome after reload at ${width}px (synthetic response)`, async ({ page }, testInfo) => {
    const runtimeFile = dashboardRuntimeFile(testInfo);
    const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
    const thread = { id: 'visual-owner-thread', owner: 'Alice Ray', agent: 'Pi', status: 'done', created_at: '2026-01-01T12:00:00Z', updated_at: '2026-01-01T12:01:00Z' };
    const task = 'Change the release label from draft to ready. Preserve the other release settings and verify the exact file contents.';
    const reply = 'Synthetic visual fixture: changed the release label to ready. The exact-content check passed. No publication or deployment was performed.';
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
    await page.route('**/ui/api/v1/threads/visual-owner-thread', (route) => route.fulfill({ json: {
      thread, jobs: [{ id: 'visual-owner-job', status: 'succeeded', created_at: thread.created_at, updated_at: thread.updated_at,
        specification: { repository: 'fixture', task }, reply,
        pull_request: { url: 'https://github.com/example/fixture/pull/7', number: 7 },
        changes: [{ path: 'config/release.yaml', added: 1, deleted: 1, preview: '@@ -1,3 +1,3 @@\n name: fixture\n-label: draft\n+label: ready\n channel: stable\n\\ No newline at end of file\n' }, { path: 'docs/a/very/long/directory/name/that/keeps/going/release-notes-for-the-next-version.md', added: 12, deleted: 0, preview: `@@ -0,0 +1,12 @@\n+${'A very long release note line that never wraps on its own. '.repeat(4)}\n+Second line\n`, preview_truncated: true }, { path: 'assets/logo.png', added: 0, deleted: 0, binary: true }],
        changes_truncated: true,
        verification: { checks: [{ name: 'exact-content', outcome: 'passed' }], limitations: ['Synthetic response; not evidence of model execution.'] },
      }],
    } }));
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
    await reopen(page);
    const card = page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${thread.id}"]`);
    await expect(card).toHaveAttribute('aria-pressed', 'false');
    // The owner's initials are the face of the card's Assignee picker.
    await expect(page.getByRole('button', { name: 'Assignee: Alice Ray', exact: true }).locator('.ticket-face')).toHaveText('AR');
    await expect(page.locator('.ticket-progress .ticket-agent')).toHaveCount(0);
    await card.focus();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeFocused();
    await expect(card).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByRole('dialog', { name: 'Request review', exact: true })).toBeVisible();
    await expect(page.locator('.submitted-specification')).toContainText(task);
    await expect(page.locator('.task-reply')).toHaveText(reply);
    await expect(page.getByText('exact-content passed.', { exact: true })).toBeVisible();
    const changes = page.locator('.job-changes');
    await expect(changes.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
    await expect(page.locator('.decision-block').getByRole('link', { name: 'Open pull request #7' })).toHaveAttribute('href', 'https://github.com/example/fixture/pull/7');
    await expect(changes.locator('li').first()).toContainText('config/release.yaml +1 −1');
    await expect(changes.getByText('Green lines (+) were added; red lines (−) were removed.', { exact: true })).toBeVisible();
    const releaseDiff = changes.getByRole('group', { name: 'Change to config/release.yaml' });
    await expect(releaseDiff).toBeVisible();
    await expect(releaseDiff.locator('.diff-hunk')).toHaveText(['Starting at line 1', 'The file has no line break at the end.']);
    await expect(releaseDiff.locator('.diff-deleted .diff-text')).toHaveText('Removed: label: draft');
    await expect(releaseDiff.locator('.diff-added .diff-text')).toHaveText('Added: label: ready');
    await expect(changes.getByRole('group', { name: /^Change to docs\// })).toContainText("The rest of this file's change is not shown here.");
    await expect(changes.locator('li').nth(2)).toContainText('assets/logo.png binary file');
    await expect(changes.getByText('The list is cut short: only the first 3 files are shown.', { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Send back', exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`owner-${width}-full.png`), fullPage: true });
    await changes.screenshot({ path: testInfo.outputPath(`owner-${width}-changes.png`) });
    await changes.locator('li').first().locator('summary').click();
    await expect(releaseDiff).toBeHidden();
    await page.getByRole('button', { name: 'Send back', exact: true }).scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(`owner-${width}-action.png`) });
    await page.getByRole('button', { name: 'Close', exact: true }).focus();
    await page.keyboard.press('Enter');
    await expect(card).toBeFocused();
    await expect(card).toHaveAttribute('aria-pressed', 'false');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toHaveCount(0);
  });
}
