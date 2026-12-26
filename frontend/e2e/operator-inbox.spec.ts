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
    await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    const loaded = page.waitForResponse(response => response.url().includes('/ui/api/v1/notifications'));
    await page.evaluate(() => { location.hash = '#inbox-title'; });
    expect((await loaded).status()).toBe(200);
    await expect(page.getByRole('heading', { level: 1, name: 'Inbox', exact: true })).toBeVisible();
    await expect(page.getByText("Couldn't load Inbox.")).toHaveCount(0);
  });
}

test('a ticket assigned to me is one Inbox line with its title', async ({ page }) => {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const created_at = '2026-01-01T12:00:00Z';
  await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { has_more: false, notifications: [
    { id: 5, thread_id: 'question', status: 'comment', title: 'Choose a colour', created_at },
    { id: 4, thread_id: 'question', status: 'needs_answer', title: 'Choose a colour', created_at },
    { id: 3, thread_id: 'chairs', status: 'assigned', title: 'Order the new chairs', created_at },
    { id: 2, thread_id: 'older', status: 'done', title: 'Paint the meeting room', created_at },
    { id: 1, thread_id: 'chairs', status: 'comment', title: 'Order the new chairs', created_at },
  ] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  const inbox = page.locator('.sidebar').getByRole('link', { name: 'Inbox' });
  await expect(inbox).toHaveAccessibleDescription('3 unread');
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(inbox).toHaveAccessibleDescription('3 unread');
  await expect(page.locator('.notice-row')).toHaveCount(3);
  await expect(page.locator('.notice-row').first().getByRole('img', { name: 'Needs you', exact: true })).toBeVisible();
  const row = page.locator('.notice-row', { hasText: 'Order the new chairs' });
  await expect(row.getByRole('button', { name: 'Assigned to you: Order the new chairs', exact: true })).toHaveText('Order the new chairsAssigned to you');
  // An assignment has its own mark, and no face, because the notice does not say who assigned it.
  await expect(row.locator('.row-mark')).toHaveAttribute('title', 'Assigned to you');
  await expect(row.locator('.ticket-face')).toHaveCount(0);
  await expect(page.locator('.notice-row', { hasText: 'Paint the meeting room' }).getByRole('img', { name: 'Ready to review', exact: true })).toBeVisible();
});
