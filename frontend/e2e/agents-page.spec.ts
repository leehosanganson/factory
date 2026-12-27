import AxeBuilder from '@axe-core/playwright';
import { claude, codex, mockAgents, nothingChosen, openAgent, signInAs, working } from './agents-mock.js';
import { chooseOption, nativeField } from './controls.js';
import { expect, test } from './fixture.js';
import { todoRow } from './tickets-mock.js';
import type { Page } from '@playwright/test';

// Teammates and agent details: one list for everyone, and a page for each agent where the admin names it and sets what it runs on.
const sizes = [{ width: 1280, height: 900 }, { width: 390, height: 844 }];
const main = (page: Page) => page.locator('[data-page="agents"]');
const list = (page: Page) => page.getByRole('list', { name: 'Agents', exact: true });
const row = (page: Page, name: string) => list(page).getByRole('listitem').filter({ has: page.getByText(name, { exact: true }) });
const title = (page: Page) => main(page).getByRole('heading', { level: 2 }).first();
const fact = (page: Page, name: string) => main(page).locator('.agent-rows > li').filter({ has: page.locator('strong').getByText(name, { exact: true }) }).locator('.agent-row > span');
const model = (page: Page) => page.getByRole('region', { name: 'AI model', exact: true });
const mark = (page: Page) => main(page).locator('.agent-head [data-face]');

async function noProblems(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  }
}

async function openAgents(page: Page) {
  // The phone bar's More, not the one a card on the Board shows when the mouse is over it.
  const more = page.locator('.phone-bar').getByRole('button', { name: 'More', exact: true });
  if (await more.isVisible()) await more.click();
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Teammates', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Teammates', level: 1, exact: true })).toBeFocused();
  await expect(page.getByRole('dialog', { name: 'Account menu' })).toHaveCount(0);
}

