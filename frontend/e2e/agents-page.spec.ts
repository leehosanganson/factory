import AxeBuilder from '@axe-core/playwright';
import { claude, codex, mockAgents, nothingChosen, openAgent, signInAs, working } from './agents-mock.js';
import { chooseOption, nativeField } from './controls.js';
import { colour, contrast } from './colours.js';
import { expect, test } from './fixture.js';
import { todoRow } from './tickets-mock.js';
import type { Locator, Page } from '@playwright/test';

// Users and agent details: one list for everyone, and a page for each agent where the admin names it and sets what it runs on.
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

// painted is an element's text colour, or one of its colour tokens, as the red, green and blue that the screen shows.
const painted = (of: Locator, token?: string) => of.evaluate((element, name) => {
  const probe = element.appendChild(document.createElement('i'));
  if (name) probe.style.color = `var(${name})`;
  const { color } = getComputedStyle(probe);
  probe.remove();
  const context = document.createElement('canvas').getContext('2d')!;
  context.fillStyle = color;
  context.fillRect(0, 0, 1, 1);
  return [...context.getImageData(0, 0, 1, 1).data.slice(0, 3)];
}, token);

async function openAgents(page: Page) {
  // The phone bar's More, not the one a card on the Board shows when the mouse is over it.
  const more = page.locator('.phone-bar').getByRole('button', { name: 'More', exact: true });
  if (await more.isVisible()) await more.click();
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Users', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Users', level: 1, exact: true })).toBeFocused();
  await expect(page.getByRole('dialog', { name: 'Account menu' })).toHaveCount(0);
}

