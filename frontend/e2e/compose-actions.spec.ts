import { readFile } from 'node:fs/promises';
import type { Page, TestInfo } from '@playwright/test';
import { openAccount } from './controls.js';
import { expect, reopen, test } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { agents, mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const width of [320, 390, 1440]) {
  test(`assignee changes keep the ticket controls still at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await mockTickets(page, []);
    const long = 'Development '.repeat(12).trim();
    for (const path of ['**/ui/login', '**/ui/session']) {
      await page.route(path, async route => {
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...await response.json(), execution_ready: true, repositories: ['project'.repeat(12)], agents: [{ ...agents[0], label: long }, agents[1]] } });
      });
    }
    await signIn(page, info);
    await page.keyboard.press('c');
    const form = page.getByRole('dialog', { name: 'New ticket' });
    await form.getByLabel('Ticket title').fill('Write a plan');
    const start = form.getByRole('button', { name: 'Start now' });
    const add = form.getByRole('button', { name: /^Add (unassigned|to Todo)$/ });
    const picker = form.getByRole('button', { name: /^Assignee:/ });
    await expect(start).toBeInViewport({ ratio: 1 });
    await page.evaluate(() => document.fonts.ready);
    const positions = () => form.locator('button, textarea').evaluateAll(items => items.map(item => item.getBoundingClientRect().toJSON()));
    const before = await positions();
    for (const name of [long, 'Bob Lee', 'No one', 'Claude Code (not ready)']) {
      await picker.click();
      await page.getByRole('menuitemradio', { name, exact: true }).click();
      await expect(picker).toHaveAccessibleName(`Assignee: ${name}`);
      await expect(start).toBeEnabled({ enabled: name === long });
      await expect(add).toHaveAccessibleName(name === 'Bob Lee' || name === 'No one' ? 'Add to Todo' : 'Add unassigned');
      await expect(add).toBeEnabled();
      await expect(name === 'Bob Lee' || name === 'No one' ? add : start).toHaveAttribute('aria-keyshortcuts', /Control\+Enter/);
      expect(await positions()).toEqual(before);
      expect(await form.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
    }
  });
}


test('a task plan survives reload, double Start now and a lost reply', async ({ page }, info) => {
  await mockTickets(page, []);
  const attempts: { key: string; body: unknown }[] = [];
  await page.route('**/ui/api/v1/threads', async route => {
    const req = route.request();
    if (req.method() !== 'POST') return route.fallback();
    attempts.push({ key: req.headers()['idempotency-key'], body: req.postDataJSON() });
    if (attempts.length === 1) return route.abort();
    return route.fulfill({ status: 400, json: { error: { code: 'invalid_request', message: 'Choose an available agent.' } } });
  });
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Plan');
  await form.getByRole('button', { name: 'Add a task' }).click();
  const field = form.getByPlaceholder('Task', { exact: true });
  await field.fill('Find hotels');
  await form.getByLabel('Who', { exact: true }).click();
  await page.locator('.task-menu').getByRole('button', { name: 'Codex', exact: true }).click();
  await expect(form.getByRole('button', { name: /^Assignee:/ })).toHaveCount(0);
  const start = form.getByRole('button', { name: 'Start now' });
  await start.evaluate(el => { if (el instanceof HTMLButtonElement) { el.click(); el.click(); } });
  await expect(form).toContainText('Could not reach Factory.');
  expect(attempts).toHaveLength(1);
  await page.reload();
  await expect(page.getByRole('button', { name: 'New ticket', exact: true }).first()).toBeVisible();
  await page.keyboard.press('c');
  await expect(field).toHaveValue('Find hotels');
  await start.click();
  await expect(form).toContainText('Choose an available agent.');
  expect(attempts[1]).toEqual(attempts[0]);
  expect(attempts[0].body).toEqual({ repository: 'fixture', task: 'Plan', start: true, tasks: [{ text: 'Find hotels', agent: 'codex', waits_for: [] }] });
});

for (const who of ['Bob Lee', 'Codex']) test('a task plan keeps its words when the choice disappears: ' + who, async ({ page }, info) => {
  const choices = [...agents];
  const state = await mockTickets(page, [], 'alice', choices);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Plan');
  await form.getByRole('button', { name: 'Add a task' }).click();
  const field = form.getByPlaceholder('Task', { exact: true });
  await field.fill('Find hotels');
  await form.getByLabel('Who', { exact: true }).click();
  await page.locator('.task-menu').getByRole('button', { name: who, exact: true }).click();
  if (who === 'Codex') choices.shift();
  else await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people: [{ id: 'alice', name: 'Alice Ray' }] } }));
  await page.reload();
  await expect(page.getByRole('button', { name: 'New ticket', exact: true }).first()).toBeVisible();
  await page.keyboard.press('c');
  await expect(field).toHaveValue('Find hotels');
  await expect(form).toContainText('Choose someone available for each task.');
  await expect(form.getByRole('button', { name: /Start now|Add to Todo/ })).toBeDisabled();
  expect(state.created).toEqual([]);
});

test('a task plan without agents can be changed, moved and removed without sending', async ({ page }, info) => {
  const state = await mockTickets(page, [], 'alice', []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Plan');
  const add = form.getByRole('button', { name: 'Add a task' });
  const fields = form.getByPlaceholder('Task', { exact: true });
  await add.click();
  await fields.first().fill('First');
  await form.getByLabel('Who', { exact: true }).click();
  await expect(page.locator('.task-menu')).not.toContainText('Any agent');
  await page.locator('.task-menu').getByRole('button', { name: 'You', exact: true }).click();
  await expect(form.getByLabel('Who', { exact: true }).locator('[data-face]')).toHaveText('AR');
  await fields.first().press('Enter');
  await fields.last().fill('Second');
  await fields.last().press('Enter');
  await fields.last().fill('Third');
  await fields.last().press('Alt+ArrowUp');
  await expect(fields.nth(1)).toHaveValue('Third');
  await form.getByLabel('Options for Second').click();
  await page.getByRole('button', { name: 'Remove task' }).click();
  await fields.last().fill('Last');
  await fields.last().press('Alt+ArrowUp');
  await expect(form.getByText('Start now')).toHaveCount(0);
  expect(state.created).toEqual([]);
  await form.getByText('Add to Todo').click();
  await expect(form).toBeHidden();
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Plan', start: false, tasks: [{ text: 'Last', waits_for: [] }, { text: 'First', person: 'alice', waits_for: [1] }] }]);
});

test('a task plan holds 30 tasks and rejects overlong text on a phone', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  const add = form.getByRole('button', { name: 'Add a task' });
  const fields = form.getByPlaceholder('Task', { exact: true });
  await add.click();
  await fields.first().fill('a'.repeat(501));
  await expect(form).toContainText('Keep each task to 500 characters.');
  await expect(form.getByText('Add to Todo')).toBeDisabled();
  for (let i = 1; i <= 30; i++) {
    await fields.last().fill(i === 1 ? 'x'.repeat(500) : 'Task ' + i);
    await fields.last().press('Enter');
  }
  await expect(add).toHaveCount(0);
  await expect(fields).toHaveCount(30);
  expect(await form.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
});

test('signing out forgets a task plan', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByRole('button', { name: 'Add a task' }).click();
  await form.getByPlaceholder('Task', { exact: true }).fill('Private words');
  const kept = () => page.evaluate(() => JSON.stringify(sessionStorage));
  await expect.poll(kept).toContain('Private words');
  await page.keyboard.press('Escape');
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  expect(await kept()).not.toContain('Private words');
  await signIn(page, info);
  await page.keyboard.press('c');
  await expect(form.getByRole('button', { name: 'Add a task' })).toBeVisible();
  await expect(form.getByPlaceholder('Task', { exact: true })).toHaveCount(0);
});

test('pasted line breaks become spaces in a planned task', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByRole('button', { name: 'Add a task' }).click();
  const field = form.getByPlaceholder('Task', { exact: true });
  await field.fill('Book\vthe\u2028train\nhome');
  await expect(field).toHaveValue('Book the train home');
});

// savePlanDraft saves a draft with one task, opens it for editing and returns its card.
async function savePlanDraft(page: Page, who: string) {
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Plan');
  await form.getByRole('button', { name: 'Add a task' }).click();
  await form.getByPlaceholder('Task', { exact: true }).fill('Find hotels');
  await form.getByLabel('Who', { exact: true }).click();
  await page.locator('.task-menu').getByRole('button', { name: who, exact: true }).click();
  await form.getByRole('button', { name: 'Save draft' }).click();
  await page.locator('.drafts-tray summary').click();
  return page.locator('.draft-ticket');
}

async function editDraft(page: Page) {
  const card = page.locator('.draft-ticket');
  await card.getByRole('button', { name: 'More', exact: true }).click();
  await card.getByRole('button', { name: 'Edit', exact: true }).click();
}

for (const pick of ['', 'Codex', 'Any agent']) test('a draft without its tasks starts only a picked agent: ' + (pick || 'nobody'), async ({ page }, info) => {
  const state = await mockTickets(page, [], 'alice');
  await signIn(page, info);
  const card = await savePlanDraft(page, 'You');
  await editDraft(page);
  await card.getByLabel('Options for Find hotels').click();
  await page.getByRole('button', { name: 'Remove task' }).click();
  const save = card.getByRole('button', { name: 'Save changes' });
  await expect(card.getByRole('button', { name: /^Assignee:/ })).toHaveAccessibleName('Assignee: No one');
  await save.click();
  // A second edit keeps the choice.
  await editDraft(page);
  await card.getByLabel('Edit specification').fill('Plan a trip');
  const picker = card.getByRole('button', { name: /^Assignee:/ });
  await expect(picker).toHaveAccessibleName('Assignee: No one');
  if (pick) {
    await picker.click();
    await page.getByRole('menuitemradio', { name: pick, exact: true }).click();
  }
  await save.click();
  await card.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(card).toHaveCount(0);
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Plan a trip', ...(pick === 'Codex' ? { agent: 'codex' } : pick ? {} : { start: false }) }]);
});

test('editing a draft refuses an empty or overlong task', async ({ page }, info) => {
  await mockTickets(page, [], 'alice');
  await signIn(page, info);
  const card = await savePlanDraft(page, 'You');
  await editDraft(page);
  const save = card.getByRole('button', { name: 'Save changes' });
  const field = card.getByPlaceholder('Task', { exact: true });
  await expect(save).toBeEnabled();
  await field.fill(' ');
  await expect(save).toBeDisabled();
  await field.fill('a'.repeat(501));
  await expect(save).toBeDisabled();
  await expect(card).toContainText('Keep each task to 500 characters.');
  await field.fill('a'.repeat(500));
  await save.click();
  await expect(save).toHaveCount(0);
});

test('editing a draft refuses a task for someone who is gone', async ({ page }, info) => {
  await mockTickets(page, [], 'alice');
  await signIn(page, info);
  const card = await savePlanDraft(page, 'Bob Lee');
  await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people: [{ id: 'alice', name: 'Alice Ray' }] } }));
  await page.reload();
  await editDraft(page);
  const save = card.getByRole('button', { name: 'Save changes' });
  await expect(card).toContainText('Choose someone available for each task.');
  await expect(save).toBeDisabled();
  await card.getByLabel('Who', { exact: true }).click();
  await page.locator('.task-menu').getByRole('button', { name: 'You', exact: true }).click();
  await save.click();
  await expect(save).toHaveCount(0);
});

test.describe('touch plan', () => {
  test.use({ hasTouch: true, isMobile: true });
  for (const width of [390, 820]) test('a slow tap opens the controls of a planned task and a hold still moves it at ' + width, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await mockTickets(page, []);
    await signIn(page, info);
    await page.keyboard.press('c');
    const form = page.getByRole('dialog', { name: 'New ticket' });
    await form.getByRole('button', { name: 'Add a task' }).click();
    const fields = form.getByPlaceholder('Task', { exact: true });
    await fields.fill('First');
    await fields.press('Enter');
    await fields.last().fill('Second');
    const client = await page.context().newCDPSession(page);
    const touch = (type: 'touchStart' | 'touchEnd' | 'touchMove', x = 0, y = 0) => client.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x, y }] });
    async function hold(name: string) {
      const control = form.getByLabel(name, { exact: true }).last();
      await control.scrollIntoViewIfNeeded();
      const box = (await control.boundingBox())!;
      const x = box.x + box.width / 2, y = box.y + box.height / 2;
      await touch('touchStart', x, y);
      await page.waitForTimeout(600);
      return { x, y };
    }
    const menu = page.locator('.task-menu');
    await hold('Options for Second');
    await touch('touchEnd');
    await expect(menu.getByRole('button', { name: 'Move up' })).toBeVisible();
    // The menu is still there once the browser has sent everything that follows a touch.
    await page.waitForTimeout(100);
    await expect(menu).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(menu).toHaveCount(0);
    const { x, y } = await hold('Options for Second');
    const top = (await fields.first().boundingBox())!;
    await touch('touchMove', x, y - 20);
    await touch('touchMove', x, top.y + 10);
    await expect(page.locator('.task-lift')).toBeVisible();
    await touch('touchEnd');
    await expect(fields.first()).toHaveValue('Second');
    await expect(menu).toHaveCount(0);
  });
});

test('Add unassigned never assigns a selected agent, even on a double press', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Plan for later');
  await form.getByRole('button', { name: /^Assignee:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await form.getByRole('button', { name: 'Add unassigned' }).dblclick();
  await expect(form).toBeHidden();
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Plan for later', start: false }]);
  expect(state.agentPuts).toEqual([]);
});

test('keyboard shortcut starts once and a simulated 403 keeps the draft', async ({ page }, info) => {
  await mockTickets(page, []);
  const attempts: unknown[] = [];
  await page.route('**/ui/api/v1/threads', route => {
    if (route.request().method() !== 'POST') return route.fallback();
    attempts.push(route.request().postDataJSON());
    return route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'You cannot start an agent in this project.' } } });
  });
  await signIn(page, info);
  await page.keyboard.press('c');
  await expect(page.getByPlaceholder('Ticket title')).toBeFocused();
  await page.keyboard.type('Retry this later');
  await page.keyboard.press('Control+Enter');
  await expect(page.locator('.draft-ticket')).toContainText('Retry this later');
  await expect(page.locator('.draft-ticket [data-message="error"]')).toBeVisible();
  expect(attempts).toEqual([{ repository: 'fixture', task: 'Retry this later' }]);
});

test('the main action shortcut lives in help, not beside the other action', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await expect(page.getByRole('dialog')).not.toContainText('Ctrl ↵');
  await page.keyboard.press('Escape');
  await page.keyboard.press('?');
  await expect(page.getByRole('dialog')).toContainText('Submit new ticket Ctrl / ⌘ Enter');
});

test('Ctrl+Enter in the desktop picker chooses a person without starting the previous agent', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('For Alice');
  await page.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name: 'No one' }).press('ArrowDown');
  await expect(page.getByRole('menuitemradio', { name: 'Alice Ray' })).toBeFocused();
  await page.keyboard.press('Control+Enter');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Alice Ray');
  expect(state.created).toEqual([]);
});

test('removing the selected agent never silently starts the remaining one', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('Not for another agent');
  await page.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name: 'Codex' }).click();
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), agents: [{ ...agents[1], ready: true }], execution_ready: true } });
  });
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: No one', { timeout: 9000 });
  await expect(page.getByRole('button', { name: 'Start now' })).toBeDisabled();
  await title.press('Control+Enter');
  await expect(page.getByRole('dialog')).toBeHidden();
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Not for another agent', start: false }]);
});

for (const when of ['open', 'reopened', 'reopened after another page']) {
  const reopen = when !== 'open';
  test(`a delayed Todo keeps later edits in the ${when} form and storage`, async ({ page }, info) => {
    const state = await mockTickets(page, []);
    let release = () => {};
    const held = new Promise<void>(resolve => { release = resolve; });
    await page.route('**/ui/api/v1/threads', async route => {
      if (route.request().method() === 'POST') await held;
      await route.fallback();
    });
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('First task');
    await page.locator('#draft-assignee').click();
    await page.getByRole('menuitemradio', { name: 'No one' }).click();
    // A form built anew starts with an agent again, which changes the button's words.
    const add = page.getByRole('dialog').getByRole('button', { name: /^Add (unassigned|to Todo)$/ });
    await add.click();
    await expect(add).toBeDisabled();
    if (reopen) {
      await page.keyboard.press('Escape');
      await expect(title).toBeHidden();
      if (when === 'reopened after another page') {
        await page.getByRole('link', { name: 'Assets', exact: true }).click();
        await expect(page.getByRole('heading', { name: 'Assets', exact: true })).toBeVisible();
      }
      await page.locator('#new-request').click();
      await title.fill('Next task');
    }
    await page.getByRole('button', { name: 'Add success criteria' }).click();
    const criteria = page.getByLabel('Success criteria', { exact: true });
    await criteria.fill('Keep these words');
    release();
    await expect(page.locator('[data-thread-id="ticket-1"]')).toBeAttached();
    expect(state.created).toEqual([{ repository: 'fixture', task: 'First task', start: false }]);
    await expect(add).toBeEnabled();
    await expect(title).toHaveValue(reopen ? 'Next task' : 'First task');
    await expect(criteria).toHaveValue('Keep these words');
    await page.reload();
    await expect(page.locator('#new-request')).toBeVisible();
    await page.keyboard.press('c');
    await expect(title).toHaveValue(reopen ? 'Next task' : 'First task');
    await expect(criteria).toHaveValue('Keep these words');
  });
}

for (const [width, criteria] of [[1280, false], [320, true], [1280, true]] as const) test(`an offline agent keeps its readiness visible even with a long name at ${width}, criteria: ${criteria}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  await mockTickets(page, []);
  const label = 'Editorial review team '.repeat(5).trim();
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), agents: [agents[0], { ...agents[1], label }], execution_ready: true } });
  });
  await signIn(page, info);
  await page.keyboard.press('c');
  if (criteria) {
    await page.getByRole('button', { name: 'Add success criteria' }).click();
    await page.locator('#draft-criteria').fill('The plan has dates');
  }
  await page.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name: label }).click();
  const status = page.locator('#draft-assignee').getByText('(not ready)', { exact: true });
  await expect(status).toBeInViewport({ ratio: 1 });
  expect(await status.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('a delayed Todo that nobody edited clears the form it left', async ({ page }, info) => {
  await mockTickets(page, []);
  let release = () => {};
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async route => {
    if (route.request().method() === 'POST') await held;
    await route.fallback();
  });
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('Only task');
  await page.getByRole('dialog').getByRole('button', { name: 'Add unassigned' }).click();
  await page.keyboard.press('Escape');
  await expect(title).toBeHidden();
  release();
  await expect(page.locator('[data-thread-id="ticket-1"]')).toBeAttached();
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('');
});

