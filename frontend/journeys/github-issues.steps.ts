import { expect, type Page } from '@playwright/test';
import { activateAgent, choose, Given, review, Then, When } from './shared.js';

Given(/^an agent ready to queue (?:GitHub )?work$/, async ({ factory, request }) => {
  const worker = factory.startWorker('good-login');
  await activateAgent(request, factory.url);
  // Leave the agent enabled. The real Worker must not take the work of a simulated repository or Worker.
  worker.kill('SIGINT');
  await new Promise<void>(done => worker.once('exit', () => done()));
});

Given('I connect the private gadgets repository', async ({ page, factory }) => {
  const { csrf } = await (await page.request.get(factory.url + '/ui/session')).json();
  const headers = { Origin: factory.url, 'X-CSRF-Token': csrf };
  const github = factory.url + '/ui/api/v1/github';
  await page.request.post(github + '/token', { headers, data: { token: 'journey-placeholder' }, failOnStatusCode: true });
  await page.request.post(github + '/projects', { headers, data: { repository: 'octo/gadgets' }, failOnStatusCode: true });
  await page.reload();
});
When('I import issue 42 from gadgets', async ({ page }) => {
  await choose(page, page.locator('#issue-project'), 'gadgets');
  await page.getByLabel('Select #42').check();
  await page.getByRole('dialog', { name: 'GitHub issues' }).getByRole('button', { name: 'Add to Backlog' }).click();
  await expect(page.getByRole('dialog', { name: 'GitHub issues' })).toHaveCount(0);
  await page.locator('[data-lane="backlog"] .ticket-stack').getByText('Restore the date filter').click();
});
Then('I can read its report and queue work from the ticket', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket.getByText('Keep the chosen month.')).toBeVisible();
  await expect(ticket.getByRole('link', { name: 'GitHub #42' })).toBeVisible();
  await ticket.getByRole('button', { name: 'Assignee: No one' }).click();
  const assigned = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().endsWith('/agent'));
  await page.getByRole('menuitemradio', { name: 'Any agent' }).click();
  await expect(ticket.getByText('Queued', { exact: true }).first()).toBeVisible();
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: `../bin/pictures/queued${page.viewportSize()?.width}.png`, animations: 'disabled' });
  expect(await (await assigned).json()).toMatchObject({ job: { status: 'queued' }, thread: { github_issue: { number: 42 } } });
});

When('the first run fails and the reporter corrects the month', async ({ page, factory }) => {
  factory.failIssueRun();
  factory.editIssue();
  await page.reload();
});
Then('I can start again without sending the old report', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket.locator('.issue-report')).toContainText('Use September', { timeout: 15000 });
  const admission = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/jobs'));
  await ticket.getByRole('button', { name: 'Start again', exact: true }).click();
  const result = await admission;
  expect(result.request().postDataJSON()).toEqual({ repository: 'gadgets' });
  expect(result.request().headers()['factory-issue-version']).toBeTruthy();
  expect(result.status()).toBe(202);
  await expect(ticket.getByText('Queued', { exact: true }).first()).toBeVisible();
});

