import { openBoardFilters, visitNotifications } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { chooseOption, openAccount, chooseProject } from './controls.js';
import type { Locator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function signIn(page: Page, token: string) {
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

async function addDraft(page: Page, task: string) {
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill(task);
  await page.getByRole('button', { name: 'Save draft', exact: true }).click();
  if (await page.locator('.drafts-tray:not([open])').count()) await page.locator('.drafts-tray summary').click();
}

const lane = (page: Page, name: string) => page.getByRole('region', { name, exact: true });

const firstPage = '**/ui/api/v1/threads?limit=50';
const olderPage = '**/ui/api/v1/threads?limit=50&cursor=*';

test('C opens New ticket outside text fields and Escape restores focus', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  const trigger = page.getByRole('button', { name: 'New ticket' });
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 844 });
    await expect(trigger).toHaveCount(1);
    await expect(trigger).toBeVisible();
    await expect(page.locator('#board-new-request')).toBeHidden();
  }
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  const search = page.getByLabel('Search tickets');
  await openBoardFilters(page);
  await search.press('c');
  await expect(search).toHaveValue('c');
  await expect(dialog).toBeHidden();
  await trigger.press('c');
  const task = dialog.getByLabel('Ticket title', { exact: true });
  await expect(task).toBeFocused();
  await task.pressSequentially('Check links');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(trigger).toBeFocused();
  await trigger.click();
  await expect(task).toHaveValue('Check links');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(trigger).toBeFocused();
});

test('a task of only spaces is refused with a message and saves nothing', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.getByRole('button', { name: 'New ticket' }).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  const task = dialog.getByLabel('Ticket title', { exact: true });
  await task.fill('   ');
  await dialog.getByRole('button', { name: 'Save draft' }).click();
  await expect(dialog).toBeVisible();
  expect(await task.evaluate((field: HTMLTextAreaElement) => field.validationMessage)).toBe('Enter a title.');
  await expect(page.locator('.drafts-tray')).toHaveCount(0);
});

test('owned pagination opens real older Threads, retains them on polling, and resets on Refresh', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  const board = lane(page, 'Your tickets');
  const load = board.getByRole('button', { name: 'Load older tickets', exact: true });
  const oldest = board.locator(`[data-thread-id="retained-thread-1"]`);
  const checkPrivacy = async () => {
    for (const id of ['retained-thread-2', 'retained-thread-54']) {
      await expect(board.locator(`[data-thread-id="${id}"]`)).toHaveCount(0);
    }
    await expect(board.locator('.ticket-board').getByText('Private fixture task').first()).toBeVisible();
  };
  await expect(load).toBeEnabled();
  await expect(board.locator('[data-thread-id]')).toHaveCount(50);
  await expect(oldest).toHaveCount(0);
  await checkPrivacy();
  const continuation = page.waitForResponse(olderPage);
  await load.press('Enter');
  expect((await continuation).ok()).toBe(true);
  await expect(oldest).toBeVisible();
  await expect(load).toBeFocused();
  await expect(load).toBeDisabled();
  await expect(board.locator('.owner-board [data-message="note"]')).toHaveText(/No older tickets in this view/);
  await checkPrivacy();
  const poll = page.waitForResponse(firstPage);
  await page.clock.runFor(5000);
  await poll;
  await oldest.press('Enter');
  await expect(board.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeFocused();
  await board.locator('.technical-details').filter({ hasText: 'ID retained-job-1' }).getByText('Details', { exact: true }).click();
  await expect(board.getByText('ID retained-job-1')).toBeVisible();
  await expect(board.locator('.request-context .status')).toHaveText('Ready to review');
  await checkPrivacy();
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(oldest).toHaveCount(0);
  await expect(load).toBeEnabled();
});

