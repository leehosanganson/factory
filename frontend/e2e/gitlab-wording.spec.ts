import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

for (const provider of ['gitlab', 'github']) {
  for (const [width, height] of [[1280, 800], [390, 844]]) {
    test(`${provider} names the published change at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height });
      const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
      const gitlab = provider === 'gitlab';
      const label = gitlab ? 'Merge request !12' : 'Pull request #12';
      const link = gitlab ? 'https://gitlab.example.com/team/site/-/merge_requests/12' : 'https://github.com/team/site/pull/12';
      const now = '2026-12-09T10:00:00Z';
      const pull_request = { url: link, number: 12 };
      const thread = { id: 'footer', title: 'Update the footer', status: 'done', mine: true, created_at: now, updated_at: now, completed_at: now, pull_request };
      const job = { id: 'change', status: 'succeeded', created_at: now, updated_at: now, changes: [{ path: 'footer.html', added: 1, deleted: 1 }], pull_request };
      await page.route(/\/ui\/(login|session)$/, async route => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...await response.json(), provider, repositories: ['site'] } });
      });
      await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [thread] } }));
      await page.route('**/ui/api/v1/threads/footer', route => route.fulfill({ json: { thread, jobs: [job] } }));
      await page.goto(runtime.url);
      await page.getByLabel('Access token').fill(runtime.token);
      await page.getByRole('button', { name: 'Sign in' }).click();
      if (width === 1280) {
        const ticket = page.locator('.ticket').filter({ has: page.locator('[data-thread-id="footer"]') });
        await ticket.hover();
        await ticket.getByRole('button', { name: 'More', exact: true }).click();
      }
      const card = width === 1280 ? page.getByRole('menuitem', { name: label, exact: true }) : page.locator('.ticket-pr-link');
      await expect(card).toHaveText(label);
      await expect(card).toHaveAttribute('href', link);
      await expect(page.locator('body')).not.toContainText(gitlab ? /pull request/i : /merge request/i);
      await page.locator('[data-thread-id="footer"]').scrollIntoViewIfNeeded();
      const path = `../.local/gitlab-ui/${provider}-${width}`;
      await page.screenshot({ path: `${path}-card.png` });
      if (width === 1280) await page.keyboard.press('Escape');
      await page.locator('[data-thread-id="footer"]').click();
      const result = page.locator('.thread-result');
      await expect(result.locator('.decision-block').getByRole('link', { name: `Open ${label.toLowerCase()}` })).toHaveAttribute('href', link);
      await expect(result).not.toContainText(gitlab ? /pull request/i : /merge request/i);
      await result.locator('.decision-block').scrollIntoViewIfNeeded();
      await page.screenshot({ path: `${path}-result.png` });
      if (gitlab) {
        await page.getByRole('dialog', { name: 'Ticket review' }).getByRole('button', { name: 'Close', exact: true }).click();
        await visitPage(page, 'Settings');
        await page.evaluate(() => { location.hash = '#setup'; });
        const checklist = page.locator('#setup-checklist');
        await expect(checklist).toBeVisible();
        if (!await checklist.locator('details').evaluate(node => node.hasAttribute('open'))) await checklist.locator('summary').click();
        await expect(checklist.getByText('Your administrator set up GitLab publishing in the server configuration.')).toBeVisible();
        await expect(checklist).not.toContainText(/GitHub|pull request/i);
        await checklist.getByText('GitLab', { exact: true }).scrollIntoViewIfNeeded();
        await page.screenshot({ path: `${path}-setup.png` });
      }
    });
  }
}
