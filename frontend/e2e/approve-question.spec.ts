import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { addNote, openReview, result, review } from './review-mock.js';

const agentOnly = 'Agent-reported completion is not an independent correctness verdict.';
const chosen = 'You chose to check this project yourself.';
const approve = (page: Page) => review(page).getByRole('button', { name: 'Approve', exact: true });
const question = (page: Page) => page.getByRole('group', { name: 'Approve anyway?', exact: true });
const pull = { url: 'https://github.com/example/site/pull/3', number: 3 };

test('Approve asks once when no check ran, and Cancel or Escape goes back to it', async ({ page }) => {
  const mock = await openReview(page, { jobs: [result({ verification: { checks: [], limitations: [agentOnly] } })] });
  await approve(page).dblclick();
  await expect(question(page)).toBeFocused();
  await expect(question(page)).toContainText('No tests or checks ran on this work.');
  await expect(question(page)).toContainText('If you approve, pull request #3 is merged.');
  await expect(approve(page)).toHaveCount(0);
  expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  await page.keyboard.press('Enter');
  await question(page).getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(approve(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(question(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(approve(page)).toBeFocused();
  expect(mock.merges).toBe(0);
  await page.keyboard.press('Enter');
  await question(page).getByRole('button', { name: 'Approve anyway', exact: true }).click();
  await expect(review(page).locator('.request-context')).toContainText('Done');
  expect(mock.merges).toBe(1);
});

test('Approve names the checks that did not pass', async ({ page }) => {
  await openReview(page, { jobs: [result({ verification: { checks: [
    { name: 'tests', outcome: 'failed', detail: '2 tests failed.' }, { name: 'lint', outcome: 'passed' }, { name: 'check-01', outcome: 'not_completed' },
  ] } })] });
  await approve(page).click();
  await expect(question(page)).toContainText('Not every check passed: Project tests failed, Project check 1 did not finish.');
});

test('Approve says that a folder change is applied', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { branch: 'factory/x', state: 'saved', can_approve: true }, verification: { checks: [] } })] });
  await approve(page).click();
  await expect(question(page)).toContainText('If you approve, the change is applied to the project.');
});

test('Approve asks when notes on lines were not sent', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, 'line 12', 'Once is enough.');
  await approve(page).click();
  await expect(question(page)).toContainText('Your note on a line was not sent. Approving leaves it unsent.');
  await expect(question(page)).not.toContainText('checks');
  // With the note gone there is nothing left to ask.
  await page.getByRole('button', { name: 'Remove the note on line 12', exact: true }).click();
  await expect(question(page)).toHaveCount(0);
  await approve(page).click();
  await expect.poll(() => mock.merges).toBe(1);
});

const oneClick = {
  'all checks passed': {},
  'the owner chose no checks': { verification: { checks: [], limitations: [agentOnly, chosen] } },
  'an answer changed nothing': { pull_request: undefined, changes: undefined, can_accept: true, verification: { checks: [], limitations: [agentOnly] } },
};
for (const [name, fields] of Object.entries(oneClick)) {
  test(`one click approves when ${name}`, async ({ page }) => {
    const mock = await openReview(page, { jobs: [result(fields)] });
    await approve(page).click();
    await expect.poll(() => mock.merges).toBe(1);
    await expect(question(page)).toHaveCount(0);
  });
}

test('the owner of a request someone else sent is asked too, and sees the checks once', async ({ page }) => {
  const checks = [{ name: 'tests', outcome: 'failed' }];
  const mock = await openReview(page, { readOnly: true, thread: { owner: 'alice', owner_name: 'Alice', owner_mine: true }, jobs: [result({ specification: undefined, reply: undefined, verification: { checks } })] });
  await expect(review(page).getByText('Project tests failed.', { exact: true })).toHaveCount(1);
  await approve(page).click();
  await expect(question(page)).toContainText('Not every check passed: Project tests failed.');
  await question(page).getByRole('button', { name: 'Approve anyway', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
});

test('an admin who is not sent the checks is told so', async ({ page }) => {
  await openReview(page, { operator: true, thread: { mine: false }, jobs: [{ id: 'run-1', status: 'succeeded', created_at: '2026-12-21T10:00:00Z', updated_at: '2026-12-21T10:00:00Z', pull_request: { ...pull, can_merge: true } }] });
  await approve(page).click();
  await expect(question(page)).toContainText('Factory cannot show you whether this work was checked.');
});

test('a newer result closes the question', async ({ page }) => {
  const mock = await openReview(page, { jobs: [result({ verification: { checks: [] } })] });
  await approve(page).click();
  await expect(question(page)).toBeVisible();
  mock.jobs = [result({ pull_request: undefined }), result({ id: 'run-2', verification: { checks: [] } })];
  await expect(question(page)).toHaveCount(0, { timeout: 15_000 });
  await expect(approve(page)).toBeVisible();
  expect(mock.merges).toBe(0);
});

test('up to five checks stand beside Approve by name; more fold, problems first', async ({ page }) => {
  const passed = ['tests', 'lint', 'vet', 'build', 'website'].map((name) => ({ name, outcome: 'passed' }));
  const mock = await openReview(page, { jobs: [result({ verification: { checks: passed } })] });
  const block = page.getByRole('region', { name: 'Outcome and next action' });
  await expect(block.locator('.check-results > li')).toHaveText(['Project tests passed.', 'Project lint check passed.', 'Go code check passed.', 'Project build passed.', 'Website pages and links passed.']);
  await expect(block.locator('.more-checks')).toHaveCount(0);
  await expect(review(page).getByText('Project tests passed.', { exact: true })).toHaveCount(1);
  mock.jobs = [result({ verification: { checks: [...passed, { name: 'check-01', outcome: 'passed' }, { name: 'check-02', outcome: 'failed' }] } })];
  await page.reload();
  await expect(block.locator('.check-results > li:visible')).toHaveCount(5);
  await expect(block.locator('.check-results > li').first()).toHaveText('Project check 2 failed.');
  await block.getByText('2 more checks', { exact: true }).click();
  await expect(block.locator('.check-results > li:visible')).toHaveCount(7);
});

for (const operator of [true, false]) {
  test(`without checks the page says so once${operator ? ' and links an admin to Settings' : ''}`, async ({ page }) => {
    await openReview(page, { operator, jobs: [result({ verification: { checks: [], limitations: [agentOnly, 'No operator-configured verification checks were run.'] } })] });
    await expect(review(page).getByText(/not checked|did not run|nobody has checked/)).toHaveCount(1);
    const link = review(page).getByRole('link', { name: 'Set up checks in Settings', exact: true });
    if (!operator) return expect(link).toHaveCount(0);
    await link.click();
    await expect(page.getByRole('heading', { name: 'How Factory checks projects', exact: true })).toBeVisible();
  });
}