test('long labels stay inside the form on a phone', async ({ page }, info) => {
  await page.setViewportSize({ width: 320, height: 640 });
  const labels = ['customer-communication-and-support', 'release-readiness-autumn'];
  await mockTickets(page, [todoRow('older', 'Older', { position: 1, labels })]);
  await signIn(page, info);
  await page.locator('#board-new-request').evaluate((button: HTMLElement) => button.click());
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByRole('button', { name: 'Labels', exact: true }).click();
  for (const label of labels) await page.getByRole('option', { name: label }).click();
  await page.keyboard.press('Escape');
  await expect(form.getByRole('button', { name: `Labels: ${labels.join(', ')}` })).toBeVisible();
  expect(await form.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
});

// holdAdd keeps the answer to each new Todo back until release. refuse answers it with a 403 instead of adding it.
async function holdAdd(page: Page, refuse = false) {
  const keys: (string | undefined)[] = [];
  let release = () => {};
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async route => {
    if (route.request().method() !== 'POST') return route.fallback();
    keys.push(route.request().headers()['idempotency-key']);
    await held;
    if (!refuse) return route.fallback();
    return route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'You cannot add tickets to this project.' } } });
  });
  return { keys, release };
}
// offer gives the signed-in person these projects, agents or both, from now on.
async function offer(page: Page, fields: { repositories?: string[]; agents?: { name: string; label: string; ready: boolean }[] }) {
  for (const path of ['**/ui/login', '**/ui/session']) {
    await page.route(path, async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), agents, execution_ready: true, ...fields } });
    });
  }
}
const addButton = (page: Page) => page.getByRole('dialog').getByRole('button', { name: /^Add (unassigned|to Todo)$/ });
async function visitAssets(page: Page) {
  await page.getByRole('link', { name: 'Assets', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Assets', exact: true })).toBeVisible();
}

test('leaving and coming back while a Todo is sent never adds it twice', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  const { keys, release } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await page.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
  await addButton(page).click();
  await expect(addButton(page)).toBeDisabled();
  await page.keyboard.press('Escape');
  await visitAssets(page);
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('First task');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
  await expect(addButton(page)).toBeDisabled();
  await expect(addButton(page)).toHaveAttribute('aria-busy', 'true');
  await expect(page.getByRole('button', { name: 'Save draft' })).toBeDisabled();
  await title.press('Control+Enter');
  release();
  // The answer belongs to the form that shows its words, also when that form was built anew.
  await expect(page.getByRole('dialog')).toBeHidden();
  await expect(page.locator('[data-thread-id="ticket-1"]')).toBeAttached();
  expect(keys).toHaveLength(1);
  expect(state.created).toEqual([{ repository: 'fixture', task: 'First task', start: false, owner: 'bob' }]);
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('');
});

test('a Todo answered on another page is not offered again', async ({ page }, info) => {
  await mockTickets(page, []);
  const { release } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await addButton(page).click();
  await page.keyboard.press('Escape');
  await visitAssets(page);
  release();
  await expect(page.locator('.action-toast')).toContainText('Added: First task');
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('');
});

test('a Todo sent again after a reload keeps its key, so the server adds it once', async ({ page }, info) => {
  await mockTickets(page, []);
  const { keys } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(title).toHaveValue('First task');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(2);
  expect(keys[0]).toBeTruthy();
  expect(keys[1]).toBe(keys[0]);
});

test('new words wait for the ticket before them, and can be saved as a draft', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  const { keys, release } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await addButton(page).click();
  await title.fill('Next task');
  await expect(addButton(page)).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Start now' })).toBeDisabled();
  await expect(page.getByRole('dialog').getByText('Wait for the previous ticket to finish sending.')).toBeVisible();
  await page.getByRole('button', { name: 'Save draft' }).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  release();
  await expect(page.locator('[data-thread-id="ticket-1"]')).toBeAttached();
  await expect(page.locator('.draft-ticket')).toHaveCount(1);
  await expect(page.locator('.draft-ticket')).toContainText('Next task');
  expect(keys).toHaveLength(1);
  expect(state.created).toHaveLength(1);
});