test('an occupied Working lane only shows the drop zone while dragging a draft', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const thread = { id: 'occupied', title: 'Already running', status: 'in_progress', created_at: now, updated_at: now };
  await page.route(firstPage, route => route.fulfill({ json: { threads: [thread], has_more: false } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, 'Another task');
  const card = lane(page, 'Working').locator('.request-card');
  const zone = lane(page, 'Working drop zone');
  await expect(card).toBeVisible();
  await expect(zone).toBeHidden();
  const top = await card.evaluate(el => el.getBoundingClientRect().top);
  const draft = page.locator('.draft-ticket');
  await draft.dispatchEvent('dragstart', { dataTransfer: await page.evaluateHandle(() => new DataTransfer()) });
  await expect(zone).toBeVisible();
  expect(await card.evaluate(el => el.getBoundingClientRect().top)).toBe(top);
  // The whole lane is the target, so a drop needs no aim.
  const [target, whole] = [(await zone.boundingBox())!, (await lane(page, 'Working').boundingBox())!];
  expect(target.height).toBeGreaterThanOrEqual(whole.height - 1);
  await draft.dispatchEvent('dragend');
  await expect(zone).toBeHidden();
});

test('drafts admit only from the Working drop zone or Queue, and retry a lost response without duplicate admission', async ({ page, context }) => {
  const { url, submitterToken } = await fixture();
  const writes: { path: string; key: string; body: unknown }[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST' && request.url().includes('/ui/api/') && !request.url().endsWith('/presence')) {
      writes.push({ path: new URL(request.url()).pathname, key: request.headers()['idempotency-key'], body: request.postDataJSON() });
    }
  });
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async (route) => {
    const response = await route.fetch();
    expect(response.ok()).toBe(true);
    await held;
    await route.abort();
  }, { times: 1 });
  await page.goto(url);
  await signIn(page, submitterToken);
  const task = 'Change RELEASE_LABEL in release.py from draft to ready.';
  const otherTask = 'Keep this task in this tab only.';
  const drafts = lane(page, 'Drafts');
  const ticket = drafts.getByRole('article').filter({ hasText: task });
  const queue = ticket.getByRole('button', { name: /^(?:Send|Sending…)$/ });
  try {
    await addDraft(page, task);
    await addDraft(page, otherTask);
    await expect(ticket).toBeVisible();
    await expect(page.locator('.drafts-tray summary')).toHaveAttribute('title', 'Kept in this tab until you send, discard or sign out.');
    const anotherTab = await context.newPage();
    await anotherTab.goto(url);
    await expect(anotherTab.locator('#new-request')).toBeVisible();
    await expect(anotherTab.locator('.drafts-tray')).toHaveCount(0);
    await anotherTab.close();
    await ticket.dragTo(lane(page, 'Ready to review'));
    await expect(ticket).toBeVisible();
    expect(writes).toHaveLength(0);
    // Start on the card's words, not a control in the card. The drop zone shows only while dragging, so start the drag, wait for it, then drop.
    await ticket.locator('.draft-task').hover();
    await page.mouse.down();
    await page.mouse.move(10, 10, { steps: 2 });
    const dropZone = lane(page, 'Working drop zone');
    await dropZone.hover();
    await page.mouse.up();
    await expect(queue).toBeDisabled();
    await expect(drafts.getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
    await expect(ticket).not.toHaveAttribute('draggable', 'true');
    expect(writes).toHaveLength(1);
  } finally { release(); }
  await expect(ticket.locator('[data-message="error"]')).toBeVisible();
  await queue.click();
  const heading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
  await expect(heading).toBeFocused();
  await expect(ticket).toHaveCount(0);
  await expect(drafts).toContainText(otherTask);
  expect(writes).toHaveLength(2);
  expect(writes[0]).toMatchObject({ path: '/ui/api/v1/threads', body: { repository: 'fixture', task } });
  expect(writes[0].key).toBeTruthy();
  expect(writes[1]).toEqual(writes[0]);
  await expect(page.locator('.thread-job')).toHaveCount(1);
  await reopen(page);
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(drafts).toBeVisible();
  // Unsent drafts survive a reload of this tab.
  await expect(drafts).toContainText(otherTask);
  await addDraft(page, 'Clear this draft at sign-out.');
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, submitterToken);
  await expect(page.locator('#new-request')).toBeVisible();
  await expect(page.locator('.drafts-tray')).toHaveCount(0);
  expect(writes).toHaveLength(2);
});

test('a draft moves to Working from its card with the keyboard alone, the same way a drag does', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const writes: { path: string; key: string }[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST' && request.url().includes('/ui/api/') && !request.url().endsWith('/presence')) {
      writes.push({ path: new URL(request.url()).pathname, key: request.headers()['idempotency-key'] });
    }
  });
  await page.route(firstPage, route => route.fulfill({ json: { threads: [], has_more: false } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  const task = 'Move this draft to In progress with the keyboard.';
  await addDraft(page, task);
  const drafts = lane(page, 'Drafts');
  const ticket = drafts.getByRole('article').filter({ hasText: task });
  const queue = ticket.getByRole('button', { name: 'Send', exact: true });
  await queue.focus();
  await expect(queue).toBeFocused();
  await page.keyboard.press('Enter');
  const heading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
  await expect(heading).toBeVisible();
  await expect(ticket).toHaveCount(0);
  await expect(page.locator('.thread-job')).toHaveCount(1);
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ path: '/ui/api/v1/threads' });
  expect(writes[0].key).toBeTruthy();
});

test('Queue keeps keyboard focus through a failed admission and can be retried in place', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST' && new URL(request.url()).pathname === '/ui/api/v1/threads') {
      writes.push(request.headers()['idempotency-key']);
    }
  });
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async (route) => {
    await held;
    await route.abort();
  }, { times: 1 });
  await page.goto(url);
  await signIn(page, submitterToken);
  const task = 'Retry this draft without moving keyboard focus.';
  await addDraft(page, task);
  const ticket = lane(page, 'Drafts').getByRole('article').filter({ hasText: task });
  const queue = ticket.getByRole('button', { name: /^(?:Send|Sending…)$/ });
  await queue.focus();
  try {
    await page.keyboard.press('Enter');
    await expect(queue).toBeDisabled();
    await expect(queue).toBeFocused();
    await page.keyboard.press('Space');
    await page.keyboard.press('Enter');
    await expect.poll(() => writes).toHaveLength(1);
  } finally { release(); }
  await expect(ticket.locator('[data-message="error"]')).toBeVisible();
  await expect(queue).toBeEnabled();
  await expect(queue).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeFocused();
  expect(writes).toHaveLength(2);
  expect(writes[0]).toBeTruthy();
  expect(writes[1]).toBe(writes[0]);
});

test('a replaced account session does not retain the old tab draft', async ({ page, context }) => {
  const { url, submitterToken, token } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  const draftTask = 'Do not show this draft after the shared session changes.';
  await addDraft(page, draftTask);
  await expect(lane(page, 'Drafts')).toContainText(draftTask);

  const otherTab = await context.newPage();
  await otherTab.goto(url);
  await openAccount(otherTab);
  await otherTab.getByRole('button', { name: 'Sign out' }).click();
  await signIn(otherTab, token);
  await expect(otherTab.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.bringToFront();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible({ timeout: 10_000 });
  // The tab notices the replaced session on focus or its next 5 s check, then clears unsent text and reloads.
  await expect(page.getByText(draftTask)).toHaveCount(0, { timeout: 15_000 });
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, submitterToken);
  await expect(page.locator('#new-request')).toBeVisible();
  await expect(page.locator('.drafts-tray')).toHaveCount(0);
});

