import { expect, test, type Page, type Route } from './fixture.js';
import { openReview, requestID, result, review, savedNotes } from './review-mock.js';
import { card, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

const title = 'Keep drafts after a reload';
const agents = [{ name: 'builder', label: 'Builder', ready: true }, { name: 'tester', label: 'Tester', ready: true }];
const criteria = ['Reload restores the draft', 'Sending clears the draft'].map((text, i) => ({ id: `line${i}`, text, checked: false, revision: 1 }));
const pair = { builder: 'Builder', checker: 'Tester' };
const build = { ...pair, job_id: 'one', agent: 'Builder', kind: 'build', round: 1, state: 'succeeded' };
const check = { ...build, job_id: 'two', agent: 'Tester', kind: 'check' };
const fix = { ...build, job_id: 'three', round: 2 };
const recheck = { ...check, job_id: 'four', round: 2 };
const report = (good: boolean) => ({ answer: good ? 'good' : 'needs_changes', results: criteria.map(({ id, revision }, index) => ({ id, revision, passed: !index || good, proof: !index ? 'Same text after three reloads.' : good ? 'Empty after sending and reloading.' : 'Sent text returned after reload.' })) });
const rejected = { ...check, report: report(false) };
const passed = { ...recheck, report: report(true) };
const choice = (page: Page) => review(page).getByRole('region', { name: 'Decision' });
async function open(page: Page, steps: (typeof build & { report?: ReturnType<typeof report>; wait_reason?: string })[], status = 'in_progress') {
  const question = steps.filter(step => step.report).length === 3 ? 'Three checks asked for changes. What should we do next?' : 'Two checks asked for changes. What should we do next?';
  const jobs = steps.map(({ job_id, agent, state }, i) => result({ id: job_id, agent, status: state, specification: { repository: 'site', task: `${title}\nKeep unsent comments in this browser.` }, changes: undefined, pull_request: undefined, reply: state === 'succeeded' ? ['Drafts survive a reload.', 'Check finished.', 'Fixed: clear the draft on send.', 'Checked again.'][i] : undefined, awaiting_answer: status === 'needs_answer' && i === steps.length - 1 ? { question } : undefined }));
  const last = steps.at(-1)!;
  const paired = last.builder !== '@skip' && (!!last.report || ['failed', 'canceled'].includes(last.state));
  const review = { latest_id: last.job_id, job_id: last.report?.answer === 'good' ? (last.builder === '@skip' ? last : steps.at(-2))?.job_id : undefined, paired, send_back: paired, take_over: paired && status === 'needs_answer' };
  return openReview(page, { thread: { steps, title, status, mine: true, review }, jobs, criteria });
}
async function picture(page: Page, name: string) {
  if (process.env.STEP_PICTURES && !test.info().repeatEachIndex && !/^(01|10)-/.test(name)) {
    await page.evaluate(() => document.fonts.ready);
    if (name === '08-disagreement' && page.viewportSize()!.width !== 1440) return;
    const size = page.viewportSize()!;
    for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) {
      await page.setViewportSize({ width, height });
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await page.screenshot({ path: `../bin/pictures/${name}-${width}-${colorScheme}.png`, animations: 'disabled' });
      }
    }
    await page.setViewportSize(size);
  }
}