for (const where of ['the open form', 'another page']) {
  test(`a late refusal seen on ${where} names its ticket and keeps it as a draft`, async ({ page }, info) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await mockTickets(page, []);
    await offer(page, { repositories: ['fixture', 'garden'] });
    const { release } = await holdAdd(page, true);
    await signIn(page, info);
    await page.keyboard.press('c');
    const form = page.getByRole('dialog');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('Ticket for A');
    await page.locator('#draft-repository').click();
    await page.getByRole('option', { name: 'fixture' }).click();
    await addButton(page).click();
    await expect(addButton(page)).toBeDisabled();
    await page.locator('#draft-repository').click();
    await page.getByRole('option', { name: 'garden' }).click();
    await title.fill('Ticket for B');
    if (where === 'another page') {
      await page.keyboard.press('Escape');
      await visitAssets(page);
    }
    release();
    const message = (where === 'another page' ? page : form).locator('.action-toast');
    await expect(message).toBeVisible();
    await expect(message).toHaveText('Not added: Ticket for A. You cannot add tickets to this project. Draft kept.');
    await expect(page.locator('[data-announcer="assertive"]')).toContainText('Ticket for A');
    // The message has its own room in the form: it lies over none of the buttons.
    if (where === 'the open form') {
      await page.setViewportSize({ width: 844, height: 390 });
      await page.locator('#assign-request').scrollIntoViewIfNeeded();
      const box = (await message.boundingBox())!;
      for (const id of ['#draft-assignee', '#save-draft', '#add-ticket', '#assign-request']) {
        const button = (await page.locator(id).boundingBox())!;
        expect(button.y + button.height <= box.y || button.y >= box.y + box.height, id).toBe(true);
      }
    }
    if (where === 'another page') await page.locator('#new-request').click();
    await expect(title).toHaveValue('Ticket for B');
    await expect(form.locator('.draft-error')).toHaveCount(0);
    await expect(addButton(page)).toBeEnabled();
    await page.keyboard.press('Escape');
    await expect(form).toBeHidden();
    const draft = page.locator('.draft-ticket');
    await expect(draft).toHaveCount(1);
    await expect(draft).toContainText('Ticket for A');
    await expect(draft).not.toContainText('garden');
  });
}