async function expectFieldContrast(field: Locator) {
  const ratios = await field.evaluate((element) => {
    function luminance(color: string) {
      const channels = color.match(/[\d.]+/g)!.slice(0, 3).map((channel) => {
        const value = Number(channel) / 255;
        return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
    }
    function contrast(a: string, b: string) {
      const x = luminance(a), y = luminance(b);
      return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
    }
    const style = getComputedStyle(element);
    let parent = element.parentElement!;
    while (parent.parentElement && getComputedStyle(parent).backgroundColor === 'rgba(0, 0, 0, 0)') parent = parent.parentElement;
    const panel = getComputedStyle(parent).backgroundColor;
    const background = style.backgroundColor === 'rgba(0, 0, 0, 0)' ? panel : style.backgroundColor;
    const label = (element as HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement).labels![0];
    return {
      label: label.getClientRects().length ? contrast(getComputedStyle(label).color, panel) : 0,
      text: contrast(style.color, background),
      edge: Math.min(contrast(style.borderTopColor, background), contrast(style.borderTopColor, panel)),
    };
  });
  expect(ratios.label).toBeGreaterThanOrEqual(4.5);
  expect(ratios.text).toBeGreaterThanOrEqual(4.5);
  expect(ratios.edge).toBeGreaterThanOrEqual(1.5);
}

test('draft fields have readable labels and text with visible hairlines', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.getByRole('button', { name: 'New ticket' }).click();
  for (const name of ['Project', 'Ticket title']) {
    const field = page.getByRole('dialog').getByLabel(name, { exact: true });
    await expectFieldContrast(field);
    if (name === 'Ticket title') {
      await field.focus();
      await expect(field).toHaveCSS('box-shadow', /inset/);
    }
  }
});

test('sending a follow-up says so in plain words and lists it as the next request', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, 'First request for a follow-up');
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  const review = page.getByRole('dialog', { name: 'Ticket review', exact: true });
  await expect(review.getByRole('heading', { level: 2 })).toBeVisible();
  // The card under the pointer shows its own Send back on hover, so use the one in the review.
  await expect(review.getByRole('button', { name: 'Send back' })).toBeVisible({ timeout: 15000 });
  await review.getByRole('textbox', { name: 'Send back to the agent' }).fill('Second request in the same Thread');
  // The notice is dropped once a board refresh shows the request has moved on. The fixture's follow-up can finish
  // before the first refresh after sending, so board refreshes wait until the notice has been seen.
  let showBoard!: () => void;
  const noticeSeen = new Promise<void>((resolve) => { showBoard = resolve; });
  await page.route(firstPage, async (route) => { await noticeSeen; await route.fallback(); });
  await page.getByRole('button', { name: 'Send back', exact: true }).click();
  await expect(page.getByText('Follow-up sent.', { exact: true })).toBeVisible();
  showBoard();
  await expect(page.locator('.submitted-specification')).toContainText('Second request in the same Thread');
  await expect(page.locator('.thread-job')).toHaveCount(2);
});

test('follow-up fields have readable labels and text with visible hairlines', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  // Only this task passes the fixture's check. A failure replaces the comment prompt with Send back.
  await addDraft(page, 'Change RELEASE_LABEL in release.py from draft to ready.');
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  for (const name of ['Add a comment']) {
    await expectFieldContrast(page.getByPlaceholder(name));
  }
});

test('refresh preserves focus on a ticket that moves lanes without scrolling or stealing focus', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  let status = 'in_progress';
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: {
    threads: [{ id: 'moving-ticket', status, created_at: now, updated_at: now }],
  } }));
  await page.setViewportSize({ width: 390, height: 480 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  const workTicket = lane(page, 'Working').locator(`[data-thread-id="moving-ticket"]`);
  const finishedTicket = lane(page, 'Ready to review').locator(`[data-thread-id="moving-ticket"]`);
  await workTicket.focus();
  await expect(workTicket).toBeFocused();
  await page.evaluate(() => window.scrollTo(0, 0));
  status = 'done';
  await page.clock.runFor(5000);
  await expect(finishedTicket).toBeFocused();
  await expect(workTicket).toHaveCount(0);
  expect(await page.evaluate(() => window.scrollY)).toBe(0);

  await page.getByRole('button', { name: 'New ticket' }).click();
  const task = page.getByLabel('Ticket title', { exact: true });
  await task.focus();
  status = 'in_progress';
  await page.clock.runFor(5000);
  await expect(workTicket).toBeVisible();
  await expect(task).toBeFocused();
});

