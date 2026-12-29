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
  const merge = page.waitForRequest('**/threads/*/merge');
  await question(page).getByRole('button', { name: 'Approve anyway', exact: true }).click();
  expect((await merge).headers()['if-match']).toBe('"run-1"');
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

test('the question offers the check first and Approve anyway last, and says the warning once', async ({ page }) => {
  await openReview(page, { jobs: [result({ verification: { checks: [{ name: 'tests', outcome: 'failed', detail: '2 tests failed.' }, { name: 'lint', outcome: 'passed' }], limitations: [agentOnly] } })] });
  const block = page.getByRole('region', { name: 'Outcome and next action' });
  const ask = review(page).getByRole('button', { name: 'Check this work', exact: true });
  await expect(review(page).locator('.check-mark')).toHaveText('1 failed');
  await expect(review(page).locator('.check-mark')).toHaveAccessibleName('1 failed: Project tests failed, Project lint check passed');
  await expect(block.getByText(/The agent can still be wrong/)).toHaveCount(0);
  await expect(ask).toHaveCount(1);

  await approve(page).click();
  await expect(question(page).getByRole('button')).toHaveText(['Check this work', 'Cancel', 'Approve anyway']);
  await expect(question(page).getByRole('button', { name: 'Approve anyway', exact: true })).toHaveClass(/secondary/);
  await expect(ask).toHaveCount(1);
  await expect(ask).not.toHaveClass(/secondary/);
  await expect(review(page).locator('.check-mark')).toHaveCount(0);
  // The check that failed stays in words, with a mark, and its detail stands in from it.
  const rows = block.locator('.check-results > li');
  await expect(rows).toHaveCount(1);
  await expect(rows.locator('.check-row > svg')).toHaveCount(1);
  const sentence = (await rows.first().getByText('Project tests failed.', { exact: true }).evaluate((element) => { const range = document.createRange(); range.selectNodeContents(element); return range.getBoundingClientRect().x; }));
  const detail = (await rows.first().getByText('2 tests failed.', { exact: true }).evaluate((element) => { const range = document.createRange(); range.selectNodeContents(element); return range.getBoundingClientRect().x; }));
  expect(detail).toBeGreaterThan(sentence + 8);

  let task = '';
  await page.route('**/ui/api/v1/threads/*/jobs', (route) => { task = route.request().postDataJSON().task; return route.fulfill({ json: { job: { id: 'run-2' }, replayed: false } }); });
  await ask.click();
  await expect.poll(() => task).toContain('Add a test that proves this change works');
});

test('without a check to offer, Cancel comes first', async ({ page }) => {
  await openReview(page);
  await addNote(page, '“Use make run to start.”', 'Once is enough.');
  await approve(page).click();
  await expect(question(page).getByRole('button')).toHaveText(['Cancel', 'Approve anyway']);
  await expect(question(page).getByRole('button', { name: 'Cancel', exact: true })).not.toHaveClass(/secondary/);
  await expect(question(page).getByRole('button', { name: 'Approve anyway', exact: true })).toHaveClass(/secondary/);
});

test('Approve says that a folder change is applied', async ({ page }) => {
  await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { branch: 'factory/x', state: 'saved', can_approve: true }, verification: { checks: [] } })] });
  await approve(page).click();
  await expect(question(page)).toContainText('If you approve, the change is applied to the project.');
});

test('Approve asks when another branch is open and then adds the change to it', async ({ page }) => {
  const other_branch = { open: 'other', expected: 'main' };
  const mock = await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { project: 'site', branch: 'factory/x', applied: false, undone: false, can_approve: true, other_branch }, verification: { checks: [{ name: 'tests', outcome: 'passed' }] } })] });
  const sent: (string | undefined)[] = [];
  page.on('request', (request) => { if (request.url().endsWith('/merge')) sent.push(request.headers()['factory-open-branch']); });
  await expect(review(page).locator('.approve-error')).toHaveText('Branch other is open, but this change started from main.');
  await approve(page).click();
  await expect(review(page).getByText('Branch other is open, but this change started from main.', { exact: true })).toHaveCount(1);
  await expect(question(page)).toContainText('Branch other is open, but this change started from main.');
  await expect(question(page)).toContainText('If you approve, the change is added to other. Factory does not switch branches.');
  expect(mock.merges).toBe(0);
  await question(page).getByRole('button', { name: 'Approve anyway', exact: true }).click();
  await expect.poll(() => mock.merges).toBe(1);
  expect(sent).toEqual(['other']);
});

test('Approve names only the open branch when the start is unknown', async ({ page }) => {
  const other_branch = { open: 'topic/新', expected: '' };
  await openReview(page, { jobs: [result({ pull_request: undefined, folder_result: { project: 'site', branch: 'factory/x', applied: false, undone: false, can_approve: true, other_branch } })] });
  await expect(review(page).locator('.approve-error')).toHaveText('Branch topic/新 is open.');
  await approve(page).click();
  await expect(question(page)).toContainText('Branch topic/新 is open.');
  await expect(question(page)).not.toContainText('started from');
});