test('a refusal on another page waits under the same words, without a second copy', async ({ page }, info) => {
  await mockTickets(page, []);
  const { release } = await holdAdd(page, true);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('Ticket for A');
  await addButton(page).click();
  await page.keyboard.press('Escape');
  await visitAssets(page);
  release();
  await expect(page.locator('.action-toast')).toHaveText('Not added: Ticket for A. You cannot add tickets to this project.');
  await page.locator('#new-request').click();
  await expect(page.getByPlaceholder('Ticket title')).toHaveValue('Ticket for A');
  await expect(page.getByRole('dialog').locator('.draft-error')).toHaveText('You cannot add tickets to this project.');
  await expect(page.locator('.draft-ticket')).toHaveCount(0);
});

test('another project clears a refusal about the old one', async ({ page }, info) => {
  await mockTickets(page, []);
  await offer(page, { repositories: ['fixture', 'garden'] });
  const { release } = await holdAdd(page, true);
  release();
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('Ticket for A');
  await page.locator('#draft-repository').click();
  await page.getByRole('option', { name: 'fixture' }).click();
  await addButton(page).click();
  const error = page.getByRole('dialog').locator('.draft-error');
  await expect(error).toHaveText('You cannot add tickets to this project.');
  await page.locator('#draft-repository').click();
  await page.getByRole('option', { name: 'garden' }).click();
  await expect(error).toHaveCount(0);
  await expect(addButton(page)).toBeEnabled();
});

