import { expect, type Page } from '@playwright/test';
import { openPage, Then, When } from './shared.js';

async function searchFactory(page: Page, word: string) {
  await page.keyboard.press('Control+k');
  await page.getByRole('combobox', { name: 'Search Factory', exact: true }).fill(word);
}
When('I search Factory for {string}', ({ page }, word: string) => searchFactory(page, word));
// A word just written is found a second after the last key, so this searches until it is.
When('I find the note {string} by the word {string}', async ({ page }, title: string, word: string) => {
  const found = page.getByRole('option', { name: new RegExp(`^Note ${title}`) });
  await page.keyboard.press('Control+k');
  await expect(async () => {
    await page.getByRole('combobox', { name: 'Search Factory', exact: true }).fill('');
    await page.getByRole('combobox', { name: 'Search Factory', exact: true }).fill(word);
    await expect(found).toBeVisible({ timeout: 1500 });
  }).toPass({ timeout: 15_000 });
  await found.click();
});
When('I write down the ID of the note', async ({ page, paper }) => {
  paper.id = (await page.getByRole('main').getByRole('button', { name: /^Copy A-\d+$/ }).getAttribute('aria-label'))!.replace('Copy ', '');
});
When('I search Factory for that ID', ({ page, paper }) => searchFactory(page, paper.id));
When('I choose the note {string}', ({ page }, title: string) => page.getByRole('option', { name: new RegExp(`^Note ${title}`) }).click());

const assets = (page: Page) => page.getByRole('list', { name: 'Assets', exact: true });
const show = (page: Page, kind: string) => page.getByRole('group', { name: 'Kind', exact: true }).getByRole('button', { name: kind, exact: true }).click();

When('I open Assets', ({ page }) => openPage(page, 'Assets'));
When('I show only {string}', ({ page }, kind: string) => show(page, kind));
When('I show {string} and search for {string}', async ({ page }, kind: string, words: string) => {
  await show(page, kind);
  await page.getByRole('main').getByRole('searchbox', { name: 'Search', exact: true }).fill(words);
});
Then('the list shows when {string} changed', async ({ page }, title: string) => {
  const result = assets(page).getByRole('listitem').filter({ hasText: title });
  await expect(result.locator('time')).toHaveAttribute('datetime', /^\d{4}-\d{2}-\d{2}T/);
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
  await expect(cards(page).getByRole('link', { name: new RegExp(`^${from}`) })).toBeVisible();
  await expect(cards(page)).toContainText(`Linked to ${to}`);
});
When('I open {string} on the canvas', ({ page }, title: string) => cards(page).getByRole('link', { name: new RegExp(`^${title}`) }).click());
