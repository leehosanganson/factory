import { expect, type Page } from '@playwright/test';

// unlisted are the pages the sidebar leaves out: Notebooks opens from Assets, and This week from the Board.
const unlisted: Record<string, string> = { Notebooks: 'everything?kind=notebook', 'This week': 'digest' };

// visitPage opens a page from the sidebar, or an unlisted one by its address.
export async function visitPage(page: Page, name: string) {
  if (unlisted[name]) {
    await expect(page.locator('.sidebar, .phone-bar').first()).toBeAttached();
    await page.evaluate((hash) => { window.location.hash = hash; }, unlisted[name]);
    return;
  }
  if (await page.evaluate(() => matchMedia('(width < 941px)').matches)) {
    await page.getByRole('button', { name: 'More', exact: true }).click();
  }
  await page.getByRole('complementary', { name: 'Workspace navigation' }).getByRole('link', { name, exact: true }).click();
}

export async function visitSettings(page: Page, section: 'ai-model' | 'code' | 'code/link' | 'code/folder' | 'code/github' | 'teammates' | 'checks' | 'issues' | 'notifications' | 'activity') {
  await visitPage(page, 'Settings');
  if (section === 'teammates') return page.locator('.settings-list a[href="#teammates"]').click();
  if (section === 'ai-model') {
    // The model is on the page of the agent that uses it. Before any Worker names an agent, the empty list links to the setup.
    await page.locator('.settings-list a[href="#teammates"]').click();
    await page.locator('.agents-list a').or(page.locator('[data-page="teammates"]').getByRole('link', { name: 'Choose an AI model', exact: true })).first().click();
    return openModel(page);
  }
  if (section.startsWith('code/')) await page.locator('.settings-list a[href="#settings/code"]').click();
  await page.locator(`.settings-list a[href="#settings/${section}"]`).click();
}

// openModel shows the model form on an agent's page, which starts folded once a model is in use.
export async function openModel(page: Page) {
  const row = page.locator('.agent-row[aria-expanded]').filter({ has: page.locator('strong').getByText('Model', { exact: true }) });
  await expect(row).toBeVisible();
  if (await row.getAttribute('aria-expanded') === 'false') await row.click();
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toBeVisible();
}

// visitNotifications opens Settings › Notifications the way every role can: the bell on the Inbox.
export async function visitNotifications(page: Page, expand = true) {
  await visitPage(page, 'Inbox');
  await page.locator('[data-page="inbox"]').getByRole('link', { name: 'Notification settings', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Notifications', exact: true })).toBeVisible();
  if (expand) await expandNotifications(page);
}

export async function expandNotifications(page: Page) {
  await page.locator('#notify-phone').locator('..').getByRole('button', { name: /^(Set up|Change)$/ }).click();
}

// openBoardFilters shows the Requests board's filter and sort fields, which sit behind the Filter button in the page tools.
export async function openBoardFilters(page: Page) {
  const button = page.locator('.page-actions .filter-button');
  if (await button.getAttribute('aria-expanded') !== 'true') await button.click();
}

// openPageHistory opens the History of the page that shows. On a phone it is in the page's menu.
export async function openPageHistory(page: Page) {
  if (await page.evaluate(() => matchMedia('(max-width: 640px)').matches)) {
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
  }
  await page.getByRole('link', { name: 'History', exact: true }).click();
}