test('a project that is gone says so and stops both ticket buttons, but not Save draft', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await offer(page, { repositories: ['fixture', 'garden'] });
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog');
  await page.getByPlaceholder('Ticket title').fill('Ticket for A');
  await page.locator('#draft-repository').click();
  await page.getByRole('option', { name: 'fixture' }).click();
  await expect(addButton(page)).toBeEnabled();
  await offer(page, { repositories: ['garden', 'orchard'] });
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  const why = 'This project is not available. Choose another project.';
  // The announcer keeps the same words for five seconds, so look only at the line people see.
  const reason = form.locator('#project-reason').filter({ hasText: why });
  await expect(reason).toBeVisible();
  expect((await reason.boundingBox())!.height).toBeGreaterThan(10);
  for (const button of [addButton(page), page.getByRole('button', { name: 'Start now' })]) {
    await expect(button).toBeDisabled();
    await expect(button).toHaveAccessibleDescription(new RegExp(why));
  }
  await page.getByPlaceholder('Ticket title').press('Control+Enter');
  await expect(form).toBeVisible();
  expect(state.created).toEqual([]);
  await expect(page.getByRole('button', { name: 'Save draft' })).toBeEnabled();
  await page.locator('#draft-repository').click();
  await page.getByRole('option', { name: 'garden' }).click();
  await expect(reason).toHaveCount(0);
  await expect(addButton(page)).toBeEnabled();
});

const template = (id: string, name: string) => ({ id, project: 'fixture', name, task: name, agent: '', can_edit: true, created_at: '2026-12-20T08:00:00Z', updated_at: '2026-12-20T08:00:00Z' });
const twins = ['Prepare the monthly customer newsletter for every regional office in English', 'Prepare the monthly customer newsletter for every regional office in Finnish'];
const mockTemplates = (page: Page) => page.route('**/ui/api/v1/templates**', route => route.fulfill({ json: { templates: twins.map((name, index) => template(`t${index}`, name)) } }));

for (const width of [320, 360, 365, 370, 375, 390]) {
  test(`the buttons stand in one line or two even columns at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await mockTickets(page, []);
    await signIn(page, info);
    await page.locator('#board-new-request').evaluate((button: HTMLElement) => button.click());
    const foot = page.locator('.request-send');
    await expect(foot).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    const box = async (id: string) => (await page.locator(id).boundingBox())!;
    const [save, add, start] = [await box('#save-draft'), await box('#add-ticket'), await box('#assign-request')];
    expect(add.y).toBe(start.y);
    if (save.y === add.y) {
      expect(save.x + save.width).toBeLessThan(add.x);
      expect(add.x + add.width).toBeLessThan(start.x);
    } else expect(Math.abs(add.width - start.width)).toBeLessThan(1);
    expect(start.x + start.width).toBeLessThanOrEqual(width - 16);
    for (const id of ['#save-draft', '#add-ticket', '#assign-request']) expect(await page.locator(id).evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  });
}

for (const [width, height, touch] of [[390, 844, true], [820, 1180, true], [844, 390, true], [1180, 820, true], [1440, 900, false]] as const) {
  test.describe(`templates at ${width}x${height}`, () => {
    test.use({ viewport: { width, height }, hasTouch: touch });
    test('names that start alike can be told apart, in rows a finger can hit', async ({ page }, info) => {
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await mockTickets(page, []);
      await mockTemplates(page);
      await signIn(page, info);
      await page.locator('#board-new-request').evaluate((button: HTMLElement) => button.click());
      await page.locator('#draft-template').click();
      const rows = page.getByRole('listbox', { name: 'Templates' }).getByRole('option');
      await expect(rows).toHaveCount(3);
      for (const name of twins) {
        const row = rows.filter({ hasText: name });
        expect(await row.locator('.assignee-option-name').evaluate(el => [el.scrollWidth - el.clientWidth, el.scrollHeight - el.clientHeight])).toEqual([0, 0]);
        await row.scrollIntoViewIfNeeded();
        await expect(row).toBeInViewport({ ratio: 1 });
        const bounds = (await row.boundingBox())!;
        expect(bounds.x).toBeGreaterThanOrEqual(0);
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width);
      }
      // On a phone the menu is a sheet, and a name may use all of its width.
      const sheet = page.locator('.assignee-sheet');
      if (await sheet.count()) expect(await rows.first().evaluate(row => row.closest('.assignee-sheet')!.clientWidth - row.clientWidth)).toBeLessThanOrEqual(48);
      if (touch) for (const row of await rows.all()) expect((await row.boundingBox())!.height).toBeGreaterThanOrEqual(44);
      await rows.filter({ hasText: twins[1] }).click();
      await expect(page.getByPlaceholder('Ticket title')).toHaveValue(twins[1]);
    });
  });
}

for (const width of [320, 390]) {
  test(`a long agent name uses the free room of its line at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await mockTickets(page, []);
    await offer(page, { agents: [agents[0], { ...agents[1], label: 'Editorial review team for every regional office' }] });
    await signIn(page, info);
    await page.locator('#board-new-request').evaluate((button: HTMLElement) => button.click());
    await page.locator('#draft-assignee').click();
    await page.getByRole('menuitemradio', { name: /Editorial/ }).click();
    await page.getByRole('button', { name: 'Due' }).click();
    await page.getByRole('button', { name: 'Tomorrow' }).click();
    const picker = page.locator('#draft-assignee');
    const status = picker.getByText('(not ready)', { exact: true });
    expect(await status.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    // The first two words, 'Editorial review', need about 116px.
    expect((await picker.locator('.assignee-name').boundingBox())!.width).toBeGreaterThan(80);
    // Nothing is left empty at the end of the picker's line.
    const free = await page.locator('.draft-chips').evaluate(row => {
      const chips = [...row.children].map(chip => chip.getBoundingClientRect());
      const mine = document.querySelector('#draft-assignee')!.getBoundingClientRect();
      return row.getBoundingClientRect().right - Math.max(...chips.filter(chip => chip.top < mine.bottom && chip.bottom > mine.top).map(chip => chip.right));
    });
    expect(free).toBeLessThanOrEqual(1);
  });
}