test('a working request shows its last recorded step as one line', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = { id: 'step-line', title: 'Tidy the notes', status: 'in_progress', created_at: now, updated_at: now };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route('**/ui/api/v1/threads/step-line', (route) => route.fulfill({ json: { thread, jobs: [
    { id: 'step-job', status: 'running', created_at: now, updated_at: now, recorded_progress: { stage: 'review', state: 'started' } },
  ] } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.locator('[data-thread-id="step-line"]').click();
  const line = page.locator('.step-line');
  await expect(line).toHaveText('Checking the change');
  await expect(line.getByRole('img', { name: 'Last recorded step: checking the change, started.', exact: true })).toBeVisible();
  const steps = line.locator('.step-track > span');
  await expect(steps).toHaveCount(4);
  await expect(line.locator('[data-state="completed"]')).toHaveCount(2);
  await expect(steps.nth(2)).toHaveAttribute('data-state', 'started');
  await expect(steps.nth(3)).not.toHaveAttribute('data-state');
});

test('owner activity shows recorded stages without claiming live harness visibility', async ({ page }, testInfo) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = { id: 'recorded-activity', status: 'in_progress', created_at: now, updated_at: now };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route('**/ui/api/v1/threads/recorded-activity', (route) => route.fulfill({ json: { thread, jobs: [
    { id: 'recorded-job', status: 'running', created_at: now, updated_at: now, recorded_progress: { stage: 'implement', state: 'started' } },
    { id: 'quiet-job', status: 'queued', created_at: now, updated_at: now },
    { id: 'silent-job', status: 'running', agent: 'Codex', created_at: now, updated_at: now },
    { id: 'done-job', status: 'succeeded', created_at: now, updated_at: now, recorded_progress: { stage: 'document', state: 'completed' } },
  ] } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.locator(`[data-thread-id="recorded-activity"]`).click();
  await page.locator('.request-details > summary').click();
  await page.getByText('Earlier attempts', { exact: true }).click();
  const jobs = page.locator('.thread-job');
  await expect(jobs.nth(1).locator('.status')).toHaveText('Working');
  await expect(jobs.nth(2).locator('.status')).toHaveText('Queued');
  const byline = jobs.nth(3).locator('.trust-line');
  await expect(byline).toContainText('Codex');
  await expect(byline.locator('.agent-face')).toHaveAttribute('title', 'Codex');
  await expect(jobs.nth(0)).not.toContainText('Worker');
  await expect(jobs.nth(0)).not.toContainText('writing up');
  await expect(page.getByText('No steps recorded yet.')).toHaveCount(0);
  await page.locator('.thread-result').screenshot({ path: testInfo.outputPath('request-progress.png') });
});

test('finished project checks name the checks in plain words and say when none were found', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = { id: 'named-checks', status: 'done', created_at: now, updated_at: now };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route('**/ui/api/v1/threads/named-checks', (route) => route.fulfill({ json: { thread, jobs: [
    { id: 'named-job', status: 'succeeded', created_at: now, updated_at: now, verification: {
      checks: [{ name: 'tests', outcome: 'passed' }, { name: 'lint', outcome: 'failed' }, { name: 'vet', outcome: 'not_completed' }, { name: 'build', outcome: 'canceled' }],
      limitations: [],
    } },
    { id: 'empty-job', status: 'succeeded', created_at: now, updated_at: now, verification: {
      checks: [],
      limitations: ['Factory found no tests or checks to run in this project.'],
    } },
  ] } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.locator('[data-thread-id="named-checks"]').click();
  await page.locator('.request-details > summary').click();
  await page.getByText('Earlier attempts', { exact: true }).click();
  const jobs = page.locator('.thread-job');
  const outcome = jobs.nth(1).locator('.safe-outcome');
  await expect(jobs.nth(1).locator('.check-mark')).toHaveAccessibleName('1 of 4 failed');
  await expect(outcome.getByText('Project lint check failed.', { exact: true })).toBeVisible();
  await expect(outcome.getByText('Go code check did not finish.', { exact: true })).toBeVisible();
  await expect(outcome.getByText('Project build was canceled', { exact: true })).toBeVisible();
  await expect(jobs.nth(0).locator('.check-mark')).toContainText('Not checked');
});

test('Thread ID search filters across lanes and clearing restores cards', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [
    { id: 'shared-work', status: 'in_progress', created_at: now, updated_at: now },
    { id: 'shared-done', status: 'done', created_at: now, updated_at: now },
    { id: 'other-attention', status: 'need_attention', created_at: now, updated_at: now },
  ] } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  const search = page.getByRole('searchbox', { name: 'Search tickets' });
  await openBoardFilters(page);
  await search.fill('SHARED');
  await expect(page.locator('[data-thread-id]')).toHaveCount(2);
  await expect(lane(page, 'Working').locator('[data-thread-id="shared-work"]')).toHaveCount(1);
  await expect(lane(page, 'Ready to review').locator('[data-thread-id="shared-done"]')).toHaveCount(1);
  await search.fill('missing');
  await expect(page.locator('[data-thread-id]')).toHaveCount(0);
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'No matching tickets' })).toBeVisible();
  await page.getByRole('button', { name: 'Clear search', exact: true }).click();
  await expect(page.locator('[data-thread-id]')).toHaveCount(3);
});

for (const projects of [['alpha', 'beta'], ['alpha', 'alpha']]) {
  test(`cards name the project when the board has ${new Set(projects).size} project(s)`, async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const now = new Date().toISOString();
    await page.route(firstPage, (route) => route.fulfill({ json: { threads: projects.map((project, index) => (
      { id: `project-${index}`, title: `Task ${index}`, mine: true, project, status: 'in_progress', created_at: now, updated_at: now })) } }));
    await page.goto(url);
    await signIn(page, submitterToken);
    const labels = lane(page, 'Working').locator('.ticket-project');
    await expect(lane(page, 'Working').locator('[data-thread-id]')).toHaveCount(2);
    if (projects[0] === projects[1]) await expect(labels).toHaveCount(0);
    else await expect(labels).toHaveText(projects);
    await expect(lane(page, 'Working').locator('.project-stamp')).toHaveCount(projects[0] === projects[1] ? 0 : 2);
  });
}

for (const reducedMotion of ['reduce', 'no-preference'] as const) {
  test(`only the Working mark may turn, never the agent face, with ${reducedMotion}`, async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const now = new Date().toISOString();
    await page.emulateMedia({ reducedMotion });
    await page.route(firstPage, (route) => route.fulfill({ json: { threads: [
      { id: 'working', title: 'Working task', mine: true, agent: 'Pi', status: 'in_progress', created_at: now, updated_at: now }] } }));
    await page.goto(url);
    await signIn(page, submitterToken);
    const face = lane(page, 'Working').locator('[data-live="true"] .agent-face');
    await expect(face).toBeVisible();
    const running = () => face.evaluate(el => el.getAnimations().filter(animation => animation.playState === 'running').length);
    expect(await running()).toBe(0);
    const mark = lane(page, 'Working').locator('.lane-heading .state-working');
    await expect.poll(() => mark.evaluate(el => el.getAnimations().filter(animation => animation.playState === 'running').length))
      .toBe(reducedMotion === 'reduce' ? 0 : 1);
  });
}

