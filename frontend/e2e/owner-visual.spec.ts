import { test, expect } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

for (const width of [1440, 1024, 390]) {
  test(`owner outcome after reload at ${width}px (synthetic response)`, async ({ page }, testInfo) => {
    const runtimeFile = testInfo.config.metadata.dashboardRuntimeFile;
    if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
    const fixture = JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
    const thread = { id: 'visual-owner-thread', status: 'done', created_at: '2026-01-01T12:00:00Z', updated_at: '2026-01-01T12:01:00Z' };
    const task = 'Change the release label from draft to ready. Preserve the other release settings and verify the exact file contents.';
    const reply = 'Synthetic visual fixture: changed the release label to ready. The exact-content check passed. No publication or deployment was performed.';
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
    await page.route('**/ui/api/v1/threads/visual-owner-thread', (route) => route.fulfill({ json: {
      thread, jobs: [{ id: 'visual-owner-job', status: 'succeeded', created_at: thread.created_at, updated_at: thread.updated_at,
        specification: { repository: 'fixture', task }, reply,
        verification: { checks: [{ name: 'exact-content', outcome: 'passed' }], limitations: ['Synthetic response; not evidence of model execution.'] },
      }],
    } }));
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
    await page.reload();
    const card = page.getByRole('region', { name: 'Your Threads' }).locator(`[data-thread-id="${thread.id}"]`);
    await expect(card).toHaveAttribute('aria-pressed', 'false');
    await card.focus();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('region', { name: 'Thread review', exact: true }).getByRole('heading', { level: 2 })).toBeFocused();
    await expect(card).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByRole('region', { name: 'Thread review', exact: true })).toBeVisible();
    await expect(page.locator('.submitted-specification')).toContainText(task);
    await expect(page.locator('.task-reply')).toHaveText(reply);
    await expect(page.getByText('exact-content: passed', { exact: true })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Continue this Thread', exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`owner-${width}-full.png`), fullPage: true });
    await page.getByRole('button', { name: 'Send follow-up', exact: true }).scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(`owner-${width}-action.png`) });
    await page.getByRole('button', { name: 'Close Thread review' }).focus();
    await page.keyboard.press('Enter');
    await expect(card).toBeFocused();
    await expect(card).toHaveAttribute('aria-pressed', 'false');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page.getByRole('region', { name: 'Thread review', exact: true }).getByRole('heading', { level: 2 })).toHaveCount(0);
  });
}