test('the window keeps Tab inside and gives focus back in a browser without checkVisibility', async ({ page }, info) => {
  const errors: string[] = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(() => { delete (Element.prototype as Partial<Element>).checkVisibility; });
  await mockTickets(page, []);
  await signIn(page, info);
  await page.locator('#new-request').click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await expect(form.getByPlaceholder('Ticket title')).toBeFocused();
  await form.getByRole('button', { name: 'Ticket privacy' }).focus();
  await page.keyboard.press('Shift+Tab');
  await expect(form.locator(':focus')).toHaveCount(1);
  await expect(form.getByRole('button', { name: 'Start now' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(form).toBeHidden();
  await expect(page.locator('body')).not.toBeFocused();
  expect(errors).toEqual([]);
});

// pick chooses an assignee in the open form.
async function pick(page: Page, name: string) {
  await page.locator('#draft-assignee').click();
  await page.getByRole('menuitemradio', { name, exact: true }).click();
}
const unreached = 'Could not reach Factory.';

async function reloadComposer(page: Page) {
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(page.getByPlaceholder('Ticket title')).toBeFocused();
}

for (const leave of ['reload', 'another page']) {
  test(`unsent assignee edit survives an earlier Todo on ${leave}`, async ({ page }, info) => {
    await mockTickets(page, []);
    const { keys, release } = await holdAdd(page, leave === 'reload');
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('Buy seeds');
    await pick(page, 'Alice Ray');
    await addButton(page).click();
    await expect.poll(() => keys.length).toBe(1);
    if (leave === 'reload') {
      release();
      await expect(page.getByRole('dialog')).toContainText('You cannot add tickets to this project.');
    }
    await pick(page, 'Bob Lee');
    if (leave === 'reload') {
      await reloadComposer(page);
    } else {
      await page.keyboard.press('Escape');
      await visitAssets(page);
      release();
      await expect(page.locator('.action-toast')).toContainText('Added: Buy seeds');
      await page.locator('#new-request').click();
    }
    await expect(title).toHaveValue('Buy seeds');
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
  });
}

test('a failed assignee write cannot bring back an earlier agent on reload', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('Buy seeds');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Any agent');
  await page.route('**/ui/api/v1/threads', route => route.fulfill({ status: 403, json: { error: { code: 'forbidden', message: 'You cannot add tickets to this project.' } } }), { times: 1 });
  await addButton(page).click();
  await expect(page.getByRole('dialog')).toContainText('You cannot add tickets to this project.');
  await page.evaluate(() => {
    const set = Storage.prototype.setItem;
    Storage.prototype.setItem = function (key, value) {
      if (this === sessionStorage && key === 'factory.compose.for.v1') throw new DOMException('Full', 'QuotaExceededError');
      set.call(this, key, value);
    };
  });
  await pick(page, 'Bob Lee');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
  await reloadComposer(page);
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: No one');
  await title.press('Control+Enter');
  await expect(page.getByRole('dialog')).toBeHidden();
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Buy seeds', start: false }]);
});

test('unsent assignee with only success criteria is kept', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await pick(page, 'Bob Lee');
  await page.getByRole('button', { name: 'Add success criteria' }).click();
  await page.locator('#draft-criteria').fill('Seeds arrive by Friday');
  await reloadComposer(page);
  await expect(page.locator('#draft-criteria')).toHaveValue('Seeds arrive by Friday');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
  await expect(page.getByRole('dialog').getByText('Draft kept')).toBeVisible();
});

test('unsent assignee read can fail repeatedly and recover without changing the owner', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('Buy seeds');
  await pick(page, 'Bob Lee');
  let fail = true;
  const path = '**/ui/api/v1/people';
  await page.route(path, route => fail ? route.fulfill({ status: 503 }) : route.fallback());
  await reloadComposer(page);
  const retry = page.getByRole('dialog').getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  await expect(page.getByRole('dialog')).toContainText('Could not load people.');
  const failed = page.waitForResponse(path);
  await retry.click();
  expect((await failed).status()).toBe(503);
  await expect(retry).toBeEnabled();
  await expect(addButton(page)).toBeDisabled();
  await page.getByPlaceholder('Ticket title').press('Control+Enter');
  expect(state.created).toEqual([]);
  fail = false;
  await retry.click();
  await expect(retry).toBeHidden();
  await expect(addButton(page)).toBeEnabled();
  await addButton(page).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  expect(state.created).toEqual([{ repository: 'fixture', task: 'Buy seeds', start: false, owner: 'bob' }]);
});

test('unsent assignee read failure still allows No one and agents', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('Buy seeds');
  await pick(page, 'Bob Lee');
  await page.route('**/ui/api/v1/people', route => route.abort());
  await reloadComposer(page);
  const retry = page.getByRole('dialog').getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  await pick(page, 'No one');
  await expect(retry).toBeHidden();
  await expect(addButton(page)).toBeEnabled();
  await pick(page, 'Codex');
  await expect(page.locator('#assign-request')).toBeEnabled();
});

for (const present of [true, false]) {
  test(`unsent assignee waits for people and ${present ? 'keeps the same owner' : 'drops a missing owner'}`, async ({ page }, info) => {
    const state = await mockTickets(page, []);
    await signIn(page, info);
    await page.keyboard.press('c');
    await page.getByPlaceholder('Ticket title').fill('Buy seeds');
    await pick(page, 'Bob Lee');
    let release = () => {};
    const held = new Promise<void>(resolve => { release = resolve; });
    await page.route('**/ui/api/v1/people', async route => {
      await held;
      await route.fulfill({ json: { people: [{ id: present ? 'bob' : 'other', name: present ? 'Robert Lee' : 'Bob Lee' }] } });
    });
    await reloadComposer(page);
    if (present) {
      await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
      await expect(page.locator('#draft-assignee')).toContainText('Bob Lee');
    }
    await expect(addButton(page)).toBeDisabled();
    await expect(page.locator('#assign-request')).toBeDisabled();
    await page.keyboard.press('Control+Enter');
    expect(state.created).toEqual([]);
    release();
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName(`Assignee: ${present ? 'Robert Lee' : 'No one'}`);
    if (!present) await expect(page.locator('[data-announcer="polite"]')).toContainText('Assignee unavailable. No one selected.');
    await expect(addButton(page)).toHaveAccessibleName('Add to Todo');
    await page.keyboard.press('Control+Enter');
    await expect(page.getByRole('dialog')).toBeHidden();
    expect(state.created).toEqual([{ repository: 'fixture', task: 'Buy seeds', start: false, ...(present ? { owner: 'bob' } : {}) }]);
    await reloadComposer(page);
    await expect(page.getByPlaceholder('Ticket title')).toHaveValue('');
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Any agent');
  });
}

for (const choice of ['No one', 'legacy', 'Codex', 'Claude Code (not ready)']) {
  test(`unsent assignee restores ${choice} without choosing a different agent`, async ({ page }, info) => {
    const state = await mockTickets(page, []);
    await signIn(page, info);
    await page.keyboard.press('c');
    await page.getByPlaceholder('Ticket title').fill('Plan for later');
    if (choice === 'legacy') await page.evaluate(() => sessionStorage.setItem('factory.compose.for.v1', JSON.stringify({ project: 'fixture', goal: '' })));
    else await pick(page, choice);
    if (choice === 'Codex') await offer(page, { agents: [{ ...agents[1], ready: true }] });
    await reloadComposer(page);
    if (choice === 'Codex') await expect(page.locator('[data-announcer="polite"]')).toContainText('Assignee unavailable. No one selected.');
    const offline = choice === 'Claude Code (not ready)';
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName(`Assignee: ${offline ? choice : 'No one'}`);
    await expect(page.locator('#assign-request')).toBeDisabled();
    await expect(addButton(page)).toHaveAccessibleName(offline ? 'Add unassigned' : 'Add to Todo');
    expect(state.created).toEqual([]);
  });
}