for (const size of sizes) {
  for (const role of ['submitter', 'operator'] as const) {
    test(`${role} opens an agent from the list at ${size.width}`, async ({ page }, info) => {
      await page.setViewportSize(size);
      await mockAgents(page, [claude({ custom: 'Toolsmith', initials: 'TO' }), codex({ settings: nothingChosen(), isolation: 'process' })],
        { rows: [working('ticket-184', 'Update weekend opening hours', 'Toolsmith'), todoRow('later', 'Bake bread')] });
      await signInAs(page, info, role);
      await openAgents(page);
      await expect(row(page, 'Toolsmith')).toHaveText('TOToolsmithClaude CodeWorking');
      await expect(row(page, 'Codex')).toHaveText('COCodexCodexNot ready');
      await expect(page.locator('[data-page="users"]').getByRole('textbox')).toHaveCount(0);
      await noProblems(page);

      await row(page, 'Toolsmith').getByRole('link').click();
      await expect(page).toHaveURL(/#agents\/claude$/);
      await expect(title(page)).toHaveText('Toolsmith');
      await expect(title(page)).toBeFocused();
      await expect(mark(page)).toHaveText('TO');
      await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Working');
      await expect(fact(page, 'Agent harness')).toHaveText('Claude Code');
      await expect(main(page)).not.toContainText(/Computer|API key|AI service/);
      await expect(main(page).getByRole('button', { name: 'Edit agent', exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
      await expect(main(page).locator('a[href$="/model"]')).toHaveCount(role === 'operator' ? 1 : 0);
      await noProblems(page);

      await main(page).getByRole('region', { name: 'Working on' }).getByRole('link', { name: /#184 Update weekend opening hours/ }).click();
      await expect(page).toHaveURL(/#request\/ticket-184$/);
      await page.goBack();
      await main(page).getByRole('link', { name: 'Back to Users' }).click();
      await row(page, 'Codex').getByRole('link').click();
      await expect(title(page)).toHaveText('Codex');
      await expect(main(page).getByRole('region', { name: 'Working on' })).toHaveCount(0);
      await expect(model(page)).toHaveCount(0);
    });
  }

  test(`the admin names an agent, and its mark follows everywhere, at ${size.width}`, async ({ page }, info) => {
    await page.setViewportSize(size);
    const mock = await mockAgents(page, [claude(), codex()], { rows: [todoRow('bread', 'Bake bread')] });
    await openAgent(page, '#agents/claude', info);
    const edit = main(page).getByRole('button', { name: 'Edit agent', exact: true });
    if (size.width < 640) for (const small of [edit, main(page).getByRole('link', { name: 'Back to Users' })]) {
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
    await name.fill('Toolsmith');
    await expect(preview).toHaveText('TO');
    await initials.fill('ts');
    await expect(preview).toHaveText('TS');
    await noProblems(page);
    if (size.width < 640) expect((await dialog.getByRole('button', { name: 'Save', exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44);

    // A name the server refuses stays in the form, with the reason.
    mock.refuse = { action: 'name', status: 409, code: 'name_taken', message: 'Another agent has this name.' };
    await page.keyboard.press('Enter');
    await expect(dialog.locator('[data-message="error"]')).toHaveText('Another agent has this name.');
    await expect(name).toHaveValue('Toolsmith');
    mock.refuse = undefined;
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    expect(mock.writes.at(-1)).toEqual({ action: 'name', agent: 'claude', name: 'Toolsmith', initials: 'ts' });
    await expect(edit).toBeFocused();
    await expect(title(page)).toHaveText('Toolsmith');
    await expect(mark(page)).toHaveText('TS');
    // The program keeps its own row, and nobody needed the test to run again.
    await expect(fact(page, 'Agent harness')).toHaveText('Claude Code');
    await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Ready');

    // The picker on the Board knows the agent by its name and letters.
    await page.evaluate(() => { window.location.hash = '#workbench'; });
    await page.locator('[data-thread-id="bread"]').locator('xpath=ancestor::article[1]').getByRole('button', { name: 'Assignee: No one' }).click();
    const option = page.getByRole('menu', { name: 'Assignee' }).getByRole('menuitemradio', { name: /^Toolsmith/ });
    await expect(option.locator('[data-face]')).toHaveText('TS');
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
    const mock = await mockAgents(page, [claude(), codex({ models: [{ provider: 'anthropic', model: 'haiku' }], keyProviders: ['anthropic'], custom: 'Reviewer' })]);
    await openAgent(page, '#agents/claude', info);
    await expect(model(page)).toHaveCount(0);
    await main(page).locator('a[href$="/model"]').click();
    await expect(model(page).locator('.model-state')).toHaveText('In use');
    // Both agents use the one saved key, so the form names the other before it is replaced or removed.
    await expect(model(page).getByText('Removing or replacing this key also affects Reviewer.')).toBeVisible();
    await noProblems(page);
    await chooseOption(model(page).getByLabel('Model', { exact: true }), { label: 'opus' });
    await expect(model(page).locator('.model-state')).toHaveText('Unsaved');
    mock.failure = 'authentication_rejected';
    await model(page).getByRole('button', { name: 'Use this model', exact: true }).click();
    await expect(model(page).getByText("Anthropic rejected the login or key.")).toBeVisible();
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
    await expect(model(page).getByRole('button', { name: 'Remove saved key', exact: true })).toHaveCSS('color', await colour(page, 'bad'));
    await model(page).getByRole('button', { name: 'Remove saved key', exact: true }).click();
    await expect(model(page).getByRole('button', { name: 'Remove saved key', exact: true })).toHaveCount(0);
    expect(await gap()).toBe(savedGap);
    expect(mock.writes.at(-1)).toMatchObject({ action: 'save', agent: 'claude', remove_key: true });
  });
}

test('the page says when another window changed the settings, and when the compute is offline', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude()]);
  await openAgent(page, '#agents/claude', info);
  await main(page).locator('a[href$="/model"]').click();
  mock.refuse = { action: 'validate', status: 409, code: 'conflict', message: 'Changed.' };
  await model(page).getByRole('button', { name: 'Test again', exact: true }).click();
  await expect(model(page).locator('[data-message="error"]')).toHaveText('These settings changed in another window. Reload this page, then try again.');
  for (const [status, message, shown] of [
    [400, 'Unknown agent.', 'This agent was removed.'],
    [409, 'Update Factory on that computer first.', 'Update Factory on that computer first.'],
  ] as const) {
    mock.refuse = { action: 'validate', status, code: status === 400 ? 'invalid_request' : 'conflict', message };
    await model(page).getByRole('button', { name: 'Test again', exact: true }).click();
    await expect(model(page).locator('[data-message="error"]')).toHaveText(shown);
  }
  mock.online = false;
  await page.reload();
  await expect(model(page).getByText('Blocked', { exact: true })).toBeVisible();
  await expect(model(page).getByText("Check that the compute is online and signed in.")).toBeVisible();
});

test('an agent whose compute is away keeps its page and its name can change', async ({ page }, info) => {
  await mockAgents(page, [claude(), codex({ away: true })]);
  await openAgent(page, '#agents/codex', info);
  await expect(fact(page, 'Agent harness')).toHaveText('Codex');
  await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Not ready');
  await expect(main(page).getByRole('button')).toHaveCount(1);
  await expect(main(page).getByRole('button', { name: 'Edit agent', exact: true })).toBeVisible();
});

test('two agents with the same letters keep marks that differ', async ({ page }, info) => {
  await mockAgents(page, [claude({ custom: 'Coder' }), codex({ custom: 'Composer' }), codex({ name: 'pi', harness: 'Pi', custom: 'Coach', initials: 'CO' })]);
  await signInAs(page, info);
  await openAgents(page);
  const marks = await list(page).locator('[data-face]').allTextContents();
  expect(marks[2]).toBe('CO');
  expect(new Set(marks).size).toBe(3);
});

test('the edit window shows the same letters as the list', async ({ page }, info) => {
  await mockAgents(page, [codex(), codex({ name: 'copilot', harness: 'Copilot', custom: 'Copilot' })]);
  await signInAs(page, info);
  await openAgents(page);
  const mark = await list(page).locator('[data-face]').first().textContent();
  await page.goto(new URL(page.url()).origin + '/#agents/codex');
  await main(page).getByRole('button', { name: 'Edit agent', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Edit agent', exact: true }).locator('[data-face]')).toHaveText(mark!);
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
    await expect(page).toHaveURL(/#users$/);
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
  await expect(main(page).getByText('This user is not here any more.', { exact: true })).toBeVisible();
});

test('a ticket that keeps only the agent\'s ID shows its name and letters in Assets and in search', async ({ page }, info) => {
  const rows = [todoRow('bread', 'Bake bread', { assigned_agent: 'claude' })];
  await mockAgents(page, [claude({ custom: 'Toolsmith', initials: 'TO' }), codex()], { rows });
  await page.route('**/ui/api/v1/threads?**', (route) => route.fulfill({ json: { threads: rows, has_more: false } }));
  await signInAs(page, info);
  await page.evaluate(() => { window.location.hash = '#everything'; });
  await expect(page.locator('.every-face').getByRole('img', { name: 'Toolsmith', exact: true })).toHaveText('TO');
  await page.keyboard.press('Control+k');
  await page.keyboard.type('Bake bread');
  const found = page.getByRole('option', { name: /Bake bread/ });
  await expect(found.locator('[data-face]')).toHaveText('TO');
  await expect(found.locator('[data-face]')).toHaveAttribute('title', 'Toolsmith');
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
  mock.agents = [codex({ custom: 'Reviewer', settings: { ...codex().settings, model: 'gpt-5.3' } })];
  await expect(row(page, 'Reviewer')).toContainText('CodexReady', { timeout: 15_000 });
  await expect(list(page).getByRole('listitem')).toHaveCount(1);
});

test('the account menu opens the list from the keyboard, and a row opens its agent', async ({ page }, info) => {
  await mockAgents(page, [claude(), codex()]);
  await signInAs(page, info);
  await page.getByRole('button', { name: 'Your account', exact: true }).focus();
  await page.keyboard.press('Enter');
  const link = page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Users', exact: true });
  await expect(link).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Users', level: 1, exact: true })).toBeVisible();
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

test('only connected, supported harnesses can be picked, including from the keyboard', async ({ page }, info) => {
  await page.setViewportSize(sizes[1]);
  const mock = await mockAgents(page, []);
  mock.setups = [
    { worker: 'office', harness: 'codex', program: 'Codex', reason: 'update_worker' },
    { worker: 'office', harness: 'pi', program: 'Pi' },
    { worker: 'desktop', harness: 'pi', program: 'Pi' },
    { worker: 'desktop', harness: 'gemini', program: 'Gemini CLI', reason: 'needs_model' },
  ];
  await openAgent(page, '#users', info);
  await page.getByRole('button', { name: 'Add agent' }).click();
  const harness = page.locator('#new-harness');
  await expect(nativeField(harness).locator('option:disabled')).toHaveText(['Codex · Update Factory there', 'Gemini CLI · Choose a model']);
  const compute = page.locator('#new-compute');
  await expect(compute).toHaveText('office');
  await compute.press('Enter');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(compute).toHaveText('desktop');
  const add = page.getByRole('button', { name: 'Add agent' });
  await expect(add).toBeDisabled();
  await page.getByLabel('Name', { exact: true }).fill('Builder');
  await noProblems(page);
  // axe leaves out disabled choices, so their words are measured here.
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const paper = await painted(page.locator('body'), '--paper');
    const colour = (option: string, part: string) => painted(page.locator('.program-option').filter({ hasText: option }).first().locator(part).first());
    for (const part of ['span', '.agent-state']) expect(contrast(await colour('Codex', part), paper), `${colorScheme} ${part}`).toBeGreaterThanOrEqual(4.5);
    expect(contrast(await painted(page.locator('#new-harness')), paper)).toBeGreaterThanOrEqual(4.5);
  }
  mock.refuse = { action: 'create', status: 409, code: 'name_taken', message: 'That name is taken.' };
  await add.click();
  await expect(page.getByRole('textbox', { name: 'Name' })).toHaveAccessibleDescription('That name is taken.');
  expect(mock.writes).toEqual([{ action: 'create', name: 'Builder', worker: 'desktop', harness: 'pi' }]);
});

test('move from an unavailable setup when one appears, even if the next list read fails', async ({ page }, info) => {
  const agent = claude({ name: 'agent-made', custom: 'Writer', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 1 } });
  const mock = await mockAgents(page, [agent]);
  mock.moves = true;
  mock.setups = [];
  await openAgent(page, '#agents/agent-made', info);
  const harness = page.locator('#new-harness');
  await expect(harness).toHaveText('Claude Code · Unavailable');
  await expect(page.locator('#new-compute')).toHaveText('office · Unavailable');
  const save = main(page).getByRole('button', { name: 'Save', exact: true });
  await expect(save).toHaveCount(0);
  mock.setups = [{ worker: 'home', harness: 'pi', program: 'Pi', move: true }];
  await page.reload();
  await chooseOption(harness, { label: 'Pi' });
  await expect(page.locator('#new-compute')).toHaveText('home');
  let failRefresh = true;
  await page.route('**/ui/api/v1/harness', route => failRefresh && route.request().method() === 'GET' && mock.writes.length
    ? route.fulfill({ status: 503, json: {} }) : route.fallback());
  await save.click();
  await expect(main(page)).toContainText('showing the last known status');
  await expect(save).toHaveCount(0);
  failRefresh = false;
  await page.reload();
  await expect(harness).toHaveText('Pi');
  expect(mock.writes).toEqual([{ action: 'move', agent: agent.name, revision: 1, worker: 'home', harness: 'pi' }]);
});

test('a moved agent needs an update after a Worker downgrade', async ({ page }, info) => {
  const agent = claude({ name: 'agent-made', custom: 'Writer', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 2, status: 'failed', failure_reason: 'update_worker' } });
  const mock = await mockAgents(page, [agent]);
  mock.moves = true;
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
  await openAgent(page, '#agents/agent-made', info);
  await expect(main(page).getByText('Update Factory there', { exact: true })).toBeVisible();
  await expect(main(page).getByRole('button', { name: 'Check again' })).toHaveCount(0);
});

test('move a managed agent and keep the same page through a failed check and back', async ({ page }, info) => {
  await page.setViewportSize(sizes[1]);
  const agent = claude({ name: 'agent-made', custom: 'Writer', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 1, status: 'passed', confirmed: true } });
  const mock = await mockAgents(page, [agent]);
  mock.moves = true;
  const desktop = 'long'.repeat(30);
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code', move: true },
    { worker: desktop, harness: 'pi', program: 'Pi', move: true }, { worker: 'office', harness: 'pi', program: 'Pi', move: true },
    { worker: 'old', harness: 'pi', program: 'Pi' }];
  await openAgent(page, '#agents/agent-made', info);
  const harness = page.locator('#new-harness'), compute = page.locator('#new-compute');
  await chooseOption(harness, { label: 'Pi' });
  await expect(compute).toHaveText('office');
  await expect(nativeField(compute).locator('option:disabled')).toHaveText('old · Update Factory there');
  await chooseOption(compute, { label: desktop });
  await noProblems(page);
  await main(page).getByRole('button', { name: 'Save', exact: true }).click();
  await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Checking');
  expect(mock.writes).toEqual([{ action: 'move', agent: agent.name, revision: 1, worker: desktop, harness: 'pi' }]);
  agent.settings.status = 'failed';
  agent.settings.failure_reason = 'credentials_unavailable';
  await expect(main(page)).toContainText('Sign in on the compute.');
  await chooseOption(harness, { label: 'Claude Code' });
  await main(page).getByRole('button', { name: 'Save', exact: true }).click();
  await expect(harness).toHaveText('Claude Code');
  await expect(main(page).locator('.agent-head .agent-state')).toHaveText('Checking');
  expect(mock.writes[1]).toEqual({ action: 'move', agent: agent.name, revision: 2, worker: 'office', harness: 'claude' });
});

for (const role of ['operator', 'submitter'] as const) test('move controls stay hidden for ' + (role === 'operator' ? 'an older server' : 'members'), async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ name: 'agent-made', profile_revision: '1', custom: 'Writer', worker: 'office', harness: 'claude' })]);
  mock.moves = role === 'submitter';
  mock.setups = [];
  await signInAs(page, info, role);
  await page.evaluate(() => { location.hash = '#agents/agent-made'; });
  await expect(fact(page, 'Agent harness')).toHaveText('Claude Code');
  await expect(fact(page, 'Compute')).toHaveText('office');
  await expect(page.locator('#new-harness')).toHaveCount(0);
  if (role === 'submitter') {
    for (const [program, worker] of [['Pi', 'home'], ['Pi', 'desktop']]) {
      Object.assign(mock.agents[0], { program, worker, harness: 'pi' });
      await page.evaluate(() => window.dispatchEvent(new Event('focus')));
      await expect(fact(page, 'Agent harness')).toHaveText(program);
      await expect(fact(page, 'Compute')).toHaveText(worker);
    }
  }
});

test('after a move conflict a new choice uses the latest setup', async ({ page }, info) => {
  const agent = claude({ name: 'agent-made', custom: 'Writer', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 1 } });
  const mock = await mockAgents(page, [agent]);
  mock.moves = true;
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code', move: true },
    { worker: 'office', harness: 'pi', program: 'Pi', move: true }, { worker: 'home', harness: 'claude', program: 'Claude Code', move: true }];
  await openAgent(page, '#agents/agent-made', info);
  const harness = page.locator('#new-harness');
  await chooseOption(harness, { label: 'Pi' });
  agent.worker = 'home';
  agent.settings.revision++;
  const save = main(page).getByRole('button', { name: 'Save', exact: true });
  await save.click();
  await expect(page.locator('#new-compute')).toHaveText('home');
  await chooseOption(harness, { label: 'Pi' });
  await save.click();
  await expect(save).toHaveCount(0);
  expect(mock.writes.map(write => write.revision)).toEqual([1, 2]);
});

test('removing a checked agent counts its schedules and waiting tickets before any write', async ({ page }, info) => {
  const agent = claude({ custom: 'Writer', worker: 'office', harness: 'claude', settings: { ...nothingChosen(), revision: 1, status: 'pending' } });
  const mock = await mockAgents(page, [agent], { rows: [working('hours', 'Set office hours', 'Writer', { queued: true })] });
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: ['weekly-report', 'daily-notes'].map(id => ({ id, assignee: { kind: 'agent', agent: 'claude' } })) } }));
  await openAgent(page, '#agents/claude', info);
  await expect(main(page).locator('.agent-state')).toHaveText('Checking');
  await expect(main(page).getByText('Checking', { exact: true })).toHaveCount(1);
  agent.settings.status = 'failed';
  agent.settings.failure_reason = 'credentials_unavailable';
  await expect(main(page)).toContainText('Sign in on the compute.');
  await expect(main(page)).not.toContainText(/API key|AI service/);
  await expect(main(page).getByText('Harness default')).toBeVisible();
  await expect(main(page).locator('a[href$="/model"]')).toHaveCount(0);
  await main(page).getByRole('button', { name: 'Remove agent' }).click();
  const dialog = page.getByRole('dialog', { name: 'Remove Writer?' });
  await expect(dialog.locator('p')).toHaveText('1 waiting ticket and 2 schedules need a new assignee.');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect(mock.writes).toHaveLength(0);
});

