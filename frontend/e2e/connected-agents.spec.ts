import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import { openAccount } from './controls.js';
import { openReview, result } from './review-mock.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The agents a person connects to Factory with a key: the part of Users where they do it, and how the work of
// such an agent is signed. The account routes are mocked, except in the last test.
type Agent = { id: string; name: string; created_at: string; last_used_at?: string };
type Mock = { agents: Agent[]; creates: unknown[]; removes: unknown[]; refuseCreate?: { status: number; code: string; message: string }; failRemove?: boolean; failList?: boolean };

const base = '/ui/api/v1/account/agents';
const key = 'factory_' + 'k3Yq9'.repeat(8);
const section = (page: Page) => page.getByRole('main');
const mine = (page: Page) => section(page).getByRole('list', { name: 'Agents', exact: true }).getByRole('listitem').filter({ hasText: 'Only you' });
async function add(page: Page) {
  await section(page).getByRole('button', { name: 'Add agent' }).click();
  await expect(section(page).getByRole('button', { name: 'Factory runs it' })).toHaveCount(0);
  await section(page).getByLabel('Name', { exact: true }).fill('Release bot');
}
const sizes = [{ width: 1280, height: 900 }, { width: 390, height: 844 }];

async function mockAgents(page: Page, agents: Agent[] = []): Promise<Mock> {
  const mock: Mock = { agents, creates: [], removes: [] };
  await page.route(`**${base}`, (route) => {
    if (route.request().method() === 'GET') return mock.failList ? route.fulfill({ status: 503, json: { error: { code: 'agents_unavailable', message: 'Unavailable.' } } }) : route.fulfill({ json: { agents: mock.agents } });
    const body = route.request().postDataJSON() as { name: string };
    mock.creates.push(body);
    if (mock.refuseCreate) return route.fulfill({ status: mock.refuseCreate.status, json: { error: mock.refuseCreate } });
    const agent = { id: `agent-${mock.creates.length}`, name: body.name, created_at: new Date().toISOString() };
    mock.agents = [...mock.agents, agent];
    return route.fulfill({ status: 201, json: { agent, key } });
  });
  await page.route(`**${base}/remove`, (route) => {
    const body = route.request().postDataJSON() as { id: string };
    mock.removes.push(body);
    if (mock.failRemove) return route.fulfill({ status: 503, json: { error: { code: 'agents_unavailable', message: 'Unavailable.' } } });
    mock.agents = mock.agents.filter(({ id }) => id !== body.id);
    return route.fulfill({ json: { removed: true } });
  });
  return mock;
}

async function openAgents(page: Page) {
  await page.evaluate(() => { window.location.hash = '#users'; });
  await expect(page.getByRole('heading', { name: 'Users', level: 1, exact: true })).toBeVisible();
}

async function noProblems(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  }
}

for (const size of sizes) {
  test(`a person connects an agent and sees when it arrives at ${size.width}`, async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await page.setViewportSize(size);
    const mock = await mockAgents(page);
    await mockTickets(page, []);
    await signIn(page, test.info());
    await openAgents(page);
    await noProblems(page);
    await add(page);
    await section(page).getByRole('button', { name: 'Get command', exact: true }).click();

    const panel = section(page).getByRole('region', { name: 'Run this where Release bot works', exact: true });
    await expect(panel).toBeFocused();
    expect(mock.creates).toEqual([{ name: 'Release bot' }]);
    const command = `claude mcp add --transport http factory ${new URL(page.url()).origin}/ui/api/mcp --header "Authorization: Bearer ${key}"`;
    await expect(panel.getByRole('group', { name: 'connect command' })).toHaveText(command);
    await panel.getByRole('button', { name: 'Copy connect command', exact: true }).click();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(command);
    await expect(panel).toContainText('Waiting for the first call');
    await panel.getByText('Not Claude Code?', { exact: true }).click();
    await expect(panel.getByRole('group', { name: 'header' })).toHaveText(`Bearer ${key}`);
    await noProblems(page);

    // The first call the agent makes turns the panel into good news, and takes the key off the page.
    mock.agents = [{ ...mock.agents[0], last_used_at: new Date().toISOString() }];
    await expect(section(page).getByRole('heading', { name: 'Release bot is connected', exact: true })).toBeVisible({ timeout: 10_000 });
    await expect(page.locator('body')).not.toContainText(key);
    await noProblems(page);
    await section(page).getByRole('button', { name: 'Done', exact: true }).click();
    await expect(mine(page)).toHaveText([/Release bot.*Just now/]);
  });
}