test('a Todo for a person keeps its owner and key over a reload, also before the people are read', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  const { keys, release } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await pick(page, 'Alice Ray');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  let tell = () => {};
  const told = new Promise<void>(resolve => { tell = resolve; });
  await page.route('**/ui/api/v1/people', async route => { await told; await route.fallback(); });
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(title).toHaveValue('First task');
  const picker = page.locator('#draft-assignee');
  await expect(picker).toHaveAccessibleName('Assignee: Alice Ray');
  const read = page.waitForResponse('**/ui/api/v1/people');
  tell();
  await read;
  await picker.click();
  await expect(page.getByRole('menuitemradio', { name: 'Bob Lee' })).toBeVisible();
  await expect(page.getByRole('menuitemradio', { name: 'Alice Ray' })).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(picker).toHaveAccessibleName('Assignee: Alice Ray');
  release();
  await addButton(page).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  expect(keys).toHaveLength(2);
  expect(keys[1]).toBe(keys[0]);
  expect(state.created.at(-1)).toEqual({ repository: 'fixture', task: 'First task', start: false, owner: 'alice' });
});

test('a person who is gone after a reload is dropped, not replaced', async ({ page }, info) => {
  await mockTickets(page, []);
  const { keys } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('First task');
  await pick(page, 'Alice Ray');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  let tell = () => {};
  const told = new Promise<void>(resolve => { tell = resolve; });
  await page.route('**/ui/api/v1/people', async route => { await told; await route.fulfill({ json: { people: [{ id: 'bob', name: 'Bob Lee' }] } }); });
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Alice Ray');
  tell();
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: No one');
  await expect(page.getByPlaceholder('Ticket title')).toHaveValue('First task');
});

test('a named agent stays picked over a reload, and is dropped when it is gone', async ({ page }, info) => {
  await mockTickets(page, []);
  const { keys } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('First task');
  await pick(page, 'Codex');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  const again = async () => {
    await page.reload();
    await expect(page.locator('#new-request')).toBeVisible();
    await page.keyboard.press('c');
  };
  await again();
  const picker = page.locator('#draft-assignee');
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  // A session that does not tell its agents says nothing about whether this one is gone, and it is not swapped for any other.
  await offer(page, { agents: undefined });
  await again();
  await expect(picker).toHaveAccessibleName('Assignee: Codex');
  await expect(page.getByRole('button', { name: 'Start now' })).toBeDisabled();
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(2);
  expect(keys[1]).toBe(keys[0]);
  await offer(page, { agents: [agents[1], { name: 'pi', label: 'Pi', ready: true }] });
  await again();
  await expect(picker).toHaveAccessibleName('Assignee: No one');
});

for (const stuck of ['ticket', 'goal', 'details'] as const) {
  test(`a Todo whose ${stuck} request never answers ends after 30 seconds and can be tried again`, async ({ page }, info) => {
    await page.clock.install();
    const state = await mockTickets(page, []);
    const keys: (string | undefined)[] = [];
    let hold = true;
    let release = () => {};
    const held = new Promise<void>(resolve => { release = resolve; });
    let waits = 0;
    const wait = async () => { if (hold) { waits++; await held; } };
    await page.route('**/ui/api/v1/goals**', route => route.fulfill({ json: { goals: [{ id: 'g1', project: 'fixture', name: 'Spring', status: 'active', done_count: 0, total_count: 0 }] } }));
    await page.route('**/ui/api/v1/threads', async route => {
      if (route.request().method() !== 'POST') return route.fallback();
      keys.push(route.request().headers()['idempotency-key']);
      if (stuck === 'ticket') await wait();
      return route.fallback();
    });
    await page.route('**/ui/api/v1/threads/*/goal', async route => {
      if (stuck === 'goal') await wait();
      await route.fulfill({ json: {} });
    });
    await page.route('**/ui/api/v1/threads/*/due-date', async route => {
      if (stuck === 'details') await wait();
      await route.fulfill({ json: {} });
    });
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('First task');
    if (stuck === 'goal') {
      await page.locator('#draft-goal').click();
      await page.getByRole('option', { name: 'Spring' }).click();
    }
    if (stuck === 'details') {
      await page.getByRole('button', { name: 'Due' }).click();
      await page.getByRole('button', { name: 'Tomorrow' }).click();
    }
    await addButton(page).click();
    await expect.poll(() => waits).toBe(1);
    await page.clock.fastForward(25_000);
    await expect(addButton(page)).toBeDisabled();
    await page.clock.fastForward(6_000);
    const error = page.getByRole('dialog').locator('.draft-error');
    await expect(error).toHaveText(unreached);
    await expect(title).toHaveValue('First task');
    await expect(addButton(page)).toBeEnabled();
    // The late answer changes nothing.
    hold = false;
    release();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await expect(error).toHaveText(unreached);
    await expect(title).toHaveValue('First task');
    await expect(page.locator('.action-toast')).toHaveCount(0);
    await addButton(page).click();
    await expect(page.getByRole('dialog')).toBeHidden();
    await expect(page.locator('.action-toast')).toContainText('Added: First task');
    expect(keys).toHaveLength(2);
    expect(keys[1]).toBe(keys[0]);
    expect(state.created.every(ticket => ticket.task === 'First task')).toBe(true);
  });
}

test('new words can be sent after a ticket that got no answer, whose late answer leaves them alone', async ({ page }, info) => {
  await page.clock.install();
  await mockTickets(page, []);
  const keys: (string | undefined)[] = [];
  let release = () => {};
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/threads', async route => {
    if (route.request().method() !== 'POST') return route.fallback();
    keys.push(route.request().headers()['idempotency-key']);
    if (keys.length === 1) await held;
    return route.fallback();
  });
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('First task');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  await title.fill('Next task');
  await expect(addButton(page)).toBeDisabled();
  await page.clock.fastForward(31_000);
  await expect(page.getByRole('dialog').locator('.action-toast')).toHaveText(`Not added: First task. ${unreached} Draft kept.`);
  await expect(addButton(page)).toBeEnabled();
  release();
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await expect(title).toHaveValue('Next task');
  await addButton(page).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  expect(keys).toHaveLength(2);
  expect(keys[1]).not.toBe(keys[0]);
  await expect(page.locator('.draft-ticket')).toHaveCount(1);
  await expect(page.locator('.draft-ticket')).toContainText('First task');
});