test('removing an agent at work says that it finishes its ticket', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ custom: 'Writer' })], { rows: [working('hours', 'Set office hours', 'Writer')] });
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
  await page.route('**/ui/api/v1/schedules', route => route.fulfill({ json: { schedules: [{ id: 'weekly-report', assignee: { kind: 'agent', agent: 'claude' } }] } }));
  await openAgent(page, '#agents/claude', info);
  const button = main(page).getByRole('button', { name: 'Remove agent' });
  const [above, below] = [await main(page).locator('.agent-work').boundingBox(), await button.boundingBox()];
  expect(below!.y - above!.y - above!.height).toBeGreaterThanOrEqual(32);
  await button.click();
  await expect(page.getByRole('dialog', { name: 'Remove Writer?' }).locator('p')).toHaveText('Writer will finish its ticket. 1 schedule needs a new assignee.');
});

// A current server always sends setups. An older Worker reports its one agent without a name, and then the list is empty.
for (const scenario of ['unnamed', 'saved model', 'needs_model', 'update_worker']) {
  test(`Model with setups present: ${scenario}`, async ({ page }, info) => {
    const name = scenario === 'unnamed' ? '' : 'claude';
    const mock = await mockAgents(page, [claude({ name, settings: scenario === 'saved model' ? claude().settings : nothingChosen() })]);
    mock.setups = name ? [{ worker: 'office', harness: name, program: 'Claude Code', reason: scenario === 'saved model' ? undefined : scenario }] : [];
    await openAgent(page, '#ai-model', info);
    if (name) await main(page).locator('a[href$="/model"]').click();
    else await expect(page).toHaveURL(/#agents\/-$/);
    await expect(model(page)).toBeVisible();
    if (name) {
      await expect(model(page).getByText('Harness default')).toHaveCount(scenario === 'saved model' ? 1 : 0);
      await model(page).getByRole('button', { name: 'opus' }).click();
    } else {
      await chooseOption(model(page).getByLabel('Model', { exact: true }), { label: 'opus' });
      await model(page).getByRole('button', { name: 'Use this model' }).click();
    }
    await expect(model(page).locator('.model-state')).toHaveText('In use');
    expect(mock.writes[0]).toMatchObject({ action: 'save', model: 'opus' });
    expect(mock.writes[0].agent ?? '').toBe(name);
  });
}

test('setup, a blocked draft and Users lead to the model of an agent without a name', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ name: '', settings: nothingChosen() })]);
  mock.setups = [];
  await signInAs(page, info);
  await page.locator('.setup-summary').getByRole('link', { name: 'Set up agent' }).click();
  await expect(model(page)).toBeVisible();
  await openDraftSetup(page);
  await page.locator('#draft-setup-panel').getByRole('link', { name: 'Set up agent' }).click();
  await expect(model(page)).toBeVisible();
  await openAgents(page);
  await page.getByRole('link', { name: 'Set up agent' }).click();
  await expect(model(page)).toBeVisible();
});