for (const size of sizes) {
  for (const role of ['submitter', 'operator'] as const) {
    test(`${role} opens an agent from the list at ${size.width}`, async ({ page }, info) => {
      await page.setViewportSize(size);
      await mockAgents(page, [claude({ custom: 'Toast', initials: 'TO' }), codex({ settings: nothingChosen(), isolation: 'process' })],
        { rows: [working('hours', 'Update weekend opening hours', 'Toast'), todoRow('later', 'Bake bread')] });
      await signInAs(page, info, role);
      await openAgents(page);
      await expect(row(page, 'Toast')).toHaveText('TOToastClaude CodeWorking');
      await expect(row(page, 'Codex')).toHaveText('CXCodexCodexNot ready');
      await expect(page.locator('[data-page="teammates"]').getByRole('textbox')).toHaveCount(0);
      await noProblems(page);

      await row(page, 'Toast').getByRole('link').click();
      await expect(page).toHaveURL(/#agents\/claude$/);
      await expect(title(page)).toHaveText('Toast');
      await expect(title(page)).toBeFocused();
      await expect(mark(page)).toHaveText('TO');
      await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Working');
      await expect(fact(page, 'Program')).toHaveText('Claude Code');
      await expect(main(page)).not.toContainText(/Computer|API key|AI service|sonnet/);
      await expect(main(page).getByRole('button', { name: 'Edit agent', exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
      await expect(main(page).getByRole('link', { name: 'Model settings' })).toHaveCount(role === 'operator' ? 1 : 0);
      await noProblems(page);

      await main(page).getByRole('region', { name: 'Current ticket' }).getByRole('link', { name: /Update weekend opening hours/ }).click();
      await expect(page).toHaveURL(/#request\/hours$/);
      await page.goBack();
      await main(page).getByRole('link', { name: 'Back to Teammates' }).click();
      await row(page, 'Codex').getByRole('link').click();
      await expect(title(page)).toHaveText('Codex');
      await expect(main(page).getByRole('region', { name: 'Current ticket' })).toHaveCount(0);
      await expect(model(page)).toHaveCount(0);
    });
  }

  test(`the admin names an agent, and its mark follows everywhere, at ${size.width}`, async ({ page }, info) => {
    await page.setViewportSize(size);
    const mock = await mockAgents(page, [claude(), codex()], { rows: [todoRow('bread', 'Bake bread')] });
    await openAgent(page, '#agents/claude', info);
    const edit = main(page).getByRole('button', { name: 'Edit agent', exact: true });
    if (size.width < 640) for (const small of [edit, main(page).getByRole('link', { name: 'Back to Teammates' })]) {
      const box = (await small.boundingBox())!;
      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
    }
    await edit.click();
    const dialog = page.getByRole('dialog', { name: 'Edit agent', exact: true });
    const name = dialog.getByLabel('Name', { exact: true });
    const initials = dialog.getByLabel('Initials', { exact: true });
    const preview = dialog.locator('[data-face]');
    await expect(name).toBeFocused();
    await expect(name).toHaveValue('Claude Code');
    await name.fill('Toast');
    await expect(preview).toHaveText('TT');
    await initials.fill('to');
    await expect(preview).toHaveText('TO');
    await noProblems(page);
    if (size.width < 640) expect((await dialog.getByRole('button', { name: 'Save', exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44);

    // A name the server refuses stays in the form, with the reason.
    mock.refuse = { action: 'name', status: 409, code: 'name_taken', message: 'Another agent has this name.' };
    await page.keyboard.press('Enter');
    await expect(dialog.locator('[data-message="error"]')).toHaveText('Another agent has this name.');
    await expect(name).toHaveValue('Toast');
    mock.refuse = undefined;
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    expect(mock.writes.at(-1)).toEqual({ action: 'name', agent: 'claude', name: 'Toast', initials: 'to' });
    await expect(edit).toBeFocused();
    await expect(title(page)).toHaveText('Toast');
    await expect(mark(page)).toHaveText('TO');
    // The program keeps its own row, and nobody needed the test to run again.
    await expect(fact(page, 'Program')).toHaveText('Claude Code');
    await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Ready');

    // The picker on the Board knows the agent by its name and letters.
    await page.evaluate(() => { window.location.hash = '#workbench'; });
    await page.locator('[data-thread-id="bread"]').locator('xpath=ancestor::article[1]').getByRole('button', { name: 'Assignee: No one' }).click();
    const option = page.getByRole('menu', { name: 'Assignee' }).getByRole('menuitemradio', { name: /^Toast/ });
    await expect(option.locator('[data-face]')).toHaveText('TO');
    await page.keyboard.press('Escape');

    // An empty name gives the program's name back.
    await page.evaluate(() => { window.location.hash = '#agents/claude'; });
    await edit.click();
    await name.fill('');
    await initials.fill('');
    await expect(preview).toHaveText('CC');
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(title(page)).toHaveText('Claude Code');
  });

  test(`the admin changes a saved model separately at ${size.width}`, async ({ page }, info) => {
    await page.setViewportSize(size);
    const mock = await mockAgents(page, [claude(), codex({ models: [{ provider: 'anthropic', model: 'haiku' }], keyProviders: ['anthropic'], custom: 'Rye' })]);
    await openAgent(page, '#agents/claude', info);
    await expect(model(page)).toHaveCount(0);
    await main(page).getByRole('link', { name: 'Model settings' }).click();
    await expect(model(page).locator('.model-state')).toHaveText('In use');
    // Both agents use the one saved key, so the form names the other before it is replaced or removed.
    await expect(model(page).getByText('Removing or replacing this key also affects Rye.')).toBeVisible();
    await noProblems(page);
    await chooseOption(model(page).getByLabel('Model', { exact: true }), { label: 'opus' });
    await expect(model(page).locator('.model-state')).toHaveText('Unsaved');
    mock.failure = 'authentication_rejected';
    await model(page).getByRole('button', { name: 'Use this model', exact: true }).click();
    await expect(model(page).getByText("Anthropic did not accept the helper's login or key.")).toBeVisible();
    await expect(model(page).locator('.model-state')).toHaveText('Failed');
    mock.failure = undefined;
    await model(page).getByLabel('API key for Anthropic').fill('test-only');
    await model(page).getByRole('button', { name: 'Use this model', exact: true }).click();
    await expect(model(page).locator('.model-state')).toHaveText('In use');
    await expect(nativeField(model(page).getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('opus');
    expect(mock.writes.map(({ action, agent }) => [action, agent])).toEqual([['save', 'claude'], ['validate', 'claude'], ['save', 'claude'], ['validate', 'claude']]);
    await expect(model(page)).toContainText('Saved Dec 26');
    const testButton = model(page).getByRole('button', { name: /^(Test again|Use this model)$/ });
    const keyInput = model(page).getByLabel('API key for Anthropic');
    const gap = async () => (await testButton.boundingBox())!.y - (await keyInput.boundingBox())!.y;
    const savedGap = await gap();
    await model(page).getByRole('button', { name: 'Remove saved key', exact: true }).click();
    await expect(model(page).getByRole('button', { name: 'Remove saved key', exact: true })).toHaveCount(0);
    expect(await gap()).toBe(savedGap);
    expect(mock.writes.at(-1)).toMatchObject({ action: 'save', agent: 'claude', remove_key: true });
  });
}

test('the page says when another window changed the settings, and when the Worker is offline', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude()]);
  await openAgent(page, '#agents/claude', info);
  await main(page).getByRole('link', { name: 'Model settings' }).click();
  mock.refuse = { action: 'validate', status: 409, code: 'conflict', message: 'Changed.' };
  await model(page).getByRole('button', { name: 'Test again', exact: true }).click();
  await expect(model(page).locator('[data-message="error"]')).toHaveText('These settings changed in another window. Reload this page, then try again.');
  mock.online = false;
  await page.reload();
  await expect(model(page).getByText('Blocked', { exact: true })).toBeVisible();
  await expect(model(page).getByText("Check that Factory's helper is running and signed in.")).toBeVisible();
});

test('an agent whose Worker is away keeps its page and its name can change', async ({ page }, info) => {
  await mockAgents(page, [claude(), codex({ away: true })]);
  await openAgent(page, '#agents/codex', info);
  await expect(fact(page, 'Program')).toHaveText('Codex');
  await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Not ready');
  await expect(main(page).getByRole('button')).toHaveCount(1);
  await expect(main(page).getByRole('button', { name: 'Edit agent', exact: true })).toBeVisible();
});

test('two agents with the same letters keep marks that differ', async ({ page }, info) => {
  await mockAgents(page, [claude({ custom: 'Cocoa' }), codex({ custom: 'Cola' }), codex({ name: 'pi', program: 'Pi', custom: 'Crumb', initials: 'CO' })]);
  await signInAs(page, info);
  await openAgents(page);
  const marks = await list(page).locator('[data-face]').allTextContents();
  expect(marks[2]).toBe('CO');
  expect(new Set(marks).size).toBe(3);
});

for (const address of ['#settings/ai-model', '#ai-model', '#harness']) {
  test(`${address} opens the only agent, the list of several, or the setup before any agent`, async ({ page }, info) => {
    const mock = await mockAgents(page, [claude()]);
    await openAgent(page, address, info);
    await expect(page).toHaveURL(/#agents\/claude$/);
    await expect(title(page)).toHaveText('Claude Code');
    mock.agents = [claude(), codex()];
    await page.goto(new URL(page.url()).origin + '/' + address);
    await page.reload();
    await expect(page).toHaveURL(/#teammates$/);
    await expect(list(page).getByRole('listitem')).toHaveCount(2);
    mock.agents = [];
    await page.goto(new URL(page.url()).origin + '/' + address);
    await page.reload();
    await expect(page).toHaveURL(/#agents\/-$/);
    await expect(model(page)).toBeVisible();
    // Once a Worker reports, the agent has its own page.
    mock.agents = [claude({ settings: nothingChosen() })];
    await expect(page).toHaveURL(/#agents\/claude$/, { timeout: 15_000 });
    await expect(title(page)).toHaveText('Claude Code');
  });
}

test('a member who opens an address of the AI model settings stays off them', async ({ page }, info) => {
  await mockAgents(page, [claude()]);
  await openAgent(page, '#settings/ai-model', info, 'submitter');
  await expect(page.getByRole('heading', { name: 'Board', level: 1, exact: true })).toBeVisible();
  await page.evaluate(() => { window.location.hash = '#agents/-'; });
  await expect(main(page).getByText('Factory does not know this agent.', { exact: true })).toBeVisible();
});

test('a ticket that keeps only the agent\'s ID shows its name and letters in Assets and in search', async ({ page }, info) => {
  const rows = [todoRow('bread', 'Bake bread', { assigned_agent: 'claude' })];
  await mockAgents(page, [claude({ custom: 'Toast', initials: 'TO' }), codex()], { rows });
  await page.route('**/ui/api/v1/threads?**', (route) => route.fulfill({ json: { threads: rows, has_more: false } }));
  await signInAs(page, info);
  await page.evaluate(() => { window.location.hash = '#everything'; });
  await expect(page.locator('.every-face').getByRole('img', { name: 'Toast', exact: true })).toHaveText('TO');
  await page.keyboard.press('Control+k');
  await page.keyboard.type('Bake bread');
  const found = page.getByRole('option', { name: /Bake bread/ });
  await expect(found.locator('[data-face]')).toHaveText('TO');
  await expect(found.locator('[data-face]')).toHaveAttribute('title', 'Toast');
});

test('the list says when there are no agents', async ({ page }, info) => {
  await mockAgents(page, []);
  await signInAs(page, info, 'submitter');
  await openAgents(page);
  await expect(page.locator('[aria-labelledby=agents-heading] .empty')).toHaveText('No agents yet.');
});

test('an open teammate page follows the admin\'s changes', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude(), codex({ settings: { ...nothingChosen(), provider: 'openai', model: 'gpt-5.2' } })]);
  await signInAs(page, info, 'submitter');
  await openAgents(page);
  await expect(row(page, 'Codex')).toContainText('CodexNot ready');
  mock.agents = [codex({ custom: 'Rye', settings: { ...codex().settings, model: 'gpt-5.3' } })];
  await expect(row(page, 'Rye')).toContainText('CodexReady', { timeout: 15_000 });
  await expect(list(page).getByRole('listitem')).toHaveCount(1);
});

test('the account menu opens the list from the keyboard, and a row opens its agent', async ({ page }, info) => {
  await mockAgents(page, [claude(), codex()]);
  await signInAs(page, info);
  await page.getByRole('button', { name: 'Your account', exact: true }).focus();
  await page.keyboard.press('Enter');
  const link = page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Teammates', exact: true });
  await expect(link).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Teammates', level: 1, exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await expect(link).toHaveAttribute('aria-current', 'page');
  await page.keyboard.press('Escape');
  await page.locator('h1').focus();
  const open = row(page, 'Codex').getByRole('link');
  for (let presses = 0; presses < 20 && !await open.evaluate((element) => element === document.activeElement); presses++) await page.keyboard.press('Tab');
  await expect(open).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/#agents\/codex$/);
});

test('only connected, supported programs can be picked, including from the keyboard', async ({ page }, info) => {
  await page.setViewportSize(sizes[1]);
  const mock = await mockAgents(page, []);
  mock.setups = [
    { worker: 'office', harness: 'codex', program: 'Codex', reason: 'update_worker' },
    { worker: 'office', harness: 'pi', program: 'Pi' },
    { worker: 'desktop', harness: 'pi', program: 'Pi' },
    { worker: 'desktop', harness: 'gemini', program: 'Gemini CLI', reason: 'needs_model' },
  ];
  await openAgent(page, '#teammates', info);
  await page.getByRole('button', { name: 'New agent' }).click();
  await expect(page.getByRole('radio', { name: 'Codex office Update helper' })).toBeDisabled();
  await expect(page.getByRole('radio', { name: 'Gemini CLI desktop Needs a model' })).toBeDisabled();
  const first = page.getByRole('radio', { name: 'Pi office' });
  await expect(first).toBeChecked();
  await first.press('ArrowDown');
  await expect(page.getByRole('radio', { name: 'Pi desktop' })).toBeChecked();
  const add = page.getByRole('button', { name: 'Add agent' });
  await expect(add).toBeDisabled();
  await page.getByLabel('Name', { exact: true }).fill('Rowan');
  await noProblems(page);
  mock.refuse = { action: 'create', status: 409, code: 'name_taken', message: 'That name is taken.' };
  await add.click();
  await expect(page.getByRole('textbox', { name: 'Name' })).toHaveAccessibleDescription('That name is taken.');
  expect(mock.writes).toEqual([{ action: 'create', name: 'Rowan', worker: 'desktop', harness: 'pi' }]);
});

test('removing a checked agent names known schedules and waiting tickets before any write', async ({ page }, info) => {
  const agent = claude({ custom: 'Rose', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 1, status: 'pending' } });
  const mock = await mockAgents(page, [agent], { rows: [working('hours', 'Set office hours', 'Rose', { queued: true })] });
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [{ id: 'weekly-report', assignee: { kind: 'agent', agent: 'claude' } }] } }));
  await openAgent(page, '#agents/claude', info);
  await expect(main(page).locator('.agent-state')).toHaveText('Checking');
  agent.settings.status = 'failed';
  agent.settings.failure_reason = 'credentials_unavailable';
  await expect(main(page)).toContainText('Sign in on the computer.');
  await expect(main(page)).not.toContainText(/API key|Model settings|AI service/);
  await main(page).getByRole('button', { name: 'Remove agent' }).click();
  const dialog = page.getByRole('dialog', { name: 'Remove Rose?' });
  await expect(dialog).toContainText('Set office hours');
  await expect(dialog).toContainText('weekly-report');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect(mock.writes).toHaveLength(0);
});

test('an older server still has its settings but cannot create or remove', async ({ page }, info) => {
  await mockAgents(page, [codex({ settings: nothingChosen() })]);
  await openAgent(page, '#agents/codex', info);
  await expect(main(page).getByRole('link', { name: 'Model settings' })).toBeVisible();
  await expect(main(page).getByRole('button', { name: 'Remove agent' })).toHaveCount(0);
  await main(page).getByRole('link', { name: 'Back to Teammates' }).click();
  await page.getByRole('button', { name: 'New agent' }).click();
  await expect(main(page)).toContainText('Update Factory');
});