test('Send back shows the draft and line notes it sends', async ({ page }) => {
  const mock = await openReview(page);
  const send = review(page).locator('.ticket-choice').getByRole('button', { name: 'Send back' });
  await addNote(page, '“Use make run to start.”', 'Once is enough.');
  await expect(send).toHaveText('Send back 1 note');
  await page.locator('#thread-comment').fill('Shorter');
  await expect(send).toHaveText('Send back Draft + 1 note');
  await expect(send).toHaveAccessibleDescription('Draft + 1 note');
  await send.click();
  await expect.poll(() => mock.bodies[0]).toContain('Shorter');
  expect(mock.bodies[0]).toContain('Once is enough.');
});

test('Approve asks when document notes were not sent', async ({ page }) => {
  const mock = await openReview(page);
  await addNote(page, '“Use make run to start.”', 'Once is enough.');
  await approve(page).click();
  await expect(question(page)).toContainText('Your note was not sent. Approving leaves it unsent.');
  await expect(question(page)).not.toContainText('checks');
  // With the note gone there is nothing left to ask.
  await page.getByRole('button', { name: 'Remove the note on “Use make run to start.”', exact: true }).click();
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

test('one mark counts the checks beside Approve; their words open above it, and a problem is always in words', async ({ page }) => {
  const passed = ['tests', 'lint', 'vet', 'build', 'website'].map((name) => ({ name, outcome: 'passed' }));
  const mock = await openReview(page, { jobs: [result({ verification: { checks: passed } })] });
  const block = review(page);
  const mark = block.locator('.check-mark');
  await expect(mark).toHaveText('5 passed');
  await expect(mark.locator('svg')).toHaveCount(2);
  await expect(mark).toHaveAccessibleName('5 of 5 passed');
  await expect(block.locator('.check-results > li')).toHaveCount(0);
  await expect(mark).toHaveAttribute('aria-expanded', 'false');
  await mark.focus();
  await page.keyboard.press('Enter');
  await expect(mark).toHaveAttribute('aria-expanded', 'true');
  await expect(block.locator('.check-results > li')).toHaveText(['Project tests passed.', 'Project lint check passed.', 'Go code check passed.', 'Project build passed.', 'Website pages and links passed.']);
  mock.jobs = [result({ verification: { checks: [...passed, { name: 'check-01', outcome: 'passed' }, { name: 'check-02', outcome: 'failed' }] } })];
  await page.reload();
  // The count is of what decides the mark, and the name still has every check.
  await expect(mark).toHaveText('1 failed');
  await expect(mark).toHaveAccessibleName('1 of 7 failed');
  await expect(block.locator('.check-results > li')).toHaveText(['Project check 2 failed.']);
  await mark.click();
  await expect(block.locator('.check-results > li')).toHaveCount(5);
  await block.getByText('2 more checks', { exact: true }).click();
  await expect(block.locator('.check-results > li')).toHaveCount(7);
  await expect(block.locator('.check-results > li').first()).toHaveText('Project check 2 failed.');
});

for (const operator of [true, false]) {
  test(`without checks the page says so once${operator ? ' and links an admin to Settings' : ''}`, async ({ page }) => {
    await openReview(page, { operator, jobs: [result({ verification: { checks: [], limitations: [agentOnly, 'No operator-configured verification checks were run.'] } })] });
    await expect(review(page).getByText(/not checked/i)).toHaveCount(1);
    await expect(review(page).getByText(/did not run|The agent can still be wrong/)).toHaveCount(0);
    const more = page.locator('.peek-actions').getByRole('button', { name: 'More actions', exact: true });
    await more.click();
    const link = page.locator('.peek-actions').getByRole('link', { name: 'Set up checks in Settings', exact: true });
    if (!operator) return expect(link).toHaveCount(0);
    await link.click();
    await expect(page.getByRole('heading', { name: 'Project checks', exact: true })).toBeVisible();
  });
}

test('on a phone the buttons beside Approve keep their words on one line', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page);
  const link = review(page).locator('.decision-actions .pr-link');
  await expect(link).toBeVisible();
  for (const control of [approve(page), link]) expect((await control.boundingBox())!.height).toBeLessThan(50);
});

test('passed checks read as good news and still say to read the change', async ({ page }) => {
  await openReview(page, { jobs: [result({ verification: { checks: [{ name: 'tests', outcome: 'passed' }], limitations: [agentOnly] } })] });
  await review(page).locator('.check-mark').click();
  const row = review(page).locator('.check-results > li');
  await expect(row).toHaveText('Project tests passed.');
  await expect(review(page).getByText('The agent can still be wrong, so read the change before you use it.')).toBeVisible();
  const ink = await page.locator('body').evaluate((body) => getComputedStyle(body).color);
  await expect(row.locator('.check-name')).toHaveCSS('color', ink);
});