// openDraftSetup saves a draft that cannot start yet and opens the setup above it.
async function openDraftSetup(page: Page) {
  await page.evaluate(() => { window.location.hash = '#workbench'; });
  await page.getByRole('button', { name: 'New ticket' }).first().click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  await dialog.getByLabel('Ticket title', { exact: true }).fill('Bake bread');
  await dialog.getByRole('button', { name: 'Save draft' }).click();
  await page.getByRole('button', { name: 'Finish agent setup here', exact: true }).click();
}

for (const reason of ['credentials_unavailable', 'authentication_rejected', 'timeout']) {
  test(`a failed check offers the key form only when the login is at fault: ${reason}`, async ({ page }, info) => {
    const mock = await mockAgents(page, [claude({ keyProviders: ['anthropic'], settings: { ...nothingChosen(), revision: 1, status: 'failed', failure_reason: reason } })]);
    mock.savedKeys = [];
    mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
    await signInAs(page, info);
    const link = page.getByRole('link', { name: 'Use an API key' });
    const board = page.locator('.setup-summary');
    await expect(board.getByRole('button', { name: 'Use Claude Code' })).toBeVisible();
    await expect(board.getByRole('link', { name: 'Use an API key' })).toHaveCount(reason === 'timeout' ? 0 : 1);
    await openAgents(page);
    await row(page, 'Claude Code').getByRole('link').click();
    await expect(main(page).getByRole('button', { name: 'Check again' })).toBeVisible();
    await expect(link).toHaveCount(reason === 'timeout' ? 0 : 1);
    if (reason === 'timeout') return;
    await page.setViewportSize(sizes[1]);
    await noProblems(page);
    await link.click();
    mock.failure = reason;
    await model(page).getByRole('button', { name: 'opus' }).click();
    await expect(model(page).locator('.model-state')).toHaveText('Failed');
    mock.failure = undefined;
    await model(page).getByLabel('API key for Anthropic').fill('a-new-key');
    await model(page).getByRole('button', { name: 'Save and test' }).click();
    await expect(model(page).locator('.model-state')).toHaveText('In use');
    expect(mock.writes[0]).toMatchObject({ action: 'save', model: 'opus' });
  });
}