test('an agent is disconnected only after a second press, and stays when that fails', async ({ page }) => {
  const at = '2026-12-20T09:00:00Z';
  const mock = await mockAgents(page, [{ id: 'one', name: 'Release bot', created_at: at, last_used_at: at }, { id: 'two', name: 'Laptop', created_at: at }]);
  await mockTickets(page, []);
  await signIn(page, test.info());
  await openAgents(page);
  await section(page).getByRole('button', { name: 'Disconnect Release bot', exact: true }).click();
  const confirm = section(page).getByRole('group', { name: 'Disconnect Release bot', exact: true });
  await expect(confirm.getByRole('button', { name: 'Disconnect', exact: true })).toBeFocused();
  await noProblems(page);
  await confirm.getByRole('button', { name: 'Keep', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  expect(mock.removes).toEqual([]);

  mock.failRemove = true;
  await section(page).getByRole('button', { name: 'Disconnect Release bot', exact: true }).click();
  await confirm.getByRole('button', { name: 'Disconnect', exact: true }).click();
  await expect(section(page).getByText('Release bot is still connected. Try again.', { exact: true })).toBeVisible();
  await expect(mine(page)).toHaveCount(2);
  mock.failRemove = false;
  await confirm.getByRole('button', { name: 'Disconnect', exact: true }).click();
  await expect(mine(page)).toHaveText([/Laptop/]);
  await expect(section(page).getByRole('heading', { name: 'Agents', exact: true })).toBeFocused();
  expect(mock.removes).toEqual([{ id: 'one' }, { id: 'one' }]);
});

test('a refused name keeps the text, and a list that does not load can be tried again', async ({ page }) => {
  const mock = await mockAgents(page);
  mock.failList = true;
  mock.refuseCreate = { status: 409, code: 'too_many_agents', message: 'You have 10 connected agents. Disconnect one first.' };
  await mockTickets(page, []);
  await signIn(page, test.info());
  await openAgents(page);
  await expect(page.getByText('Factory could not load your connected agents. Check your connection.', { exact: true })).toBeVisible();
  await expect(mine(page)).toHaveCount(0);
  mock.failList = false;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await add(page);
  const field = section(page).getByLabel('Name', { exact: true });
  await field.fill('Desk');
  await field.press('Enter');
  await expect(section(page).getByText(mock.refuseCreate.message, { exact: true })).toBeVisible();
  await expect(field).toHaveValue('Desk');
  await expect(field).toHaveAttribute('aria-invalid', 'true');
});

test('a ticket and a comment name the agent and the person it worked for', async ({ page }) => {
  await mockTickets(page, [{ ...todoRow('filed', 'Water the plants\n\nEvery Friday.'), via: 'Release bot', via_for: 'Alice Ray' } as ReturnType<typeof todoRow>]);
  await page.route('**/ui/api/v1/threads/filed/entries**', (route) => route.fulfill({ json: { entries: [
    { id: 'c1', kind: 'comment', author: 'alice', author_name: 'Alice Ray', author_kind: 'person', via: 'Release bot', body: 'The can is in the shed.', created_at: '2026-12-20T09:00:00Z' },
    { id: 'c2', kind: 'comment', author: 'alice', author_name: 'Alice Ray', author_kind: 'person', body: 'Thanks.', created_at: '2026-12-20T09:05:00Z' },
  ], has_more: false, next_cursor: '' } }));
  await signIn(page, test.info());
  await page.evaluate(() => { window.location.hash = '#request/filed'; });
  const sheet = page.locator('.thread-result');
  await expect(sheet.locator('.ticket-story .discussion-byline')).toContainText('Release bot, for Alice Ray');
  const said = sheet.getByRole('list', { name: 'Discussion' }).getByRole('listitem');
  await expect(said.nth(0).locator('.discussion-byline')).toContainText('Release bot, for Alice Ray');
  await expect(said.nth(0).locator('.comment-avatar')).toHaveClass(/agent/);
  await expect(said.nth(1).locator('.discussion-byline')).not.toContainText('Release bot');
  await expect(said.nth(1).locator('.comment-avatar')).not.toHaveClass(/agent/);
});

test('only the first run of a ticket an agent filed is signed by that agent', async ({ page }) => {
  const thread = { via: 'Release bot', via_for: 'Alice Ray' };
  await openReview(page, { thread, jobs: [result({ id: 'run-1' }), result({ id: 'run-2' })] });
  await page.route('**/ui/api/v1/threads/*/entries**', (route) => route.fulfill({ json: { entries: ['run-1', 'run-2'].map((job) => (
    { id: job + ':request', kind: 'request', job_id: job, author: 'bob', author_name: 'Bob Lee', author_kind: 'person', body: 'Words of ' + job, created_at: '2026-12-20T09:00:00Z' })), has_more: false, next_cursor: '' } }));
  await page.evaluate(() => { window.location.hash = '#requests'; });
  await page.evaluate(() => { window.location.hash = '#request/safer-approve'; });
  const said = page.getByRole('list', { name: 'Discussion' }).getByRole('listitem');
  await expect(page.locator('.ticket-story > li').filter({ hasText: 'Words of run-1' }).locator('.discussion-byline')).toContainText('Release bot, for Alice Ray');
  await expect(said.filter({ hasText: 'Words of run-2' }).locator('.discussion-byline')).toContainText('Bob Lee');
  await expect(said.filter({ hasText: 'Words of run-2' }).locator('.discussion-byline')).not.toContainText('Release bot');
});

test('a sign-in with a shared token has no agents of its own', async ({ page }) => {
  const { url, submitterToken } = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(url);
  await page.getByLabel('Access token').fill(submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const answer = page.waitForResponse(`**${base}`);
  await openAgents(page);
  expect((await answer).status()).toBeGreaterThanOrEqual(400);
  await expect(mine(page)).toHaveCount(0);
  await expect(page.locator('[data-page="users"] .list-error')).toHaveCount(0);
});

test('a real key works until its person disconnects the agent', async ({ page, request }) => {
  test.skip(process.env.FACTORY_E2E_SETUP_DIR !== '1', 'Dedicated setup-directory fixture');
  const { url, operatorPassword } = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(url);
  await page.getByLabel('Email or username', { exact: true }).fill('operator');
  await page.getByLabel('Password', { exact: true }).fill(operatorPassword!);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await openAccount(page);
  await page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Users', exact: true }).click();
  await page.getByRole('button', { name: 'Add agent' }).click();
  await page.getByRole('button', { name: 'I run it' }).click();
  await section(page).getByLabel('Name', { exact: true }).fill('Release bot');
  await section(page).getByRole('button', { name: 'Get command', exact: true }).click();
  const words = await section(page).getByRole('group', { name: 'connect command' }).textContent();
  const [, address, bearer] = /(http\S+) --header "Authorization: (Bearer \S+)"/.exec(words!)!;
  const call = () => request.post(address, {
    headers: { Authorization: bearer, Accept: 'application/json, text/event-stream', 'MCP-Protocol-Version': '2025-11-25' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'create_ticket', arguments: { folder: 'fixture', text: 'Water the plants' } } },
  });
  const answer = await call();
  expect(answer.status()).toBe(200);
  expect(await answer.text()).not.toContain('"isError":true');
  await expect(section(page).getByRole('heading', { name: 'Release bot is connected', exact: true })).toBeVisible({ timeout: 10_000 });
  await section(page).getByRole('button', { name: 'Done', exact: true }).click();
  await section(page).getByRole('button', { name: 'Disconnect Release bot', exact: true }).click();
  await section(page).getByRole('group', { name: 'Disconnect Release bot' }).getByRole('button', { name: 'Disconnect', exact: true }).click();
  await expect(mine(page)).toHaveCount(0);
  expect((await call()).status()).toBe(401);
});