When('the agent asks about the date filter', async ({ page, factory }) => {
  factory.askAboutMonth();
  await page.reload();
});
const draft = 'Use the month in the report.';
When('the paired issue run fails', async ({ page, factory }) => {
  factory.failIssueRun();
  await page.reload();
  await expect(review(page).getByRole('region', { name: 'Decision' })).toBeVisible();
});
When('the reporter changes issue 42 while I write feedback', async ({ page, factory }) => {
  await review(page).locator('#thread-comment').fill(draft);
  factory.editIssue(true);
  await expect(review(page).locator('.issue-report')).toContainText('Use September');
});
Then('Send back shows the new report and keeps my feedback', async ({ page }) => {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Send back', exact: true }).click();
  await expect(ticket.locator('.issue-report')).toBeFocused();
  await expect(ticket.locator('#thread-comment')).toHaveValue(draft);
});
When('I send the reviewed feedback back to the pair', async ({ page, factory }) => {
  await review(page).getByRole('button', { name: 'Send back', exact: true }).click();
  await expect.poll(() => factory.queuedIssueReport()).toContain('Use September');
});
When('the reporter changes issue 42 while I type my answer', async ({ page, factory }) => {
  const answer = review(page).getByLabel('Your answer', { exact: true });
  await answer.fill(draft);
  factory.editIssue();
  await expect(review(page).locator('.issue-report')).toContainText('Use September', { timeout: 15000 });
  await expect(answer).toBeFocused();
});
When('I press Answer the report gets focus and my draft stays', async ({ page }) => {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Answer', exact: true }).click();
  await expect(ticket.locator('.issue-report')).toBeFocused();
  await expect(ticket.locator('.issue-report')).toContainText('Read the new report.');
  await expect(ticket.getByLabel('Your answer', { exact: true })).toHaveValue(draft);
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: `../bin/pictures/draft${page.viewportSize()?.width}.png`, animations: 'disabled' });
});
When('I send the answer again', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Answer', exact: true }).click();
});
Then('I see the new month beside the question', async ({ page }) => {
  const ticket = review(page);
  await expect(ticket.getByText('Issue changed', { exact: true })).toBeVisible();
  await expect(ticket.getByText('Use September for the date filter.')).toBeVisible();
  await expect(ticket.locator('.issue-report')).not.toContainText('Keep the chosen month.');
  await expect(ticket.getByLabel('Your answer', { exact: true })).toBeVisible();
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: `../bin/pictures/answer${page.viewportSize()?.width}.png`, animations: 'disabled' });
});
Then('the answer is queued with the reviewed September report', async ({ page, factory }) => {
  const ticket = review(page);
  await expect(ticket.getByLabel('Your answer', { exact: true })).toHaveCount(0);
  await expect(ticket.getByText('Queued', { exact: true }).first()).toBeVisible();
  await expect(ticket.getByText('Use the month in the report.', { exact: true }).first()).toBeVisible();
  expect(factory.queuedIssueReport()).toContain('Use September for the date filter.');
  await expect(ticket.getByText('Issue changed', { exact: true })).toHaveCount(0);
});