test('setup leads to the agent already made of the only usable harness', async ({ page }, info) => {
  const failed = { ...nothingChosen(), revision: 1, status: 'failed', failure_reason: 'credentials_unavailable' };
  const mock = await mockAgents(page, [claude({ settings: nothingChosen() }), claude({ name: 'agent-1', custom: 'Writer', keyProviders: ['anthropic'], worker: 'office', harness: 'claude', settings: failed })]);
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }, { worker: 'office', harness: 'gemini', program: 'Gemini CLI', reason: 'needs_model' }];
  await signInAs(page, info);
  await page.locator('.setup-summary').getByRole('link', { name: 'Set up agent' }).click();
  await expect(title(page)).toHaveText('Writer');
  await expect(main(page)).toContainText('Sign in on the compute.');
  await expect(page.getByRole('link', { name: 'Use an API key' })).toHaveCount(0);
  await openDraftSetup(page);
  await page.locator('#draft-setup-panel').getByRole('link', { name: 'Set up agent' }).click();
  await expect(title(page)).toHaveText('Writer');
  expect(mock.writes).toHaveLength(0);
});

test('an agent that was made or removed is not reported as failed when the list cannot be read after it', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude()]);
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
  await openAgent(page, '#agents/+', info);
  await page.getByLabel('Name', { exact: true }).fill('Builder');
  mock.sessionDown = true;
  await page.getByRole('button', { name: 'Add agent' }).dblclick();
  await expect(page).toHaveURL(/#agents\/agent-made$/);
  await expect(main(page)).toContainText('Factory could not load agents.');
  await expect(main(page)).not.toContainText('This user is not here any more.');
  mock.sessionDown = false;
  await page.reload();
  await expect(title(page)).toHaveText('Builder');
  mock.sessionDown = true;
  await main(page).getByRole('button', { name: 'Remove agent' }).click();
  await page.getByRole('dialog', { name: 'Remove Builder?' }).getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(page).toHaveURL(/#users$/);
  expect(mock.writes.map(({ action }) => action)).toEqual(['create', 'remove']);
});