test('submitted cards follow recorded Thread status without treating Finished as approval', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = (id: string, status: string) => ({ id, status, mine: true, created_at: now, updated_at: now });
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: {
    threads: [
      { ...thread('failed', 'done'), outcome: 'failed', failure_reason: 'Sandbox or AI service unavailable' },
      { ...thread('active-ticket', 'in_progress'), agent: 'Pi' },
      thread('attention-ticket', 'need_attention'), thread('finished-ticket', 'done'),
      { ...thread('question', 'needs_answer'), agent: 'Codex' },
      { ...thread('closed', 'done'), completed_at: now },
      { ...thread('closed-failed', 'done'), outcome: 'failed', completed_at: now },
      { ...thread('finished-by-agent', 'done'), agent: 'Codex' },
      { ...thread('stopped', 'done'), outcome: 'stopped' }, thread('unknown-ticket', 'future_state'),
    ],
  } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await expect(lane(page, 'Working').locator(`[data-thread-id="active-ticket"]`)).toBeVisible();
  await expect(lane(page, 'Needs you').locator(`[data-thread-id="attention-ticket"]`)).toBeVisible();
  await expect(lane(page, 'Ready to review').locator(`[data-thread-id="finished-ticket"]`)).toBeVisible();
  await expect(lane(page, 'Working').locator('.assignee-trigger .agent-face')).toHaveAttribute('title', 'Pi');
  // Each lane says its status once; its cards do not repeat it.
  await expect(lane(page, 'Needs you').locator('.ticket-state')).toHaveCount(0);
  await expect(lane(page, 'Run failed').locator('[data-thread-id="failed"]')).toBeVisible();
  await expect(lane(page, 'Done').locator('[data-thread-id="closed"]')).toBeVisible();
  const card = (id: string) => page.locator('article.ticket', { has: page.locator(`[data-thread-id="${id}"]`) });
  // The Run failed lane names the status, so its card says why in one short line, with the whole reason on hover.
  const reason = card('failed').locator('.ticket-reason');
  await expect(reason).toHaveText('Sandbox or AI service unavailable');
  await expect(reason).toHaveAttribute('title', 'Sandbox or AI service unavailable');
  await expect(card('closed-failed').locator('.ticket-reason')).toHaveCount(0);
  await expect(lane(page, 'Done').locator('[data-thread-id="closed-failed"]')).toBeVisible();
  await expect(card('closed-failed').locator('.status-chip')).toHaveCount(0);
  await expect(card('question').locator('.assignee-trigger')).toHaveAccessibleName('Assignee: Codex, waiting for you');
  await expect(card('finished-by-agent')).toBeVisible();
  await expect(card('finished-by-agent').locator('.assignee-trigger')).toHaveAccessibleName('Assignee: Codex, waiting for you');
  await expect(card('active-ticket').locator('.assignee-trigger')).toHaveAccessibleName('Assignee: Pi');
  await expect(lane(page, 'Stopped').locator('[data-thread-id="stopped"]')).toBeVisible();
  // A status code this page does not know yet still gets one status from the table rather than the raw code.
  await expect(lane(page, 'Working').locator('[data-thread-id="unknown-ticket"]')).toBeVisible();
  await expect(card('unknown-ticket').locator('.status-chip')).toHaveText('Queued');
  await expect(lane(page, 'Your tickets').locator('[draggable="true"]')).toHaveCount(0);
});

test('owned pagination keeps loaded cards on cursor rejection and resumes after Refresh', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = (id: string) => ({ id, status: 'done', created_at: now, updated_at: now });
  await page.route(firstPage, (route) => route.fulfill({ json: {
    threads: [thread('newest')], has_more: true, next_cursor: 'first',
  } }));
  await page.route('**/ui/api/v1/threads?limit=50&cursor=first', (route) => route.fulfill({ json: {
    threads: [thread('older')], has_more: true, next_cursor: 'no-such-cursor',
  } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  const board = lane(page, 'Your tickets');
  const load = board.getByRole('button', { name: 'Load older tickets', exact: true });
  await load.click();
  await expect(board.locator(`[data-thread-id="older"]`)).toBeVisible();
  await load.press('Enter');
  await expect(board.locator('.owner-board [data-message="note"]')).toHaveText(/expired.*Refresh/);
  await expect(board.locator(`[data-thread-id="older"]`)).toBeVisible();
  await expect(load).toBeFocused();
  await expect(load).toBeDisabled();
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(load).toBeEnabled();
  await expect(board.locator(`[data-thread-id="older"]`)).toHaveCount(0);
});

for (const pollFails of [false, true]) {
  test(`keyboard selection opens and focuses Thread detail while the background poll ${pollFails ? 'fails' : 'is stalled'}`, async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const now = new Date().toISOString();
    const id = 'keyboard-thread';
    const thread = { id, status: 'done', created_at: now, updated_at: now };
    const detailURL = `**/ui/api/v1/threads/${id}`;
    await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
    await page.clock.install();
    await page.goto(url);
    await signIn(page, submitterToken);
    const ticket = lane(page, 'Your tickets').locator(`[data-thread-id="${id}"]`);
    let releaseSelection!: () => void;
    let releasePoll!: () => void;
    const selectionHeld = new Promise<void>((resolve) => { releaseSelection = resolve; });
    const pollHeld = new Promise<void>((resolve) => { releasePoll = resolve; });
    const failure = 'Background detail temporarily unavailable';
    await page.route(detailURL, async (route) => {
      if (!pollFails) await pollHeld;
      await route.fulfill({ status: 503, json: { message: failure } });
    });
    await page.route(detailURL, async (route) => {
      await selectionHeld;
      await route.fulfill({ json: { thread } });
    }, { times: 1 });
    try {
      const selection = page.waitForRequest(detailURL);
      await ticket.press('Enter');
      await selection;
      const poll = page.waitForRequest(detailURL);
      const failed = pollFails ? page.waitForResponse((response) => response.url().endsWith(`/threads/${id}`) && response.status() === 503) : null;
      await page.clock.runFor(5000);
      await poll;
      await failed;
      releaseSelection();
      await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeFocused();
      await expect(page.getByText(failure)).toHaveCount(0);
    } finally {
      releaseSelection();
      releasePoll();
    }
  });
}

for (const stalled of ['quiet refresh', 'Load older tickets']) {
  test(`quiet refresh recovers after a stalled ${stalled}`, async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const now = new Date().toISOString();
    const thread = (id: string) => ({ id, status: 'done', created_at: now, updated_at: now });
    await page.route(firstPage, (route) => route.fulfill({ json: {
      threads: [thread('before-stall')], has_more: true, next_cursor: 'first',
    } }));
    await page.clock.install();
    await page.goto(url);
    await signIn(page, submitterToken);
    const board = lane(page, 'Your tickets');
    const load = board.getByRole('button', { name: 'Load older tickets', exact: true });
    await expect(load).toBeEnabled();
    await page.route(firstPage, (route) => route.fulfill({ json: {
      threads: [thread('after-recovery')], has_more: true, next_cursor: 'first',
    } }));
    const quiet = stalled === 'quiet refresh';
    const stalledURL = quiet ? firstPage : olderPage;
    let release!: () => void;
    const held = new Promise<void>((resolve) => { release = resolve; });
    await page.route(stalledURL, async (route) => {
      await held;
      await route.fulfill({ json: { threads: [thread('stale-result')] } });
    }, { times: 1 });
    try {
      const request = page.waitForRequest(stalledURL);
      if (quiet) await page.clock.runFor(5000);
      else await load.press('Enter');
      const stalledRequest = await request;
      const aborted = page.waitForEvent('requestfailed', { predicate: (failed) => failed === stalledRequest, timeout: 2500 });
      await page.clock.runFor(20_000);
      await Promise.all([
        expect(board.locator(`[data-thread-id="after-recovery"]`)).toBeVisible({ timeout: 2000 }),
        aborted,
      ]);
      release();
      await expect(board.locator(`[data-thread-id="stale-result"]`)).toHaveCount(0);
      await expect(load).toBeEnabled();
    } finally { release(); }
  });
}

