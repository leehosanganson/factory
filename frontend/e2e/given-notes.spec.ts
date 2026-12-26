import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const notes = [
  { folder: 'site-notes', file: 'opening-hours.md', title: 'Opening hours', kind: 'decision' },
  { folder: 'recipes', file: 'rye bread.md', title: 'Rye bread', kind: 'research' },
  { folder: 'site-notes', file: 'welcome.md', title: 'Welcome' },
];

test('a finished request lists the notes its agent was given, and each opens', async ({ page }) => {
  await openReview(page, { jobs: [result({ notes, notes_total: 3 })] });
  const given = review(page).locator('.given-notes');
  await expect(given.getByRole('link')).toHaveCount(0);
  await given.getByText('Given 3 notes', { exact: true }).click();
  await expect(given.getByRole('link')).toHaveText(['Opening hours, Decisionsite-notes', 'Rye bread, Researchrecipes', 'Welcome, Notesite-notes']);
  await expect(given.getByRole('link', { name: 'Rye bread' })).toHaveAttribute('href', '#notebook/recipes/rye%20bread.md');
});

test('a list that was cut says how many more there were', async ({ page }) => {
  await openReview(page, { jobs: [result({ notes: [notes[0]], notes_total: 41 })] });
  const given = review(page).locator('.given-notes');
  await given.getByText('Given 41 notes', { exact: true }).click();
  await expect(given.getByRole('listitem')).toHaveText(['Opening hours, Decision', '40 more']);
});

test('each earlier attempt has its own list, and a run without notes has none', async ({ page }) => {
  await openReview(page, { jobs: [result({ notes: [notes[1]], notes_total: 1 }), result({ id: 'run-2' })] });
  await expect(review(page).locator('.given-notes')).toHaveCount(1);
  await review(page).locator('.request-details > summary').click();
  await review(page).getByText('Earlier attempts', { exact: true }).click();
  await review(page).locator('.earlier-attempts').getByText('Given 1 note', { exact: true }).click();
  await expect(review(page).getByRole('link', { name: 'Rye bread' })).toBeVisible();
});

test('a teammate sees the notes too', async ({ page }) => {
  await openReview(page, { readOnly: true, jobs: [result({ notes, notes_total: 3 })] });
  await review(page).getByText('Given 3 notes', { exact: true }).click();
  await expect(review(page).locator('.given-notes').getByRole('link')).toHaveCount(3);
});

test('a long list scrolls in its own box and leaves the page as long as it was', async ({ page }) => {
  const many = Array.from({ length: 200 }, (_, index) => ({ folder: index % 2 ? 'recipes' : 'site-notes', file: `note-${index}.md`, title: `Note ${index}` }));
  await openReview(page, { jobs: [result({ notes: many, notes_total: 200 })] });
  // The tallest thing that scrolls, except the list itself.
  const tallest = () => page.evaluate(() => Math.max(...[...document.querySelectorAll('*')].filter((one) => !one.closest('.given-notes')).map((one) => one.scrollHeight)));
  const before = await tallest();
  await review(page).getByText('Given 200 notes', { exact: true }).click();
  const list = review(page).locator('.given-notes ul');
  await expect(list.getByRole('link')).toHaveCount(200);
  const height = (await list.boundingBox())!.height;
  expect(height).toBeLessThan(320);
  const row = await list.getByRole('link').first().boundingBox();
  expect(height % row!.height).toBe(0);
  expect(await tallest()).toBeLessThanOrEqual(before + height + 20);
});