test('a project Factory chose stays with the words when another takes its place', async ({ page }, info) => {
  const state = await mockTickets(page, []);
  await offer(page, { repositories: ['fixture'] });
  const { release } = await holdAdd(page, true);
  await signIn(page, info);
  await page.keyboard.press('c');
  const form = page.getByRole('dialog');
  const project = page.locator('#draft-repository');
  const seen = async (repositories: string[]) => {
    await offer(page, { repositories });
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  };
  await expect(project).toContainText('fixture');
  // An empty form follows the list.
  await seen(['garden']);
  await expect(project).toContainText('garden');
  await seen(['fixture']);
  await expect(project).toContainText('fixture');
  await page.getByPlaceholder('Ticket title').fill('Ticket for A');
  await addButton(page).click();
  await seen(['garden']);
  const gone = form.locator('.draft-error', { hasText: 'This project is not available. Choose another project.' });
  await expect(gone).toBeVisible();
  await expect(project).toContainText('fixture');
  release();
  // The refusal is about the project it was sent with, which the form still shows.
  await expect(form.locator('.draft-error', { hasText: 'You cannot add tickets to this project.' })).toBeVisible();
  await expect(project).toContainText('fixture');
  await expect(addButton(page)).toBeDisabled();
  await page.reload();
  await expect(page.locator('#new-request')).toBeVisible();
  await page.keyboard.press('c');
  await expect(project).toContainText('fixture');
  await expect(gone).toBeVisible();
  await project.click();
  await page.getByRole('option', { name: 'garden' }).click();
  await expect(gone).toHaveCount(0);
  await expect(addButton(page)).toBeEnabled();
  expect(state.created).toEqual([]);
});

// signInAs signs this browser in again from another tab, as the same person or as the operator.
async function signInAs(page: Page, info: TestInfo, who: 'same' | 'other') {
  const fixture = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
  await page.context().clearCookies();
  const tab = await page.context().newPage();
  await tab.goto(fixture.url);
  await tab.getByLabel('Access token').fill(who === 'same' ? fixture.submitterToken : fixture.token);
  await tab.getByRole('button', { name: 'Sign in' }).click();
  await expect(tab.getByLabel('Access token')).toHaveCount(0);
  await tab.close();
}
const stored = (page: Page) => page.evaluate(() => JSON.stringify(Object.entries(sessionStorage)));

for (const who of ['same', 'other'] as const) {
  test(`unsent words and their attempt ${who === 'same' ? 'stay for the same person' : 'are gone for someone else'} who signed in from another tab`, async ({ page }, info) => {
    await mockTickets(page, []);
    const { keys } = await holdAdd(page);
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('Secret draft');
    await page.getByRole('button', { name: 'Save draft' }).click();
    await expect(page.getByRole('dialog')).toBeHidden();
    await page.locator('#new-request').click();
    await title.fill('Secret task');
    await pick(page, 'Bob Lee');
    await addButton(page).click();
    await expect.poll(() => keys.length).toBe(1);
    await reopen(page, () => signInAs(page, info, who));
    await expect(page.locator('#new-request')).toBeVisible();
    await page.locator('#new-request').click();
    if (who === 'other') {
      await expect(title).toHaveValue('');
      await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Any agent');
      await expect(page.locator('.draft-ticket')).toHaveCount(0);
      expect(await stored(page)).not.toContain('Secret');
      return;
    }
    await expect(title).toHaveValue('Secret task');
    await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Bob Lee');
    await expect(page.locator('.draft-ticket')).toContainText('Secret draft');
    await addButton(page).click();
    await expect.poll(() => keys.length).toBe(2);
    expect(keys[1]).toBe(keys[0]);
  });
}

test('an open tab keeps unsent words when the same person signs in again elsewhere', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('My words');
  await page.evaluate(() => { (window as unknown as { old: boolean }).old = true; });
  // Between the two sign-ins this tab must not ask, or it would find no one signed in.
  await page.route('**/ui/session', () => {});
  await signInAs(page, info, 'same');
  await page.unroute('**/ui/session');
  await mockTickets(page, []);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await page.waitForFunction(() => !(window as unknown as { old?: boolean }).old);
  await expect(page.locator('#new-request')).toBeVisible();
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('My words');
});

for (const who of ['same', 'other'] as const) {
  test(`an open tab that finds no one signed in ${who === 'same' ? 'keeps unsent words for the same person' : 'drops them for someone else'}`, async ({ page }, info) => {
    const fixture = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8')) as Runtime;
    await mockTickets(page, []);
    await signIn(page, info);
    await page.keyboard.press('c');
    const title = page.getByPlaceholder('Ticket title');
    await title.fill('My words');
    await page.context().clearCookies();
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    const token = page.getByLabel('Access token');
    await expect(token).toBeVisible();
    await expect(title).toHaveCount(0);
    await token.fill(who === 'same' ? fixture.submitterToken : fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.locator('#new-request')).toBeVisible();
    await page.locator('#new-request').click();
    await expect(title).toHaveValue(who === 'same' ? 'My words' : '');
    if (who === 'other') expect(await stored(page)).not.toContain('My words');
  });
}

test('someone else who must first choose a password does not get the words of the person before', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('My words');
  await expect.poll(() => stored(page)).toContain('My words');
  await page.route('**/ui/session', route => route.fulfill({ json: { authenticated: true, role: 'submitter', csrf: 'mock', principal_id: 'someone-else', must_change_password: true } }));
  await page.reload();
  await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
  expect(await stored(page)).not.toContain('My words');
});

test('words stored before they had an owner are kept once, but not the attempt', async ({ page }, info) => {
  await mockTickets(page, []);
  const { keys } = await holdAdd(page);
  await signIn(page, info);
  await page.keyboard.press('c');
  const title = page.getByPlaceholder('Ticket title');
  await title.fill('Older words');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(1);
  await page.evaluate(() => sessionStorage.removeItem('factory.unsent.owner.v1'));
  await reopen(page);
  await expect(page.locator('#new-request')).toBeVisible();
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('Older words');
  await addButton(page).click();
  await expect.poll(() => keys.length).toBe(2);
  expect(keys[1]).not.toBe(keys[0]);
  // Now they have an owner, so the next person does not get them.
  await reopen(page, () => signInAs(page, info, 'other'));
  await expect(page.locator('#new-request')).toBeVisible();
  await page.locator('#new-request').click();
  await expect(title).toHaveValue('');
});

test('a refusal after adding by keyboard leaves focus on the button', async ({ page }, info) => {
  await mockTickets(page, []);
  const { keys, release } = await holdAdd(page, true);
  await signIn(page, info);
  await page.keyboard.press('c');
  await page.getByPlaceholder('Ticket title').fill('First task');
  await addButton(page).focus();
  await page.keyboard.press('Enter');
  await expect(addButton(page)).toBeDisabled();
  await expect(addButton(page)).toBeFocused();
  // Pressing it again while it waits sends nothing.
  await page.keyboard.press('Enter');
  await page.keyboard.press('Control+Enter');
  release();
  await expect(page.getByRole('dialog').locator('.draft-error')).toHaveText('You cannot add tickets to this project.');
  await expect(addButton(page)).toBeFocused();
  await expect(addButton(page)).toBeEnabled();
  expect(keys).toHaveLength(1);
});