test('a delayed Thread detail cannot undo a newer recorded status', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const id = 'changing-thread';
  const thread = { id, status: 'done', created_at: now, updated_at: now };
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  const ticket = lane(page, 'Your tickets').locator(`[data-thread-id="${id}"]`);
  await expect(ticket).toBeVisible();
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  const detailURL = `**/ui/api/v1/threads/${id}`;
  await page.route(detailURL, (route) => route.fulfill({ json: { thread: { ...thread, status: 'in_progress' } } }));
  await page.route(detailURL, async (route) => {
    await held;
    await route.fulfill({ json: { thread } });
  }, { times: 1 });
  try {
    const request = page.waitForRequest(detailURL);
    await ticket.click();
    await request;
    await page.clock.runFor(5000);
    await expect(page.locator('.request-context .status', { hasText: 'Working' })).toBeVisible();
    const stale = page.waitForResponse(detailURL);
    release();
    await stale;
    await expect(page.locator('.request-context .status', { hasText: 'Ready to review' })).not.toBeVisible({ timeout: 1000 });
    await expect(page.locator('.request-context .status', { hasText: 'Working' })).toBeVisible();
    await expect(lane(page, 'Working').locator(`[data-thread-id="${id}"]`)).toBeVisible();
  } finally { release(); }
});

test('draft specifications can be edited and canceled before queueing', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, 'Original specification');
  const card = page.locator('.draft-ticket').first();
  await card.getByRole('button', { name: 'More', exact: true }).click();
  await card.getByRole('button', { name: 'Edit', exact: true }).click();
  await card.getByLabel('Edit specification').fill('Revised specification');
  await card.getByRole('button', { name: 'Save changes' }).click();
  await expect(card.getByRole('button', { name: 'More', exact: true })).toBeFocused();
  await expect(card).toContainText('Revised specification');
  const revised = page.locator('.draft-ticket').first();
  await revised.getByRole('button', { name: 'More', exact: true }).click();
  await revised.getByRole('button', { name: 'Edit', exact: true }).click();
  await revised.getByLabel('Edit specification').fill('Discard this edit');
  await revised.getByRole('button', { name: 'Cancel edit' }).click();
  await expect(revised.getByRole('button', { name: 'More', exact: true })).toBeFocused();
  await expect(revised).toContainText('Revised specification');
  await expect(page.getByText('Discard this edit')).toHaveCount(0);
});

for (const change of ['task', 'repository', 'unchanged', 'cancel']) {
  test(`editing ${change} preserves card and uses the correct admission identity`, async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const writes: { key: string; body: unknown }[] = [];
    await page.route('**/ui/api/v1/threads', async (route) => {
      if (route.request().method() !== 'POST') return route.continue();
      writes.push({ key: route.request().headers()['idempotency-key'], body: route.request().postDataJSON() });
      await route.fulfill({ status: 503, json: { message: 'Temporary admission failure' } });
    });
    // A second repository lets the edit pick a different one; the admission write is intercepted.
    await page.route(/\/ui\/(session|login)$/, async (route) => {
      const response = await route.fetch();
      const session = await response.json();
      await route.fulfill({ response, json: { ...session, repositories: [...(session.repositories ?? []), 'other'] } });
    });
    await page.goto(url);
    await signIn(page, submitterToken);
    await addDraft(page, 'Original task');
    const card = page.locator('.draft-ticket').first();
    await card.evaluate((node) => node.setAttribute('data-original-card', 'true'));
    await card.getByRole('button', { name: 'Send', exact: true }).click();
    await expect(card.locator('[data-message="error"]')).toBeVisible();
    await card.getByRole('button', { name: 'More', exact: true }).click();
    await card.getByRole('button', { name: 'Edit', exact: true }).click();
    if (change === 'task' || change === 'cancel') await card.getByLabel('Edit specification').fill('Changed task');
    if (change === 'repository') await chooseOption(card.getByLabel('Edit project'), 'other');
    await card.getByRole('button', { name: change === 'cancel' ? 'Cancel edit' : 'Save changes' }).click();
    await expect(card).toHaveAttribute('data-original-card', 'true');
    await card.getByRole('button', { name: 'Send', exact: true }).click();
    await expect.poll(() => writes.length).toBe(2);
    await expect(card.locator('[data-message="error"]')).toBeVisible();
    expect(writes[1].body).toEqual({ repository: change === 'repository' ? 'other' : 'fixture', task: change === 'task' ? 'Changed task' : 'Original task' });
    if (change === 'task' || change === 'repository') expect(writes[1].key).not.toBe(writes[0].key);
    else expect(writes[1].key).toBe(writes[0].key);
    await card.getByRole('button', { name: 'Send', exact: true }).click();
    await expect.poll(() => writes.length).toBe(3);
    expect(writes[2]).toEqual(writes[1]);
  });
}