// Keep selection and repair scenarios independent of the repository fixture.
async function issues(page: Page, refused: boolean) {
  const reports = ['Keep filters after reload', 'Show totals in exports', 'Sort dates newest first'].map((title, index) => ({
    id: 100 - index, number: 42 - index, repository: 'octo/local', title, state: 'open', body: 'A report to read.',
  }));
  if (refused) {
    const status = { available: true, connected: true, projects: [] };
    await page.context().route('**/ui/api/v1/github', route => route.fulfill({ json: status }));
    await page.context().route('**/ui/api/v1/github/token', route => {
      expect(route.request().method()).toBe('POST');
      refused = false;
      return route.fulfill({ json: status });
    });
  }
  await page.route('**/projects/*/github-issues*', async route => {
    if (refused && route.request().method() === 'POST') return route.fulfill({ status: 502, json: { error: { code: 'github_token_refused', message: 'GitHub refused the token.' } } });
    if (route.request().method() === 'GET') return route.fulfill({ json: { issues: reports, repository: 'octo/local', has_more: false } });
    const issue = reports.find(item => item.number === route.request().postDataJSON().number)!;
    const response = await route.fetch({ url: new URL('/ui/api/v1/threads', route.request().url()).href,
      headers: { ...route.request().headers(), 'Idempotency-Key': `journey-${issue.number}` },
      postData: { repository: 'local', task: issue.title, start: false, backlog: true } });
    expect(response.ok()).toBeTruthy();
    await route.fulfill({ json: { ticket: (await response.json()).thread.id } });
  });
}
Given('a project with open GitHub issues', ({ page }) => issues(page, false));
Given('Issue intake already made a ticket for issue 42', async ({ page }) => {
  await page.route('**/projects/*/github-issues*', route => route.fulfill({ json: {
    repository: 'octo/local', has_more: false,
    issues: [{ id: 100, number: 42, title: 'Keep filters after reload', repository: 'octo/local', state: 'open', ticket: 'existing' }],
  } }));
});
Then('issue 42 links to its ticket instead of offering another import', async ({ page }) => {
  await expect(page.getByRole('link', { name: 'Open ticket' })).toHaveAttribute('href', '#request/existing');
  await expect(page.getByLabel('Select #42')).toHaveCount(0);
});
Given('a project whose GitHub token is refused', ({ page }) => issues(page, true));
When('I filter the Board to overdue tickets', async ({ page }) => {
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await choose(page, page.locator('#board-due-filter'), 'Overdue');
  await page.keyboard.press('Escape');
});
When('I open GitHub issues from Backlog', async ({ page }) => {
  await page.getByRole('button', { name: 'Backlog 0' }).click();
  await page.getByRole('button', { name: 'Bring from GitHub' }).click();
});
When('I read the first issue and select two issues', async ({ page }) => {
  await page.getByRole('button', { name: 'Keep filters after reload' }).click();
  await expect(page.getByText('A report to read.')).toBeVisible();
  await expect(page.getByText('0 selected')).toBeVisible();
  await page.getByLabel('Select #42').check();
  await page.getByLabel('Select #41').check();
  await expect(page.locator('.github-picker footer').getByText('2 selected')).toBeVisible();
});
When('I add the selected issues to Backlog', async ({ page }) => {
  await page.getByRole('dialog', { name: 'GitHub issues' }).getByRole('button', { name: 'Add to Backlog' }).click();
});
Then('both GitHub tickets are unassigned in Backlog', async ({ page }) => {
  await expect(page.getByRole('dialog', { name: 'GitHub issues' })).toHaveCount(0);
  const list = page.locator('[data-lane="backlog"] .ticket-stack');
  await expect(list.getByText('Keep filters after reload')).toBeVisible();
  await expect(list.getByText('Show totals in exports')).toBeVisible();
  await expect(list.getByText('Sort dates newest first')).toHaveCount(0);
  await expect(list.getByRole('button', { name: /Assignee: No one/ })).toHaveCount(2);
});
When('I replace the refused token and retry', async ({ page }) => {
  const opened = page.context().waitForEvent('page');
  await page.getByRole('button', { name: 'Replace token' }).click();
  const settings = await opened;
  const field = settings.getByLabel('GitHub token', { exact: true });
  await expect(field).toBeVisible();
  await expect(settings.getByText('Add a repository')).toHaveCount(0);
  await expect(settings.getByRole('button', { name: 'Disconnect' })).toHaveCount(0);
  expect(await settings.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  if (process.env.FACTORY_ISSUE_PICTURES) await settings.screenshot({ path: `../bin/pictures/replace${settings.viewportSize()?.width}.png`, animations: 'disabled' });
  await field.fill('journey-placeholder');
  await settings.getByRole('button', { name: 'Connect', exact: true }).click();
  await expect(settings.getByText(/Connected to GitHub. Next/)).toBeVisible();
  await settings.close();
  const picker = page.getByRole('dialog', { name: 'GitHub issues' });
  await picker.getByText('Try again').click();
  await expect(picker.locator('footer').getByText('2 selected')).toBeVisible();
  await expect(picker.getByLabel('Select #42')).toBeChecked();
  await expect(picker.getByLabel('Select #41')).toBeChecked();
  await picker.getByRole('button', { name: 'Add to Backlog' }).click();
});
Then('I see the refused token and can replace it', async ({ page }) => {
  await expect(page.locator('.github-picker [data-message="error"]')).toHaveText('#42: GitHub refused the token.');
  await expect(page.getByRole('dialog', { name: 'GitHub issues' }).getByRole('button', { name: 'Add to Backlog' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Replace token' })).toBeVisible();
  await expect(page.getByText('No open issues')).toHaveCount(0);
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: `../bin/pictures/refusal${page.viewportSize()?.width}.png`, animations: 'disabled' });
});
