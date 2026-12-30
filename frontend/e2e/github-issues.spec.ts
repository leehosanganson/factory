import { expect, test } from './fixture.js';
import { openProjects, project } from './projects-mock.js';
import { mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const width of [390, 1440]) test(`An agent pick needs the visible report at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  const issue = { title: 'Calendar', body: 'Keep August.', number: 42, state: 'open', version: 'v1', url: 'https://github.com/octo/gadgets/issues/42' };
  const row = { ...todoRow('calendar', issue.title), github_number: issue.number, github_issue: issue };
  const state = await mockTickets(page, [row]);
  const events = await mockEvents(page);
  await signIn(page, info);
  const agent = page.getByRole('menuitemradio', { name: /Codex/ });
  await page.locator('#assignee-calendar').click();
  await agent.click();
  const report = page.locator('.issue-report');
  await expect(report).toContainText('Keep August.');
  expect(state.agentPuts).toHaveLength(0);
  const pick = page.locator('#thread-assignee');
  await pick.click();
  issue.body = 'Use September.';
  issue.version = 'v2';
  await events.send([row.id]);
  await expect(report).toContainText('Use September.');
  await agent.click();
  await expect(report).toBeFocused();
  await expect(report).toContainText('Read the new report.');
  expect(state.agentPuts).toHaveLength(0);
  await pick.click();
  const sent = page.waitForRequest(request => request.url().endsWith('/calendar/agent'));
  await agent.click();
  expect((await sent).postDataJSON()).toMatchObject({ issue_version: 'v2' });
});

test('An oversized issue keeps the last report without offering Start', async ({ page }, info) => {
  const issue = { title: 'Saved report', body: 'Last text', number: 42, state: 'open', version: '', url: 'https://github.com/octo/gadgets/issues/42' };
  const row = { ...todoRow('saved', issue.title), github_issue: issue, github_number: issue.number };
  await mockTickets(page, [row]);
  await signIn(page, info);
  await page.getByText(issue.title, { exact: true }).first().click();
  await expect(page.getByText('Last saved report. Read the full issue on GitHub.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Complete', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
});

test('The project picker distinguishes setup, refusal and an empty list', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery'])], address: '#project/p1', role: 'operator' });
  let attempt = 0;
  await page.route('**/projects/bakery/github-issues*', route => {
    attempt++;
    if (attempt === 1) return route.fulfill({ status: 409, json: { error: { code: 'github_not_connected', message: 'Connection needed' } } });
    if (attempt === 2) return route.fulfill({ status: 502, json: { error: { code: 'github_token_refused', message: 'GitHub refused the token.' } } });
    return route.fulfill({ json: { repository: 'octo/bakery', issues: [], has_more: false } });
  });
  await page.getByRole('button', { name: 'GitHub issues' }).click();
  const picker = page.getByRole('dialog', { name: 'GitHub issues' });
  await expect(picker.getByRole('button', { name: 'Connect GitHub' })).toBeVisible();
  await picker.getByText('Try again').click();
  await expect(picker.getByRole('button', { name: 'Replace token' })).toBeVisible();
  await picker.getByText('Try again').click();
  await expect(picker.getByText('No open issues')).toBeVisible();
  await expect(picker.getByText('Refresh')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'GitHub issues' })).toBeFocused();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('Retry keeps a missing issue visible until explicitly deselected', async ({ page }) => {
  await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery'])], address: '#project/p1', role: 'operator' });
  await page.setViewportSize({ width: 390, height: 844 });
  let closed = false;
  await page.route('**/projects/bakery/github-issues*', route => {
    if (route.request().method() === 'POST') {
      closed = true;
      return route.fulfill({ status: 409, json: { error: { code: 'issue_changed', message: 'Issue closed or unavailable' } } });
    }
    const issues = (closed ? [2] : [1, 2]).map(id => ({ repository: 'octo/bakery', number: id, title: 'Report ' + id, id }));
    return route.fulfill({ json: { repository: 'octo/bakery', issues, has_more: false } });
  });
  await page.getByRole('button', { name: 'GitHub issues' }).click();
  const picker = page.getByRole('dialog', { name: 'GitHub issues' });
  await picker.getByLabel('Select #1').check();
  await picker.getByLabel('Select #2').check();
  await picker.getByText('Add to Backlog').click();
  await expect(picker.getByText('#1: Issue closed or unavailable')).toBeVisible();
  const missing = picker.locator('.issue-row').filter({ hasText: 'Report 1' });
  await expect(missing.getByText('Not added')).toBeVisible();
  await expect(picker.getByText('Not added')).toHaveCount(1);
  if (process.env.FACTORY_ISSUE_PICTURES) await page.screenshot({ path: '../bin/pictures/failed390.png', animations: 'disabled' });
  await picker.getByText('Try again').click();
  await expect(picker.getByText('Try again')).toHaveCount(0);
  await expect(missing.getByText('Not added')).toBeVisible();
  await expect(picker.getByLabel('Select #1')).toBeChecked();
  await picker.getByLabel('Select #1').uncheck();
  await expect(picker.locator('footer').getByText('1 selected')).toBeVisible();
});

for (const width of [390, 820, 1024, 1440]) test(`Choose GitHub issues across pages at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: width === 1024 ? 768 : 844 });
  const state = await mockTickets(page, [todoRow('todo', 'Local ticket', { backlog: false })]);
  const repository = 'octo/fixture';
  const issues = ['Keep filters after reload', 'Show totals in exports', 'Sort dates newest first', 'Restore keyboard shortcuts', 'x'.repeat(140)].map((title, i) => ({
    id: 100 - i, number: 42 - i, repository, title, version: 'v1', body: 'Read **this report**. <script>alert(1)</script>', state: 'open', url: `https://github.com/${repository}/issues/${42 - i}`,
  }));
  const imported: number[] = [];
  await page.route('**/projects/*/github-issues*', async route => {
    const req = route.request();
    if (req.method() === 'GET') {
      const first = new URL(req.url()).searchParams.get('page') === '1';
      return route.fulfill({ json: { repository, has_more: first, issues: (first ? issues.slice(0, 1) : issues.slice(1)).map(issue => ({ ...issue, ticket: imported.includes(issue.number) ? `id-${issue.number}` : undefined })) } });
    }
    const issue = issues.find(item => item.number === req.postDataJSON().number)!;
    expect(req.postDataJSON()).toEqual({ number: issue.number, repository, id: issue.id });
    imported.push(issue.number);
    const ticket = `id-${issue.number}`;
    state.rows.push({ ...todoRow(ticket, issue.title, { backlog: true }), ...{ github_issue: issue, github_number: issue.number } });
    return route.fulfill({ json: { ticket } });
  });
  await page.route('**/threads/id-*/entries?*', route => route.fulfill({ json: { entries: [] } }));
  await page.route('**/threads/id-42', async route => {
    const thread = state.rows.find(row => row.id === 'id-42');
    const criteria = ['Keep filters', 'Check on phone'].map((text, index) => ({ id: 'github-' + index, revision: 1, checked: !index, text }));
    return route.fulfill({ json: { thread, criteria, jobs: [] } });
  });
  await signIn(page, info);
  if (width === 1440) {
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    await page.locator('#board-owner-filter').click();
    await page.getByRole('option', { name: 'Me', exact: true }).click();
    await page.locator('#board-due-filter').click();
    await page.getByRole('option', { name: 'Overdue', exact: true }).click();
    await page.keyboard.press('Escape');
  }
  await page.getByRole('button', { name: 'Backlog 0' }).click();
  await page.getByRole('button', { name: 'Bring from GitHub' }).click();
  const picker = page.getByRole('dialog', { name: 'GitHub issues' });
  const read = picker.getByRole('button', { name: issues[0].title });
  await read.click();
  await expect(picker.getByText('this report')).toBeVisible();
  await expect(picker.locator('script')).toHaveCount(0);
  await expect(picker.getByText('0 selected')).toBeVisible();
  await read.click();
  await picker.getByLabel('Select #42').check();
  await picker.getByRole('button', { name: 'Load more' }).click();
  await picker.getByLabel('Select #41').check();
  await expect(picker.locator('footer').getByText('2 selected')).toBeVisible();
  expect(await picker.locator('.issue-scroll').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  const picture = async (name: string) => { if (process.env.FACTORY_ISSUE_PICTURES && info.repeatEachIndex === 0) for (const colorScheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme });
    await page.screenshot({ path: `../bin/pictures/${colorScheme === 'dark' ? 'dark-' : ''}${name}${width}.png`, animations: 'disabled' });
  } };
  await picture('pick');
  await picker.getByRole('button', { name: 'Add to Backlog' }).click();
  const list = page.locator('[data-lane="backlog"]');
  await expect(list.getByText('GitHub #42')).toBeVisible();
  await expect(list.getByText('GitHub #41')).toBeVisible();
  await expect(list.getByText(issues[2].title)).toHaveCount(0);
  expect(imported).toEqual([42, 41]);
  expect(state.agentPuts).toHaveLength(0);
  await picture('land');
  await list.getByRole('button', { name: 'GitHub issues' }).click();
  await expect(picker.getByRole('link', { name: 'Open ticket' })).toHaveAttribute('href', '#request/id-42');
  await picker.getByRole('link', { name: 'Open ticket' }).click();
  await expect(page.getByRole('link', { name: 'Edit on GitHub' })).toHaveAttribute('href', issues[0].url);
  await expect(page.getByRole('link', { name: 'GitHub #42' })).toBeVisible();
  await expect(page.getByRole('dialog', { name: 'Backlog', exact: true })).toHaveCount(0);
  await expect(page.getByText('Check on phone')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Edit on GitHub' })).toHaveCSS('text-decoration-line', 'none');
  await picture('read');
});