test('a draft can be saved while another draft admission is pending', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async (route) => {
    if (route.request().method() !== 'POST') return route.continue();
    await held;
    await route.fulfill({ status: 503, json: { message: 'Temporary admission failure' } });
  });
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, 'Editing draft');
  await addDraft(page, 'Queueing draft');
  const editing = page.locator('.draft-ticket').first();
  await editing.getByRole('button', { name: 'More', exact: true }).click();
  await editing.getByRole('button', { name: 'Edit', exact: true }).click();
  await editing.getByLabel('Edit specification').fill('Saved while pending');
  try {
    await page.locator('.draft-ticket').nth(1).getByRole('button', { name: 'Send', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Sending…' })).toBeVisible();
    await editing.getByRole('button', { name: 'Save changes' }).click();
    await expect(editing).toContainText('Saved while pending');
    await expect(editing.getByLabel('Edit specification')).toHaveCount(0);
  } finally { release(); }
});


test('owner can read the retained specification after reloading', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, 'Retained specification <script>not executable</script>');
  await page.locator('.draft-ticket').getByRole('button', { name: 'Send', exact: true }).click();
  const heading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
  await expect(heading).toBeVisible();
  const id = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
  await reopen(page);
  await expect(page).toHaveURL(new RegExp('#request/' + id + '$'));
  await expect(page.locator('.submitted-specification summary')).toHaveText('Instructions');
  await expect(page.locator('.submitted-specification')).toContainText('Retained specification <script>not executable</script>');
  await page.locator('.request-details > summary').click();
  await expect(page.locator('.request-details')).toContainText('Project: fixture');
  await expect(page.locator('.submitted-specification script')).toHaveCount(0);
});

test('opted-in owners get a notification and a tab count when a ticket finishes while the page is hidden', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  let status = 'in_progress';
  let state = 'working';
  await page.route(firstPage, (route) => route.fulfill({ json: {
    threads: [
      { id: 'alert-ticket', title: 'Fix the opening hours', mine: true, status, created_at: now, updated_at: now },
      { id: 'failed-ticket', title: 'Update the prices', mine: true, status: state === 'working' ? 'in_progress' : 'done', state, created_at: now, updated_at: now },
    ],
  } }));
  await page.route('**/ui/api/v1/threads/alert-ticket', route => route.fulfill({ json: {
    thread: { id: 'alert-ticket', title: 'Fix the opening hours', status, created_at: now, updated_at: now },
  } }));
  // This test is about notifications in an open tab; browser push has its own spec.
  await page.route('**/ui/api/v1/browser-push', (route) => route.fulfill({ json: { available: false } }));
  await page.addInitScript(() => {
    const shown: { title: string; body?: string }[] = [];
    let hidden = false;
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
    Object.assign(window, { shown, setHidden: (value: boolean) => { hidden = value; document.dispatchEvent(new Event('visibilitychange')); } });
    class FakeNotification {
      // A real browser remembers the answer across reloads.
      static permission = (sessionStorage.getItem('fake-permission') ?? 'default') as NotificationPermission;
      static async requestPermission() { FakeNotification.permission = 'granted'; sessionStorage.setItem('fake-permission', 'granted'); return FakeNotification.permission; }
      onclick: (() => void) | null = null;
      constructor(title: string, options?: NotificationOptions) { shown.push({ title, body: options?.body }); Object.assign(window, { clickAlert: () => this.onclick?.() }); }
      close() {}
    }
    Object.defineProperty(window, 'Notification', { configurable: true, value: FakeNotification });
  });
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  await expect(lane(page, 'Working').locator('[data-thread-id="alert-ticket"]')).toBeVisible();
  await visitNotifications(page);
  await page.getByRole('button', { name: 'Turn on' }).click();
  await expect(page.getByText('You will get a notification when a ticket finishes or needs you, while Factory is open in a tab.')).toBeVisible();

  await page.evaluate(() => (window as unknown as { setHidden: (value: boolean) => void }).setHidden(true));
  state = 'failed';
  await page.clock.runFor(5000);
  await expect(page).toHaveTitle('(1) Factory');
  const shown = () => page.evaluate(() => (window as unknown as { shown: { title: string; body?: string }[] }).shown);
  expect(await shown()).toEqual([{ title: '"Update the prices" failed', body: 'Open Factory to see what went wrong.' }]);

  state = 'done';
  status = 'done';
  await page.clock.runFor(5000);
  await expect(page).toHaveTitle('(2) Factory');
  expect(await shown()).toHaveLength(2);
  expect((await shown())[1]).toEqual({ title: '"Fix the opening hours" is ready to review', body: 'Check the result before you use it.' });

  await page.evaluate(() => (window as unknown as { setHidden: (value: boolean) => void }).setHidden(false));
  await expect(page).toHaveTitle('Factory');
  await page.evaluate(() => (window as unknown as { clickAlert: () => void }).clickAlert());
  await expect(lane(page, 'Ready to review').locator('[data-thread-id="alert-ticket"]')).toHaveCount(1);
  await expect(page.locator('.thread-result h2[data-current-thread="alert-ticket"]')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.locator('.request-peek')).toBeHidden();
  await visitNotifications(page);
  await reopen(page);
  await expect(page.getByText('On in this browser', { exact: true })).toBeVisible();
  await expect(page.getByText('You will get a notification when a ticket finishes or needs you, while Factory is open in a tab.')).toBeVisible();
  await page.getByRole('button', { name: 'Turn off' }).click();
  await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
});

