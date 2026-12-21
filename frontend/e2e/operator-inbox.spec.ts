import { readFile } from 'node:fs/promises';
import { expect, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The operator has Inbox in the sidebar too, so the real server must let the operator read it.
for (const role of ['operator', 'submitter'] as const) {
  test(`the ${role} Inbox loads from the server`, async ({ page }) => {
    const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
    const loaded = page.waitForResponse(response => response.url().includes('/ui/api/v1/notifications'));
    await page.evaluate(() => { location.hash = '#inbox-title'; });
    expect((await loaded).status()).toBe(200);
    await expect(page.getByRole('heading', { level: 1, name: 'Inbox', exact: true })).toBeVisible();
    await expect(page.getByText("Couldn't load Inbox.")).toHaveCount(0);
  });
}
