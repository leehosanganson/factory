import { expect, type Page } from '@playwright/test';
import { openPage, Then, untilStored, When } from './shared.js';

When('I search Factory for {string}', async ({ page }, word: string) => {
  const search = page.getByRole('combobox', { name: 'Search Factory', exact: true });
  await untilStored(async () => {
    if (await search.isVisible()) await page.keyboard.press('Escape');
    await page.keyboard.press('Control+k');
    await search.fill(word);
    await expect(page.getByRole('option', { name: /^Note / }).first()).toBeVisible({ timeout: 2000 });
  });
});
When('I choose the note {string}', ({ page }, title: string) => page.getByRole('option', { name: new RegExp(`^Note ${title}`) }).click());

const assets = (page: Page) => page.getByRole('list', { name: 'Assets', exact: true });
const show = (page: Page, kind: string) => page.getByRole('group', { name: 'Kind', exact: true }).getByRole('button', { name: kind, exact: true }).click();

When('I open Assets', ({ page }) => openPage(page, 'Assets'));
When('I show only {string}', ({ page }, kind: string) => show(page, kind));
When('I show {string} and search for {string}', async ({ page }, kind: string, words: string) => {
  await show(page, kind);
  await page.getByRole('main').getByRole('searchbox', { name: 'Search', exact: true }).fill(words);
});
Then('the list has {string} and {string}', async ({ page }, first: string, second: string) => {
  await expect(assets(page).getByRole('listitem').filter({ hasText: first }).first()).toBeVisible();
  await expect(assets(page).getByRole('listitem').filter({ hasText: second }).first()).toBeVisible();
});
Then('the list has {string} but not {string}', async ({ page }, shown: string, hidden: string) => {
  await expect(assets(page).getByRole('listitem').filter({ hasText: shown }).first()).toBeVisible();
  await expect(assets(page).getByRole('listitem').filter({ hasText: hidden })).toHaveCount(0);
});

const cards = (page: Page) => page.getByRole('region', { name: 'Canvas', exact: true }).getByRole('group', { name: 'Cards', exact: true });

Then('the canvas shows {string} linked to {string}', async ({ page }, from: string, to: string) => {
  await untilStored(async () => {
    await page.reload();
    await expect(cards(page).getByRole('link', { name: new RegExp(`^${from}`) })).toBeVisible();
    await expect(cards(page)).toContainText(`Linked to ${to}`, { timeout: 2000 });
  });
});
When('I open {string} on the canvas', ({ page }, title: string) => cards(page).getByRole('link', { name: new RegExp(`^${title}`) }).click());