test('a chosen harness that goes away stays chosen with the typed name, and works again when it is back', async ({ page }, info) => {
  const mock = await mockAgents(page, []);
  const pi = { worker: 'desktop', harness: 'pi', program: 'Pi' }, office = { worker: 'office', harness: 'claude', program: 'Claude Code' };
  mock.setups = [pi, office];
  await openAgent(page, '#agents/+', info);
  const name = page.getByLabel('Name', { exact: true });
  const add = page.getByRole('button', { name: 'Add agent' });
  await name.fill('Builder');
  for (const setups of [[office], []]) {
    mock.setups = setups;
    await expect(nativeField(page.locator('#new-harness')).locator('option')).toHaveCount(setups.length + 1, { timeout: 15_000 });
    await expect(page.locator('#new-compute')).toHaveText('desktop · Unavailable');
    await expect(page.locator('#new-compute')).toBeDisabled();
    await expect(name).toHaveValue('Builder');
    await expect(add).toBeDisabled();
  }
  mock.setups = [pi, office];
  await expect(add).toBeEnabled({ timeout: 15_000 });
  await expect(page.locator('#new-compute')).toHaveText('desktop');
});

test('a harness that needs a model leads to the model of the agent that its compute offers', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ settings: nothingChosen() })]);
  mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code', reason: 'needs_model' }];
  await openAgent(page, '#agents/+', info);
  await expect(page.locator('#new-harness')).toBeDisabled();
  await page.getByRole('link', { name: 'Choose a model' }).click();
  await expect(page).toHaveURL(/#agents\/claude\/model$/);
  await expect(model(page)).toBeVisible();
  await page.getByRole('link', { name: 'Back to Claude Code' }).click();
  await expect(page.getByRole('link', { name: 'Not chosen' })).toHaveAttribute('href', '#agents/claude/model');
});