test('a browser that blocks notifications is explained on the row', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  await page.addInitScript(() => {
    class BlockedNotification {
      static permission: NotificationPermission = 'denied';
      static async requestPermission() { return BlockedNotification.permission; }
    }
    Object.defineProperty(window, 'Notification', { configurable: true, value: BlockedNotification });
  });
  await page.goto(url);
  await signIn(page, submitterToken);
  await visitNotifications(page, false);
  await expect(page.getByText('Blocked by this browser')).toBeVisible();
  const blocked = page.getByText('Allow notifications for this site');
  await expect(blocked).toBeVisible();
  await expect(page.getByRole('button', { name: 'Turn on' })).toHaveCount(0);
});

test('the Sent toast stays 10 seconds while the request waits, then ends', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const task = 'Update the opening hours on the contact page.';
  let listed = false;
  let status = 'in_progress';
  const thread = () => ({ id: 'queued-ticket', title: task, status, created_at: now, updated_at: now });
  const job = () => ({ id: 'queued-job', status: status === 'done' ? 'succeeded' : 'queued', created_at: now, updated_at: now });
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: listed ? [thread()] : [] } }));
  await page.route('**/ui/api/v1/threads', (route) => {
    listed = true;
    return route.fulfill({ status: 201, json: { thread: thread(), job: job() } });
  });
  await page.route('**/ui/api/v1/threads/queued-ticket', (route) => route.fulfill({ json: { thread: thread(), jobs: [job()] } }));
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  await addDraft(page, task);
  await lane(page, 'Drafts').getByRole('button', { name: 'Send', exact: true }).click();
  const notice = page.locator('#root').getByText(`Sent: ${task}`);
  await expect(notice).toBeVisible();
  await expect(page.locator('.thread-review .ticket-facts .status-chip')).toHaveText('Queued');
  await page.clock.runFor(5000);
  await expect(notice).toBeVisible();
  status = 'done';
  await page.clock.runFor(5500);
  await expect(lane(page, 'Ready to review').locator('[data-thread-id="queued-ticket"]')).toHaveCount(1);
  await expect(notice).toHaveCount(0);
});

test('the Follow-up sent toast stays 10 seconds, then ends', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const before = '2026-01-01T12:00:00Z';
  let status = 'done';
  let updated = before;
  const thread = () => ({ id: 'follow-ticket', title: 'Fix the footer', status, created_at: before, updated_at: updated });
  const first = { id: 'first-job', status: 'succeeded', created_at: before, updated_at: before };
  let jobs: object[] = [first];
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread()] } }));
  await page.route('**/ui/api/v1/threads/follow-ticket', (route) => route.fulfill({ json: { thread: thread(), jobs } }));
  await page.route('**/ui/api/v1/threads/follow-ticket/comments', (route) => {
    const job = { id: 'second-job', status: 'queued', created_at: before, updated_at: before };
    jobs = [first, job];
    return route.fulfill({ json: { started_job_id: job.id } });
  });
  await page.clock.install();
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.locator('[data-thread-id="follow-ticket"]').click();
  await page.getByPlaceholder('Add a comment').fill('Also fix the header');
  await page.getByRole('button', { name: 'Send back', exact: true }).click();
  const notice = page.locator('#root').getByText('Follow-up sent.', { exact: true });
  await expect(notice).toBeVisible();
  // The toast is the result of sending; it stays 10 seconds whatever the request does meanwhile.
  await page.clock.runFor(5000);
  await expect(notice).toBeVisible();
  status = 'in_progress';
  updated = '2026-01-01T12:05:00Z';
  await page.clock.runFor(4000);
  await expect(notice).toBeVisible();
  await page.clock.runFor(1500);
  await expect(notice).toHaveCount(0);
});

test('only an attempt with a pull request links to one', async ({ page }) => {
  const { url, submitterToken } = await fixture();
  const now = new Date().toISOString();
  const thread = { id: 'delivery-ticket', title: 'Fix the footer', status: 'done', created_at: now, updated_at: now };
  const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
  const job = (id: string, extra: object) => ({ id, created_at: now, updated_at: now, ...extra });
  await page.route(firstPage, (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route('**/ui/api/v1/threads/delivery-ticket', (route) => route.fulfill({ json: { thread, jobs: [
    job('no-github', { status: 'succeeded', changes }),
    job('with-pr', { status: 'succeeded', changes, pull_request: { url: 'https://github.com/example/site/pull/3', number: 3, commit: 'a'.repeat(40) } }),
    job('failed', { status: 'failed', changes }),
    job('no-changes', { status: 'succeeded', reply: 'Nothing needed to change.' }),
  ] } }));
  await page.goto(url);
  await signIn(page, submitterToken);
  await page.locator('[data-thread-id="delivery-ticket"]').click();
  await page.locator('.request-details > summary').click();
  await page.getByText('Earlier attempts', { exact: true }).click();
  const jobs = page.locator('.thread-job');
  await expect(jobs).toHaveCount(4);
  await expect(jobs.nth(2).getByRole('link', { name: 'Review changes, pull request #3' })).toBeVisible();
  for (const index of [0, 1, 3]) await expect(jobs.nth(index).getByRole('link')).toHaveCount(0);
});