test('choose a different checker, require criteria and start both once', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const state = await mockTickets(page, [], 'alice', agents, ['local', 'fixture']);
  await signIn(page, info);
  await page.locator('#new-request').click();
  await page.getByLabel('Ticket title', { exact: true }).fill(title);
  await page.getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Builder' }).click();
  await expect(page.getByRole('button', { name: 'Check: Skip check' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Add success criteria' }).click();
  await page.getByLabel('Success criteria', { exact: true }).fill(criteria.map(row => row.text).join('\n'));
  await page.getByRole('button', { name: 'Check: Skip check' }).click();
  await expect(page.getByRole('menuitemradio', { name: 'Builder' })).toHaveCount(0);
  const tester = page.getByRole('menuitemradio', { name: 'Tester' });
  const name = tester.locator('.assignee-option-name');
  await expect(name).toBeInViewport({ ratio: 1 });
  expect(await name.evaluate(node => {
    const range = document.createRange();
    range.selectNodeContents(node);
    return range.getClientRects().length;
  })).toBe(1);
  if (process.env.STEP_PICTURES && !info.repeatEachIndex) await page.screenshot({ path: '../bin/pictures/menu-computer.png', animations: 'disabled' });
  await tester.click();
  const start = page.getByRole('button', { name: 'Start now', exact: true });
  await picture(page, '01-new');
  const put = page.waitForRequest(request => request.url().endsWith('/agent') && request.method() === 'PUT');
  await start.click();
  const sent = await put;
  expect(sent.postDataJSON()).toEqual({ agent: 'builder', checker: 'tester', shown: { agent: '', owner: '', step: '', revision: 0 } });
  expect(sent.headers()['idempotency-key']).toBeTruthy();
  expect(state.created).toHaveLength(1);
  expect(state.created[0].repository).toBe('fixture');
  await expect.poll(() => state.agentPuts.length).toBe(1);
});

for (const repositories of [['local', 'fixture'], ['local', 'fixture', 'site']]) test(`project choice: ${repositories.length - 1} own projects`, async ({ page }, info) => {
  const state = await mockTickets(page, [], 'alice', [agents[0]], repositories);
  await signIn(page, info);
  await page.locator('#new-request').click();
  await page.getByLabel('Ticket title', { exact: true }).fill(title);
  const start = page.getByRole('button', { name: 'Start now', exact: true });
  if (repositories.length > 2) return expect(start).toBeDisabled();
  await start.click();
  await expect.poll(() => state.created[0]?.repository).toBe('fixture');
});

test('hand-off entries omit the repeated title but keep text, files and pictures', async ({ page }) => {
  const entries = [title, `${title}\n  `, `${title}\nCheck this`, '[Plan](plan.pdf)', '![Garden](garden.png)'].map((body, i) => ({
    id: `start-${i}`, kind: 'request', job_id: i ? 'two' : 'one', author: 'alice', author_kind: 'person', body, created_at: '2026-12-21T10:00:00Z',
  }));
  await openReview(page, { thread: { title }, jobs: [result({ id: 'one' }), result({ id: 'two' })], entries });
  const requests = review(page).locator('[data-kind=request]');
  await expect(requests).toHaveCount(3);
  await expect(requests.filter({ hasText: 'Check this' })).toHaveCount(1);
  await expect(requests.filter({ hasText: 'Plan' })).toHaveCount(1);
});

test('sending a pass back leaves the criteria open and the previous proof in the discussion', async ({ page }) => {
  await open(page, [build, { ...check, report: report(true) }, { ...build, job_id: 'sent-back', state: 'running' }]);
  for (const row of criteria) await expect(review(page).getByRole('checkbox', { name: row.text })).not.toBeChecked();
  await expect(review(page).locator('.success-criteria')).not.toContainText('Passed');
  await expect(review(page).locator('.thread-block').getByText(/Empty after sending/)).toBeVisible();
});

for (const [i, steps, phase] of [
  [2, [build], 'Building'], [3, [build, check], 'Checking'], [4, [build, rejected, fix], '1 of 2 met · Correction 1'], [5, [build, rejected, fix, recheck], 'Checking again'],
] as const) test(`current turn: ${phase}`, async ({ page }) => {
  const active = steps.map((item, n) => n === steps.length - 1 ? { ...item, state: 'running' } : item);
  await open(page, active);
  await expect(review(page).getByText(phase, { exact: true })).toBeVisible();
  await expect(review(page).locator('[aria-current=step]')).toContainText(active.at(-1)!.agent);
  await expect(choice(page)).toHaveCount(0);
  if (i >= 4) {
    await expect(review(page).locator('.success-criteria .step-proof')).toHaveCount(0);
    await expect(review(page).locator('.thread-block').getByText(/Sent text returned/)).toBeVisible();
  }
  await expect(review(page).locator('.thread-block[data-status=running]')).toHaveCount(0);
  await picture(page, `0${i}-turn`);
});

test('a new series does not borrow the previous count', async ({ page }) => {
  await open(page, [build, rejected, { ...build, job_id: 'new' }, { ...fix, job_id: 'next', state: 'running' }]);
  await expect(review(page).locator('.ticket-steps')).toContainText('Correction 1');
  await expect(review(page).locator('.ticket-steps')).not.toContainText('1 of 2 met');
});

test('five corrections used on both lines', async ({ page }) => {
  await open(page, [build, rejected, { ...fix, round: 6 }, { ...recheck, round: 6, report: report(false) }], 'needs_answer');
  await expect(choice(page)).toContainText('Five corrections used');
  await expect(review(page).locator('.ticket-steps')).toContainText('Five corrections used');
});

test('a new plan keeps the last count and shows the correction number', async ({ page }) => {
  await open(page, [build, rejected, fix, { ...recheck, report: report(false) }, { ...fix, job_id: 'five', state: 'running', round: 3 }]);
  await expect(review(page).locator('.ticket-steps')).toContainText('1 of 2 met · Correction 2');
  await expect(review(page).getByRole('checkbox', { name: criteria[0].text })).toBeChecked();
  await expect(review(page).getByRole('checkbox', { name: criteria[1].text })).not.toBeChecked();
  await expect(choice(page)).toHaveCount(0);
});

test('phone keeps the turn under the status and tools', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const mock = await open(page, [build, { ...check, state: 'running' }]);
  for (const status of ['in_progress', 'done', 'approved']) {
    if (status === 'done') {
      mock.thread.steps = [build, { ...check, report: report(true) }];
      mock.thread.status = 'done';
      mock.jobs[1].status = 'succeeded';
      await page.reload();
    }
    if (status === 'approved') {
      mock.thread.completed_at = '2026-12-21T11:00:00Z';
      await page.reload();
    }
    const line = await review(page).locator('.ticket-steps').boundingBox();
    const heading = await review(page).locator('[data-current-thread]').boundingBox();
    const state = await review(page).locator('.ticket-state').boundingBox();
    const tools = await review(page).locator('.ticket-tools').boundingBox();
    expect(line!.y).toBeGreaterThanOrEqual(state!.y + state!.height);
    expect(line!.x).toBe(heading!.x);
    expect(tools!.y).toBeLessThan(state!.y + state!.height);
  }
});

test('approve a passing check without a build only when offered', async ({ page }) => {
  const mock = await open(page, [{ ...check, builder: '@skip', report: report(true) }], 'done');
  mock.thread.step_turn = 'nobody';
  await page.reload();
  const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
  await expect(approve).toHaveCount(0);
  mock.jobs[0].can_accept = true;
  await page.reload();
  await expect(review(page).getByRole('button', { name: 'Start again' })).toHaveCount(0);
  await approve.click({ timeout: 5000 });
  await expect.poll(() => mock.merges).toBe(1);
});

test('only the offered result and actions survive a skipped retry', async ({ page }) => {
  const mock = await open(page, [build, { ...check, report: report(true) }], 'done');
  mock.thread.step_turn = 'nobody';
  mock.thread.review = { job_id: 'one', latest_id: 'two' };
  mock.jobs[0].can_accept = true;
  await page.reload();
  await expect(choice(page).getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Send back' })).toHaveCount(0);
  const sent = page.waitForRequest(req => req.url().endsWith('/merge'));
  await choice(page).getByRole('button', { name: 'Approve', exact: true }).click({ timeout: 5000 });
  expect((await sent).headers()['if-match']).toBe('"two"');
});

test('Update targets the build after a passing Check', async ({ page }) => {
  const mock = await open(page, [build, { ...check, report: report(true) }], 'done');
  mock.jobs[0].pull_request = { url: 'https://github.com/example/site/pull/42', number: 42, update: true, review: { state: 'waiting', behind: true } };
  await page.reload();
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
  const post = page.waitForRequest(req => req.url().endsWith('/jobs') && req.method() === 'POST');
  await page.route('**/threads/*/jobs', route => route.fulfill({ json: { job: { id: 'three' } } }));
  await choice(page).getByRole('button', { name: 'Update', exact: true }).click();
  expect((await post).postDataJSON().update_of).toBe('one');
  expect((await post).headers()['idempotency-key']).toBe('update-two');
  expect(mock.merges).toBe(0);
});

test('paired approval asks about the builder checks and destination', async ({ page }) => {
  const mock = await open(page, [build, { ...check, report: report(true) }], 'done');
  mock.jobs[0].pull_request = { url: 'https://github.com/example/site/pull/42', number: 42, can_merge: true, review: { state: 'waiting', base: 'main' } };
  mock.jobs[0].verification = { checks: [{ name: 'tests', outcome: 'failed' }] };
  await page.reload();
  await choice(page).getByRole('button', { name: 'Approve' }).click();
  await expect(choice(page)).toContainText('1 of 1 failed.');
  await expect(choice(page)).toContainText('merged into main');
  expect(mock.merges).toBe(0);
  await picture(page, '11-confirm');
});

test('paired approval warns of missing checks, unsent notes and another open branch', async ({ page }) => {
  await savedNotes(page, [{ path: 'README.md', line: 1, text: 'Use make run to start.', note: 'Once is enough.' }]);
  const steps = [{ ...build, job_id: 'run-1' }, { ...check, report: report(true) }];
  const folder = { project: 'site', branch: 'factory/x', can_approve: true, other_branch: { open: 'other', expected: 'main' } };
  const jobs = [result({ pull_request: undefined, folder_result: folder, verification: { checks: [] } }), result({ id: 'two', pull_request: undefined, changes: undefined })];
  const mock = await openReview(page, { thread: { steps, title, mine: true, review: { job_id: 'run-1', latest_id: 'two', paired: true, send_back: true } }, criteria, jobs });
  await choice(page).getByRole('button', { name: 'Approve' }).click();
  const question = choice(page).getByRole('group', { name: 'Approve anyway?' });
  await expect(question).toContainText('No tests or checks ran');
  await expect(question).toContainText('Your note was not sent');
  await expect(question).toContainText('the change is added to other');
  expect(mock.merges).toBe(0);
  await page.keyboard.press('Escape');
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toBeFocused();
});

for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) for (const colorScheme of ['light', 'dark'] as const) {
  test(`names stay aligned at ${width} ${colorScheme}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme });
    const mock = await open(page, [build, rejected, fix, { ...recheck, report: report(false) }], 'needs_answer');
    const facts = review(page).locator('.ticket-facts');
    const line = facts.locator('.ticket-steps');
    const state = facts.locator('.ticket-state');
    const face = facts.locator('.turn-face');
    await expect(face).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    const box = (await state.boundingBox())!;
    expect((await face.boundingBox())!.y).toBeLessThan(box.y + box.height);
    await expect(line).toContainText('Needs changes · Correction 1');
    const top = (await line.boundingBox())!.y;
    for (const status of ['in_progress', 'done', 'approved']) {
      mock.thread.status = status === 'in_progress' ? status : 'done';
      mock.jobs[3].awaiting_answer = undefined;
      mock.jobs[3].status = status === 'in_progress' ? 'running' : 'succeeded';
      mock.thread.steps = [build, rejected, fix, status === 'in_progress' ? { ...recheck, state: 'running' } : passed];
      if (status === 'approved') mock.thread.completed_at = '2026-12-21T11:00:00Z';
      await page.reload();
      await expect(line).toBeVisible();
      await page.evaluate(() => document.fonts.ready);
      expect.soft((await line.boundingBox())!.y, status).toBe(top);
    }
  });
}

test('replacement keeps the assignment from before a refresh through Send back', async ({ page }) => {
  await mockTickets(page, [], 'alice', [...agents, { name: 'auditor', label: 'Auditor', ready: true }]);
  const events = await mockEvents(page);
  const mock = await open(page, [{ ...build, builder: 'builder' }, { ...check, builder: 'builder', checker: 'tester', state: 'failed' }], 'done');
  await choice(page).getByRole('button', { name: 'Check: Tester' }).click();
  Object.assign(mock.thread, { owner: 'bob', owner_name: 'Bob Lee', owner_revision: 7, updated_at: new Date().toISOString() });
  await events.send([requestID]);
  await expect(review(page).getByRole('list', { name: 'Ticket steps' })).toContainText('Bob Lee');
  await page.getByRole('menuitemradio', { name: 'Auditor' }).click();
  await page.route('**/threads/*/agent', route => route.fulfill({ status: 409, json: { error: { code: 'step_changed', message: 'The step changed.' } } }));
  const put = page.waitForRequest('**/threads/*/agent');
  await choice(page).getByRole('button', { name: 'Send back' }).click();
  expect((await put).postDataJSON().shown).toEqual({ owner: '', agent: '', step: '', revision: 0 });
  await expect(choice(page)).toContainText('The step changed.');
});

test('replace deleted agent before sending a failed check back', async ({ page }) => {
  await mockTickets(page, [], 'alice', [agents[0], { name: 'auditor', label: 'Auditor', ready: true }]);
  await open(page, [{ ...build, builder: 'builder' }, { ...check, builder: 'builder', checker: 'tester', state: 'failed' }], 'done');
  const send = choice(page).getByRole('button', { name: 'Send back' });
  await expect(send).toBeDisabled();
  const trigger = choice(page).getByRole('button', { name: 'Check: Choose agent' });
  await expect(trigger.locator('[data-face]')).toHaveCount(0);
  await expect(choice(page).locator('.step-pickers')).toHaveCSS('border-top-width', '0px');
  for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await trigger.click();
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      const option = page.getByRole('menuitemradio', { name: 'Auditor' });
      await expect(option).toBeInViewport({ ratio: 1 });
      await expect(page.getByRole('menuitemradio')).toHaveCount(1);
      await expect(option).toHaveAttribute('aria-checked', 'false');
      if (process.env.STEP_PICTURES && !test.info().repeatEachIndex) await page.screenshot({ path: `../bin/pictures/12-replace-${width}-${colorScheme}.png`, animations: 'disabled' });
    }
    if (width !== 390) await page.keyboard.press('Escape');
  }
  await page.getByRole('menuitemradio', { name: 'Auditor' }).click();
  await page.route('**/threads/*/agent', route => route.fulfill({ json: {} }));
  const put = page.waitForRequest(request => request.url().endsWith('/agent') && request.method() === 'PUT');
  await send.click();
  expect((await put).postDataJSON()).toEqual({ agent: 'builder', checker: 'auditor', shown: expect.objectContaining({ step: '' }) });
});

test('proof survives reload; merge the checked run once', async ({ page }) => {
  const mock = await open(page, [build, rejected, fix, passed], 'done');
  mock.jobs[2].pull_request = { url: 'https://github.com/example/site/pull/42', number: 42, can_merge: true, review: { state: 'waiting', base: 'main' } };
  await page.reload();
  await expect(review(page).getByText(/Empty after sending/)).toBeVisible();
  await expect(review(page).getByRole('region', { name: 'Success criteria' }).getByText('2 of 2')).toBeVisible();
  for (const row of criteria) await expect(review(page).getByRole('checkbox', { name: row.text })).toBeChecked();
  await expect(review(page).getByText(/Sent text returned/)).toBeHidden();
  await expect(review(page).getByText('Good', { exact: true })).toHaveCount(0);
  await expect(review(page).getByText('No files were changed.')).toHaveCount(0);
  await expect(review(page).getByText('Drafts survive a reload.')).toBeHidden();
  await picture(page, '06-approval');
  await page.route(`**/threads/${requestID}/merge`, route => {
    expect(route.request().headers()['factory-expected-base']).toBe('main');
    mock.merges++;
    expect(route.request().headers()['if-match']).toBe('"four"');
    mock.thread.review = { latest_id: 'four' };
    mock.thread.completed_at = '2026-12-21T11:00:00Z';
    return route.fulfill({ json: { merged: true } });
  });
  await choice(page).getByRole('button', { name: 'Approve' }).click();
  await expect(choice(page)).toHaveCount(0);
  await expect(review(page).getByText(/Empty after sending/)).toBeVisible();
  expect(mock.merges).toBe(1);
  await picture(page, '07-approved');
});

for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) test(`disagreement at ${width}: both rounds, take over or explicitly restart`, async ({ page }) => {
  await page.setViewportSize({ width, height });
  await page.emulateMedia({ colorScheme: width === 390 || width === 1180 ? 'dark' : 'light' });
  await mockTickets(page, [], 'alice', agents);
  const second = report(false);
  second.results[1].proof = 'Still fails in a fresh tab.';
  await open(page, [build, rejected, fix, { ...recheck, builder: 'builder', checker: 'tester', report: second }], 'needs_answer');
  const line = review(page).locator('[data-line=line1]');
  await expect(line).toContainText('Sent text returned after reload.');
  await expect(line).toContainText('Still fails in a fresh tab.');
  await expect(choice(page).getByRole('button', { name: 'Take over' })).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
  await picture(page, '08-disagreement');
  await line.getByText('First check', { exact: true }).click();
  await expect(line.getByText(/Sent text returned/)).toBeVisible();
  await expect(review(page).getByText(/Sent text returned/)).toHaveCount(1);
  await page.route('**/threads/*/agent', route => route.fulfill({ status: 409, json: { message: 'A newer run started.' } }));
  await choice(page).getByRole('button', { name: 'Send back' }).click();
  await expect(choice(page)).toContainText('A newer run started.');
});

test('a manually requested third check returns to the person with its own proof', async ({ page }) => {
  const third = { ...recheck, round: 3, new_plan: true, job_id: 'six', report: report(false) };
  third.report.results[1].proof = 'Still fails after another build.';
  await open(page, [build, rejected, fix, { ...recheck, report: report(false) }, { ...fix, job_id: 'five', round: 3 }, third], 'needs_answer');
  await expect(review(page).locator('[data-line=line1]')).toContainText('Correction 2 · Needs changes · Still fails after another build.');
  await expect(choice(page)).toContainText('New plan failed · Correction 2');
  await expect(choice(page).getByRole('button', { name: 'Take over' })).toBeVisible();
  for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await expect(review(page).locator('.ticket-steps')).toContainText('New plan failed · Correction 2');
      await expect(review(page).getByText(/Three checks asked for changes/)).toBeVisible();
    }
  }
  const earlierCheck = review(page).locator('[data-row="job:four"]');
  await expect(earlierCheck).toHaveCount(0);
  await review(page).getByRole('button', { name: /Show \d+ earlier/ }).click();
  await expect(earlierCheck).toBeVisible();
  await picture(page, '13-extra');
});

test('take over a disagreement after the checker was removed', async ({ page }) => {
  await mockTickets(page, [], 'alice', [agents[0], { name: 'auditor', label: 'Auditor', ready: true }]);
  const mock = await open(page, [build, rejected, fix, { ...recheck, builder: 'builder', checker: 'tester', report: report(false) }], 'needs_answer');
  await expect(choice(page).getByRole('button', { name: 'Build: Builder' })).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Check: Choose agent' })).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Send back' })).toBeDisabled();
  await page.route('**/threads/*/owner', route => {
    mock.thread.owner = route.request().postDataJSON().owner;
    mock.thread.owner_mine = true;
    return route.fulfill({ json: { owner: mock.thread.owner, owner_mine: true } });
  });
  await expect(choice(page).getByRole('button', { name: 'Take over' })).toBeEnabled();
  await choice(page).getByRole('button', { name: 'Take over' }).click();
  await expect.poll(() => mock.thread.owner).toBe('alice');
});

test('take over a disagreement without queuing another agent', async ({ page }) => {
  const mock = await open(page, [build, rejected, fix, { ...recheck, report: report(false) }], 'needs_answer');
  let started = false;
  await page.route('**/threads/*/agent', route => { started = true; return route.abort(); });
  await page.route('**/threads/*/owner', route => {
    const { owner } = route.request().postDataJSON();
    expect(owner).toBeTruthy();
    mock.thread.owner = owner;
    mock.thread.owner_mine = true;
    return route.fulfill({ json: { owner, owner_mine: true } });
  });
  await choice(page).getByRole('button', { name: 'Take over' }).click();
  await expect.poll(() => mock.thread.owner_mine).toBe(true);
  expect(started).toBe(false);
  expect(mock.merges).toBe(0);
});

for (const mode of ['paired', 'standalone', 'empty']) test('recheck stale proof: ' + mode, async ({ page }) => {
  const stale = { ...check, report: { ...report(true), stale: true } };
  const steps = mode === 'standalone' ? [{ ...stale, builder: '@skip' }] : [build, stale];
  const jobs = steps.map(step => result({ id: step.job_id, agent: step.agent, specification: undefined, pull_request: undefined, changes: undefined }));
  const paired = mode === 'paired';
  const mock = await openReview(page, { jobs, criteria: mode === 'empty' ? [] : criteria, thread: { steps, title, status: 'done', mine: true, owner_mine: true, step_turn: 'nobody', review: { restart: true, paired, send_back: paired, comment_back: mode === 'empty' } } });
  const ticket = review(page);
  await expect(ticket.getByRole('button', { name: 'Check again' })).toHaveCount(mode === 'empty' ? 0 : 1);
  await expect(ticket.getByRole('button', { name: 'Approve', exact: true })).toHaveCount(0);
  await expect(choice(page).getByRole('button', { name: 'Send back' })).toHaveCount(paired ? 1 : 0);
  if (mode === 'empty') {
    await ticket.getByRole('textbox', { name: 'Add a comment' }).fill('Fix the title');
    await ticket.getByRole('button', { name: 'Send back' }).click();
    await expect.poll(() => mock.bodies).toEqual(['Fix the title']);
  } else {
    const request = page.waitForRequest('**/threads/' + requestID + '/jobs');
    await ticket.getByRole('button', { name: 'Check again' }).click();
    expect((await request).method()).toBe('POST');
  }
});

test('stale or long proof does not grant approval', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const old = report(true);
  old.results[0].revision = 2;
  old.results[0].proof = 'x'.repeat(400);
  await open(page, [build, { ...check, report: old }], 'done');
  await expect(review(page).getByText('Check out of date')).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
  expect(await review(page).evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
});

test('a lost start answer retries the same ticket and pair', async ({ page }, info) => {
  const attempts: string[] = [];
  const starts: string[] = [];
  await mockTickets(page, [], 'alice', agents);
  await page.route('**/ui/api/v1/threads', route => {
    attempts.push(route.request().headers()['idempotency-key']);
    expect(route.request().postDataJSON()).toMatchObject({ start: false, criteria: ['Works'] });
    return route.fulfill({ json: { thread: todoRow('saved', title) } });
  });
  await page.route('**/threads/saved/agent', route => {
    starts.push(route.request().headers()['idempotency-key']);
    return route.abort();
  });
  await signIn(page, info);
  await page.locator('#new-request').click();
  await page.getByLabel('Ticket title', { exact: true }).fill(title);
  await page.getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Builder' }).click();
  await page.getByRole('button', { name: 'Add success criteria' }).click();
  await page.getByLabel('Success criteria', { exact: true }).fill('Works');
  await page.getByRole('button', { name: 'Check: Skip check' }).click();
  await page.getByRole('menuitemradio', { name: 'Tester' }).click();
  await page.getByRole('button', { name: 'Start now', exact: true }).click();
  await expect(page.getByText(/Ticket saved. Could not confirm/).first()).toBeVisible();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => starts.length).toBe(2);
  expect(starts[0]).toBe(starts[1]);
  expect(attempts).toEqual([attempts[0], attempts[0]]);
});

test('a checker does not come back for another assignee', async ({ page }, info) => {
  await mockTickets(page, [], 'alice', agents);
  await signIn(page, info);
  await page.locator('#new-request').click();
  await page.getByLabel('Ticket title', { exact: true }).fill('Plan the beds');
  const pick = async (name: string | RegExp) => {
    await page.locator('#draft-assignee').click();
    await page.getByRole('menuitemradio', { name }).click();
  };
  await pick('Builder');
  await page.getByRole('button', { name: 'Add success criteria' }).click();
  const criteria = page.getByLabel('Success criteria', { exact: true });
  await criteria.fill('Works');
  await page.getByRole('button', { name: 'Check: Skip check' }).click();
  await page.getByRole('menuitemradio', { name: 'Tester' }).click();
  await criteria.fill('');
  await pick(/^Any agent/);
  await criteria.fill('Works');
  await expect(page.getByText('Choose two different agents.')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Start now', exact: true })).toBeEnabled();
});

for (const state of ['failed', 'canceled']) test(`a ${state} check is not a pass`, async ({ page }) => {
  await open(page, [build, { ...check, state }], 'done');
  await expect(choice(page).getByRole('button', { name: 'Send back' })).toBeVisible();
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
});

test('refused merge keeps the decision and shows the reason', async ({ page }) => {
  const mock = await open(page, [build, { ...check, report: report(true) }], 'done');
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toHaveCount(0);
  mock.jobs[0].pull_request = { url: 'https://github.com/example/site/pull/42', number: 42, can_merge: true };
  await page.reload();
  await page.route('**/threads/*/merge', route => route.fulfill({ status: 409, json: { error: { code: 'checks_failed', message: 'Checks failed on GitHub.' } } }));
  await choice(page).getByRole('button', { name: 'Approve' }).click();
  await expect(choice(page)).toContainText('Checks failed on GitHub.');
  await expect(choice(page).getByRole('button', { name: 'Approve' })).toBeEnabled();
});

test('the checker starts before the change arrives', async ({ page }) => {
  await open(page, [{ ...build, state: 'running' }]);
  await page.route('**/threads/*/agent', route => {
    expect(route.request().postDataJSON()).toEqual({ agent: '', shown: expect.any(Object), step: { job_id: 'one', previous: 'Tester', kind: 'check', action: 'skip' } });
    return route.fulfill({ status: 409, json: { error: { code: 'step_changed', message: 'The step changed. Refresh the ticket.' } } });
  });
  const next = review(page).getByRole('button', { name: 'Check: Tester' });
  await next.press('ArrowDown');
  await expect(page.getByRole('menuitemradio', { name: 'Take it myself' })).toBeVisible();
  await page.getByRole('menuitemradio', { name: 'Skip step' }).click();
  await expect(review(page).getByText('The step changed. Refresh the ticket.')).toBeVisible();
  await expect(next).toBeEnabled();
});

for (const previous of ['succeeded', 'canceled']) test(`take a queued check after a ${previous} run and complete the ticket`, async ({ page }) => {
  const mock = await open(page, [{ ...build, state: previous }, { ...check, state: 'queued' }]);
  await page.route(`**/threads/${requestID}/agent`, route => {
    expect(route.request().postDataJSON().step).toEqual({ action: 'take', job_id: 'two', kind: 'check', previous: 'Tester' });
    mock.jobs.pop();
    Object.assign(mock.thread, { step_turn: 'person', state: 'working', status: 'todo', started_at: '2026-12-21T10:05:00Z', owner_mine: true, steps: [{ ...check, checker: '@owner', agent: '@owner', state: 'running' }] });
    return route.fulfill({ json: { thread: mock.thread } });
  });
  await page.route(`**/threads/${requestID}/complete`, route => {
    mock.thread.completed_at = '2026-12-21T11:00:00Z';
    mock.thread.state = 'done';
    return route.fulfill({ json: { thread: mock.thread } });
  });
  await review(page).getByRole('button', { name: 'Check: Tester' }).click();
  await page.getByRole('menuitemradio', { name: 'Take it myself' }).click();
  await expect(review(page).locator('.ticket-state')).toHaveText('Working');
  await expect(review(page).getByRole('button', { name: /Start again|Approve/ })).toHaveCount(0);
  await review(page).getByRole('button', { name: 'Complete', exact: true }).click();
  await expect(review(page).locator('.ticket-state')).toHaveText('Done');
});

test('a comment on a closed issue goes through while a person checks', async ({ page }) => {
  const mock = await open(page, [build, { ...check, checker: '@owner', agent: '@owner', state: 'running' }]);
  const issue = { title, body: 'Keep drafts.', number: 42, state: 'closed', version: 'v2', url: 'https://github.com/octo/site/issues/42' };
  Object.assign(mock.thread, { github_issue: issue, github_number: 42, step_turn: 'person', state: 'working', status: 'todo', owner_mine: true });
  await page.reload();
  const sent = page.waitForRequest(request => request.method() === 'POST' && request.url().endsWith('/comments'));
  await review(page).getByRole('textbox', { name: /comment/i }).fill('Looks close.');
  await review(page).getByRole('button', { name: 'Comment', exact: true }).click();
  const body = (await sent).postDataJSON();
  expect(body).toMatchObject({ body: 'Looks close.', start: false });
  expect(body.issue_version).toBeUndefined();
});

test('a moved checker waits for the builder’s computer without a fresh start', async ({ page }) => {
  const waiting = 'Waiting for files on Birch';
  const steps = [build, { ...check, state: 'queued', wait_reason: 'worker_unavailable' }];
  const jobs = steps.map(step => result({ id: step.job_id, agent: step.agent, status: step.state, changes: undefined, pull_request: undefined, waiting: step.kind === 'check' ? waiting : undefined }));
  await openReview(page, { thread: { steps, title, status: 'in_progress', queued: true, mine: true, waiting }, jobs, criteria });
  await expect(review(page).getByText(waiting, { exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Start afresh' })).toHaveCount(0);
  await picture(page, '14-moved-check');
});

test('queued checker needs a compatible Worker', async ({ page }) => {
  await open(page, [build, { ...check, state: 'queued', wait_reason: 'needs_step_worker' }]);
  await expect(review(page).getByText('Waiting for a Worker that supports steps.')).toBeVisible();
});

test('Board names the agent that the server started', async ({ page }, info) => {
  const row = todoRow('pair', title, { status: 'done' });
  await mockTickets(page, [row], 'alice', agents);
  await page.route('**/ui/api/v1/threads/pair/agent', route => route.fulfill({ json: {
    thread: { ...row, status: 'in_progress', assigned_agent: 'builder', run_agent: 'Tester' }, job: { id: 'two' },
  } }));
  await signIn(page, info);
  await card(page, 'pair').getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Builder', exact: true }).click();
  await expect(page.locator('.action-toast')).toContainText('Tester started on');
});

test('Board menu keeps the checker and explains a refused assignment', async ({ page }, info) => {
  const row = todoRow('pair', title, { status: 'in_progress', assigned_agent: 'tester' });
  const state = await mockTickets(page, [{ ...row, ...{ ticket_turn: 'check', run_agent: 'Tester' } }], 'alice', agents);
  await signIn(page, info);
  const trigger = card(page, 'pair').getByRole('button', { name: /Assignee: Tester/ });
  for (const [code, reason] of [['step_running', 'This step is already running.'], ['step_partner', 'Choose a different agent for each step.'], ['abort', 'The assignee was not saved. Check your connection, then try again.']]) {
    state.refuse = () => code === 'abort' ? 'abort' : { status: 409, code };
    await trigger.click();
    await page.getByRole('menuitemradio', { name: 'Builder', exact: true }).click();
    await expect(page.getByText(reason, { exact: true }).filter({ visible: true }).first()).toBeVisible();
    await expect(trigger).toBeVisible();
  }
});

test('Board offers Undo only for an ordinary assignment, not a replaced step', async ({ page }, info) => {
  const row = todoRow('pair', title, { status: 'in_progress', assigned_agent: 'tester' });
  const ordinary = todoRow('ordinary', 'Print labels', { status: 'in_progress', assigned_agent: 'tester' });
  const state = await mockTickets(page, [ordinary, { ...row, ...{ active_step: 'two', ticket_turn: 'check', run_agent: 'Tester' } }], 'alice', [...agents, { name: 'audit', label: 'Auditor', ready: true }]);
  await signIn(page, info);
  for (const id of ['ordinary', 'pair']) {
    await card(page, id).getByRole('button', { name: /Assignee: Tester/ }).click();
    await page.getByRole('menuitemradio', { name: 'Auditor', exact: true }).click();
    const toast = page.locator('.action-toast');
    await expect(toast).toContainText('Assigned to Auditor.');
    const undo = toast.getByRole('button', { name: 'Undo' });
    if (id === 'ordinary') {
      await undo.click();
      await expect.poll(() => state.agentPuts.at(-1)?.agent).toBe('tester');
    } else {
      await expect(undo).toHaveCount(0);
      await page.keyboard.press('z');
      await expect(toast).toContainText('Assigned to Auditor.');
      expect(state.agentPuts.map(p => p.agent)).toEqual(['audit', 'tester', 'audit']);
    }
  }
});

test('one card names the turn without a decision', async ({ page }, info) => {
  const row = todoRow('pair', title, { status: 'in_progress', assigned_agent: 'tester' });
  await mockTickets(page, [{ ...row, ...{ ticket_turn: 'check', run_agent: 'Tester' } }], 'alice', agents);
  await signIn(page, info);
  await expect(card(page, 'pair')).toHaveCount(1);
  await expect(card(page, 'pair')).toContainText('Tester is checking');
  await expect(card(page, 'pair').getByRole('button', { name: 'Approve' })).toHaveCount(0);
  await picture(page, '09-board');
});

test('single agent and read-only tickets have no private step controls', async ({ page }) => {
  await openReview(page, { thread: { title: 'Find the draft limit', status: 'in_progress' }, readOnly: true, jobs: [result({ agent: 'Builder', status: 'running', pull_request: undefined, changes: undefined })] });
  await expect(review(page).getByRole('list', { name: 'Ticket steps' })).toHaveCount(0);
  await expect(choice(page)).toHaveCount(0);
  await picture(page, '10-single');
});

test('a refused first start keeps the checker and names the builder beside the reason', async ({ page }) => {
  await mockTickets(page, [], 'alice', agents);
  await openReview(page, { thread: { title, status: 'todo', mine: true }, criteria, jobs: [] });
  await page.route('**/threads/*/agent', route => route.fulfill({ status: 409, json: { error: { code: 'agent_not_ready' } } }));
  await review(page).getByRole('button', { name: /^Assignee:/ }).click();
  const checker = page.getByRole('button', { name: 'Check', exact: true });
  await checker.click();
  await page.getByRole('option', { name: 'Tester' }).click();
  const start = page.getByRole('menuitemradio', { name: 'Builder Start' });
  await start.click();
  await expect(page.getByText('Builder: This agent is not ready. Choose another agent.')).toBeVisible();
  await expect(checker).toHaveText('Tester');
  await expect(start).toBeEnabled();
});

for (const [reason, choices, lines, jobs] of [
  ['no criteria', agents, [], []],
  ['one agent', agents.slice(0, 1), criteria, []],
  ['previous work', agents, criteria, [result()]],
] as const) test(`the assignee menu offers no checker with ${reason}`, async ({ page }) => {
  await mockTickets(page, [], 'alice', choices);
  await openReview(page, { thread: { title, status: 'todo', mine: true }, criteria: [...lines], jobs: [...jobs] });
  await review(page).getByRole('button', { name: /^Assignee:/ }).click();
  await expect(page.getByRole('menuitemradio', { name: 'Builder', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Check', exact: true })).toHaveCount(0);
});

test('a competing start shows the agent who got the ticket', async ({ page }) => {
  await mockTickets(page, [], 'alice', agents);
  const mock = await openReview(page, { thread: { title, status: 'todo', mine: true }, criteria, jobs: [] });
  await page.route('**/threads/*/agent', route => {
    mock.thread = { ...mock.thread, status: 'in_progress', assigned_agent: 'tester' };
    mock.jobs = [result({ agent: 'Tester', status: 'running' })];
    return route.fulfill({ status: 409, json: { error: { code: 'step_changed' } } });
  });
  await review(page).getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Builder Start' }).click();
  await expect(review(page).getByRole('button', { name: /^Assignee: Tester/ })).toHaveAttribute('aria-expanded', 'false');
});

async function openFirstStart(page: Page, choices = agents, assigned_agent?: string) {
  await mockTickets(page, [todoRow(requestID, title, { assigned_agent })], 'alice', choices);
  await openReview(page, { thread: { title, status: 'todo', mine: true, assigned_agent }, criteria, jobs: [] });
  const trigger = review(page).getByRole('button', { name: /^Assignee:/ });
  await trigger.click();
  return { trigger, checker: page.getByRole('button', { name: 'Check', exact: true }), start: page.getByRole('menuitemradio', { name: 'Builder Start' }) };
}

for (const viewport of [{ width: 1440, height: 900 }, { width: 1280, height: 600 }]) {
  const choices = [...agents, ...Array.from({ length: 6 }, (_, index) => ({ name: 'agent' + index, label: 'Agent ' + index, ready: true }))];
  test(`first start keeps Check below search while its options are open at ${viewport.height}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const { checker } = await openFirstStart(page, choices);
    const groups = page.locator('.assignee-picker > .assignee-menu > .assignee-groups');
    await groups.evaluate(list => list.scrollTo(0, list.scrollHeight));
    expect(await groups.evaluate(list => list.scrollTop)).toBeGreaterThan(0);
    await checker.click();
    await expect(page.getByRole('option', { name: 'Tester' })).toBeVisible();
    const search = await page.getByRole('searchbox', { name: 'Find people or agents' }).boundingBox();
    expect((await page.locator('.assignee-check').boundingBox())!.y).toBeGreaterThanOrEqual(search!.y + search!.height);
  });

  test(`first start can choose the last checker after filtering builders at ${viewport.height}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const { checker } = await openFirstStart(page, choices);
    const menu = page.locator('.assignee-picker > .assignee-menu');
    const height = (await menu.boundingBox())!.height;
    await page.getByRole('searchbox', { name: 'Find people or agents' }).fill('Builder');
    await expect(page.getByRole('menuitemradio')).toHaveCount(1);
    await checker.click();
    await page.getByRole('option', { name: 'Agent 5' }).click();
    await expect(checker).toHaveText('Agent 5');
    expect((await menu.boundingBox())!.height).toBe(height);
  });
}

test.describe('first start on a phone', () => {
  test.use({ hasTouch: true, viewport: { width: 412, height: 915 } });

  test('returns focus to Assignee after starting from the sheet', async ({ page }) => {
    await mockTickets(page, [], 'alice', agents);
    const mock = await openReview(page, { thread: { title, status: 'todo', mine: true }, criteria, jobs: [] });
    await page.route('**/threads/*/agent', route => {
      mock.thread = { ...mock.thread, status: 'in_progress', assigned_agent: 'builder' };
      mock.jobs = [result({ agent: 'Builder', status: 'running' })];
      return route.fulfill({ json: { thread: mock.thread, job: mock.jobs[0] } });
    });
    const trigger = review(page).getByRole('button', { name: /^Assignee:/ });
    await trigger.dispatchEvent('click');
    await page.locator('.assignee-sheet').getByRole('menuitemradio', { name: 'Builder Start' }).tap();
    await expect(trigger).toHaveAccessibleName(/^Assignee: Builder/);
    await expect(trigger).toBeFocused();
  });
});

test('first start refused on another ticket names the original ticket', async ({ page }) => {
  const { trigger, start } = await openFirstStart(page);
  const pending = new Promise<Route>(resolve => { void page.route('**/threads/*/agent', resolve); });
  await start.click();
  const route = await pending;
  await page.keyboard.press('Escape');
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  const other = todoRow('second', 'Update the navigation');
  await page.route('**/threads/second', request => request.fulfill({ json: { thread: other, jobs: [] } }));
  await page.evaluate(() => { window.location.hash = '#request/second'; });
  await expect(review(page).getByRole('heading', { level: 2 })).toContainText(other.title!);
  await route.fulfill({ status: 409, json: { error: { code: 'agent_not_ready' } } });
  await expect(page.locator('.action-toast')).toContainText(title);
  await expect(page.locator('.action-toast')).toContainText('This agent is not ready.');
});

test('first start refused after closing the menu shows a toast only', async ({ page }) => {
  const { trigger, start } = await openFirstStart(page);
  const pending = new Promise<Route>(resolve => { void page.route('**/threads/*/agent', resolve); });
  await start.click();
  const route = await pending;
  await page.keyboard.press('Escape');
  await expect(trigger).toHaveAttribute('aria-expanded', 'false');
  await route.fulfill({ status: 409, json: { error: { code: 'agent_not_ready' } } });
  await expect(page.locator('.action-toast')).toContainText('This agent is not ready.');
  await trigger.click();
  await expect(start).toBeEnabled();
  await expect(page.locator('.assignee-menu .error')).toHaveCount(0);
});

test('first start forgets a checker removed during a refresh', async ({ page }) => {
  const choices = [...agents, { name: 'audit', label: 'Auditor', ready: true }];
  const { checker, start } = await openFirstStart(page, choices);
  await checker.click();
  await page.getByRole('option', { name: 'Tester' }).click();
  choices.splice(1, 1);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(checker).toHaveText('Skip check');
  const sent = page.waitForRequest('**/threads/*/agent');
  await start.click();
  expect((await sent).postDataJSON()).not.toHaveProperty('checker');
});

test('first start explains a blocking ticket', async ({ page }) => {
  const { start } = await openFirstStart(page);
  await page.route('**/threads/*/agent', route => route.fulfill({ status: 409, json: { error: { code: 'thread_blocked' } } }));
  await start.click();
  await expect(page.locator('.assignee-menu .error')).toContainText('This ticket is waiting for another ticket.');
});

test('first start works from Tools and skills for the assigned agent', async ({ page }) => {
  await page.route('**/ui/api/v1/agents/builder', route => route.fulfill({ json: { capabilities: { items: [], stale: false } } }));
  const { trigger } = await openFirstStart(page, agents, 'builder');
  await page.getByRole('menuitem', { name: 'Tools and skills for Builder' }).click();
  const start = page.locator('.assignee-details').getByRole('button', { name: 'Start', exact: true });
  await expect(start).toBeEnabled();
  const sent = page.waitForRequest('**/threads/*/agent');
  await start.click();
  expect((await sent).postDataJSON()).toMatchObject({ agent: 'builder' });
  await expect(trigger).toBeFocused();
});