for (const role of ['operator', 'submitter'] as const) {
  test(`${role} sees the available state of an agent that is away, checking or failed`, async ({ page }, info) => {
    const made = (name: string, custom: string, status: string, worker = 'office') => claude({ name, custom, worker, harness: 'claude', settings: { ...nothingChosen(), revision: 1, status } });
    const mock = await mockAgents(page, [made('agent-1', 'Writer', 'pending'), made('agent-2', 'Tester', 'failed'), made('agent-3', 'Designer', '', 'laptop')]);
    mock.setups = [{ worker: 'office', harness: 'claude', program: 'Claude Code' }];
    await signInAs(page, info, role);
    await openAgents(page);
    if (role === 'operator') await expect(row(page, 'Designer')).toContainText('laptop');
    await expect(list(page).locator('.agent-state')).toHaveText([role === 'operator' ? 'Checking' : 'Not ready', 'Not ready', 'Not ready']);
    await expect(list(page).locator('.agent-state[data-tone=waiting]')).toHaveCount(3);
    await row(page, 'Designer').getByRole('link').click();
    await expect(main(page).locator('.agent-state')).toHaveText('Not ready');
    await expect(main(page).getByText('No tickets yet.')).toBeVisible();
    await expect(main(page).getByText('Away', { exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
  });
}

test('an older server still has its settings but cannot create or remove', async ({ page }, info) => {
  await mockAgents(page, [codex({ settings: nothingChosen() })]);
  await openAgent(page, '#agents/codex', info);
  await expect(main(page).locator('a[href$="/model"]')).toBeVisible();
  await expect(main(page).getByRole('button', { name: 'Remove agent' })).toHaveCount(0);
  await main(page).getByRole('link', { name: 'Back to Users' }).click();
  await page.getByRole('button', { name: 'Add agent' }).click();
  await expect(main(page)).toContainText('Update Factory');
});
