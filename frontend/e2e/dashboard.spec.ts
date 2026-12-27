import { visitNotifications, visitPage, visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import { chooseOption, nativeField, openAccount, chooseProject } from './controls.js';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const openAiModelSettings = (page: Page) => visitSettings(page, 'ai-model');
const sourceEditTask = 'Change RELEASE_LABEL in release.py from draft to ready.';
const operatorReply = 'Fixture reply: the operator Thread reply is shown for the owned Job.';

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

for (const role of ['operator', 'submitter'] as const) {
  test(`${role} sets up notifications away from Requests`, async ({ page }) => {
    const fixture = await runtime();
    await page.route('**/ui/api/v1/phone-alerts', route => route.fulfill({ json: { available: true, configured: false } }));
    await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { configurable: true, value: 'granted' }));
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    const setup = page.getByRole('region', { name: 'Notifications', exact: true });
    await expect(setup).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Turn on' })).toHaveCount(0);
    await visitNotifications(page);
    await expect(page).toHaveURL(/#settings\/notifications$/);
    await expect(setup.getByRole('button', { name: 'Turn on' })).toBeVisible();
    await expect(setup.getByRole('button', { name: 'Use a phone app instead' })).toHaveCount(role === 'operator' ? 1 : 0);
    await expect(setup.getByRole('button', { name: 'Slack', exact: true })).toHaveCount(role === 'operator' ? 1 : 0);
    if (role === 'submitter') {
      await visitPage(page, 'Inbox');
      await expect(page.getByRole('heading', { name: 'Inbox' })).toBeVisible();
    }
  });
}

test('the first visitor on this computer creates the account without a setup token', async ({ page }) => {
  const fixture = await runtime();
  let posted = '';
  await page.route('**/ui/setup', (route) => {
    if (route.request().method() === 'POST') { posted = route.request().postData() || ''; return route.fulfill({ status: 201, json: { required: false } }); }
    return route.fulfill({ json: { required: !posted, token_required: false, token_available: false } });
  });
  await page.route('**/ui/login', (route) => route.fulfill({ status: 401, json: {} }));
  await page.goto(fixture.url);
  await expect(page.getByText('This account will own Factory.', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Setup token')).toHaveCount(0);
  await page.getByLabel('Username').fill('owner');
  await page.getByLabel(/^Password/).fill('a-long-enough-password');
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByText('Account created. Sign in to continue.', { exact: true })).toBeVisible();
  expect(new URLSearchParams(posted).has('token')).toBe(false);
  expect(new URLSearchParams(posted).get('username')).toBe('owner');
});

test('setup reachable from the network explains how to create the account instead', async ({ page }) => {
  const fixture = await runtime();
  await page.route('**/ui/setup', (route) => route.fulfill({ json: { required: true, token_required: true, token_available: false } }));
  await page.goto(fixture.url);
  await expect(page.getByText(/does not let the first visitor become its owner/)).toBeVisible();
  await expect(page.getByText('FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create account' })).toHaveCount(0);
});

test('setup that cannot sign in says so on the Sign in page and clears after signing in', async ({ page }) => {
  const fixture = await runtime();
  let setupDone = false;
  await page.route('**/ui/setup', (route) => {
    if (route.request().method() === 'POST') { setupDone = true; return route.fulfill({ status: 204 }); }
    return route.fulfill({ json: { required: !setupDone, token_required: true, token_available: true } });
  });
  let firstLogin = true;
  await page.route('**/ui/login', (route) => {
    if (!firstLogin) return route.continue();
    firstLogin = false;
    return route.fulfill({ status: 401, json: {} });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Setup token').fill('setup-token');
  await page.getByLabel('Username').fill('operator');
  await page.getByLabel(/^Password/).fill('a-long-enough-password');
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await expect(page.getByText('Account created. Sign in to continue.', { exact: true })).toBeVisible();
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByText('Account created. Sign in to continue.', { exact: true })).toHaveCount(0);
});

test('blocked submissions explain setup and preserve input', async ({ page }) => {
  const fixture = await runtime();
  await page.route('**/ui/session', async (route) => {
    let response, body;
    try { response = await route.fetch(); body = await response.json(); }
    catch { return; } // The page closed or navigated while this read was in flight, so nothing waits for it.
    await route.fulfill({ response, json: { ...body, execution_ready: false } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await expect(page.getByRole('link', { name: 'Set up agent' })).toBeVisible();
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill('Keep this draft');
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeDisabled();
  await page.getByRole('link', { name: 'Set up agent' }).first().click();
  await expect(page.getByRole('heading', { name: 'New agent' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Connect a computer' })).toBeVisible();
});

test('operator picks a Worker model, and one press saves, tests and uses it, also when the page is left', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const workerModels = [{ provider: 'local', model: 'safe-model' }, { provider: 'litellm', model: 'chatgpt/gpt-6-astra' }];
  let settings: { revision: number; validation: number; provider: string; model: string; status: string; confirmed: boolean; checked_at?: string } = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
  let workerFinished = false, use = false;
  const actions: string[] = [];
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON(); actions.push(input.action);
      if (input.action === 'save') settings = { ...settings, revision: 1, provider: input.provider, model: input.model, status: 'unvalidated', confirmed: false };
      if (input.action === 'validate') { settings = { ...settings, validation: 1, status: 'pending' }; use = input.use; }
      await route.fulfill({ json: settings });
    } else {
      if (workerFinished && settings.status === 'pending') settings = { ...settings, status: 'passed', confirmed: use, checked_at: new Date().toISOString() };
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: settings.confirmed, worker_models: workerModels } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toBeVisible();
  // With nothing saved, the Worker's first model is preselected and ready to save.
  await expect(nativeField(page.getByLabel('Model', { exact: true }))).toHaveValue('0');
  await expect(page.locator('.model-state')).toHaveText('Not tested');
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  await expect(page.getByText('Testing', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Use this model for new work', exact: true })).toHaveCount(0);
  await page.getByRole('link', { name: 'Board', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  workerFinished = true;
  await openAiModelSettings(page);
  await expect(page.locator('.model-state').filter({ hasText: 'In use' })).toBeVisible();
  expect(actions).toEqual(['save', 'validate']);
});

test('AI model settings picks the AI service and model from the Worker list', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 0, provider: 'litellm', model: 'chatgpt/gpt-6-astra', status: '', confirmed: false };
  const workerModels = [{ provider: 'local', model: 'safe-model' }, { provider: 'litellm', model: 'chatgpt/gpt-6-astra' }];
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: workerModels } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  // The saved service is preselected, and the Model list shows only its models.
  const service = page.getByLabel('AI service', { exact: true });
  await expect(nativeField(service)).toHaveValue('litellm');
  await expect(nativeField(service).locator('option')).toHaveText(['local', 'litellm', 'Other (type a name)']);
  await expect(nativeField(page.getByLabel('Model', { exact: true }))).toHaveValue('1');
  await expect(nativeField(page.getByLabel('Model', { exact: true })).locator('option')).toHaveText(['chatgpt/gpt-6-astra', 'Type a different model…']);
  await expect(page.getByLabel('Other AI service', { exact: true })).toHaveCount(0);

  // Picking a service starts from its first model, so the operator only has to choose the service.
  await chooseOption(service, 'local');
  await expect(nativeField(page.getByLabel('Model', { exact: true }))).toHaveValue('0');
  await expect(nativeField(page.getByLabel('Model', { exact: true })).locator('option')).toHaveText(['safe-model', 'Type a different model…']);

  // Other reveals a typed name for a local or self-hosted service, and an unlisted spelling gets a hint.
  await chooseOption(service, 'other');
  const typed = page.getByLabel('Other AI service', { exact: true });
  await expect(typed).toBeVisible();
  await expect(page.getByLabel('Model name', { exact: true })).toBeVisible();
  await typed.fill('openia');
  await expect(page.getByText(/does not list an AI service named "openia"/)).toBeVisible();
  await typed.fill('local');
  await expect(page.getByText(/does not list an AI service named/)).toHaveCount(0);
});

test('a misspelled AI service name offers the listed service it most likely means, and one press uses it', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 0, provider: '', model: '', status: '', confirmed: false };
  const workerModels = [{ provider: 'anthropic', model: 'sonnet' }, { provider: 'openai', model: 'gpt-6.2-sol' }, { provider: 'openai', model: 'gpt-4o' }];
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: workerModels } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await chooseOption(page.getByLabel('AI service', { exact: true }), 'other');
  const typed = page.getByLabel('Other AI service', { exact: true });
  // A name far from every listed service gets the spelling hint but no guess.
  await typed.fill('my-local-llm');
  await expect(page.getByText(/does not list an AI service named "my-local-llm"/)).toBeVisible();
  // The hint names the listed services as the list above shows them, and points there to pick one.
  await expect(page.locator('#harness-provider-hint')).toContainText('It lists: Anthropic, OpenAI. To use one of those, choose it under AI service.');
  await expect(page.getByText(/Did you mean/)).toHaveCount(0);
  // Two swapped letters point to OpenAI, and the typed model is kept when the helper lists it for that service.
  await typed.fill('openia');
  await page.getByLabel('Model name', { exact: true }).fill('gpt-4o');
  await expect(page.getByText('Did you mean OpenAI?')).toBeVisible();
  const shots = process.env.SERVICE_TYPO_SHOT_DIR;
  if (shots) {
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.locator('.service-suggestion').scrollIntoViewIfNeeded();
      await page.screenshot({ path: `${shots}/service-suggestion-${width}.png` });
    }
  }
  await page.getByRole('button', { name: 'Use OpenAI', exact: true }).click();
  await expect(nativeField(page.getByLabel('AI service', { exact: true }))).toHaveValue('openai');
  await expect(page.getByLabel('Other AI service', { exact: true })).toHaveCount(0);
  await expect(nativeField(page.getByLabel('Model', { exact: true })).locator('option:checked')).toHaveText('gpt-4o');
  await expect(page.getByText(/Did you mean/)).toHaveCount(0);
});

test('a saved AI service the Worker does not report keeps every model in the Model list', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 1, provider: 'openia', model: 'gpt-4o', status: 'failed', confirmed: false, failure_reason: 'unknown_provider' };
  const workerModels = [{ provider: 'local', model: 'safe-model' }, { provider: 'litellm', model: 'chatgpt/gpt-6-astra' }];
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: workerModels } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  // The saved name is typed, so the Model list still offers every reported model and a different one can be picked.
  await expect(nativeField(page.getByLabel('AI service', { exact: true }))).toHaveValue('other');
  await expect(page.getByLabel('Other AI service', { exact: true })).toHaveValue('openia');
  await expect(nativeField(page.getByLabel('Model', { exact: true })).locator('option')).toHaveText(['local — safe-model', 'litellm — chatgpt/gpt-6-astra', 'Type a different model…']);
  await chooseOption(page.getByLabel('Model', { exact: true }), { label: 'litellm — chatgpt/gpt-6-astra' });
  await expect(nativeField(page.getByLabel('AI service', { exact: true }))).toHaveValue('litellm');
  await expect(page.getByLabel('Other AI service', { exact: true })).toHaveCount(0);
});

test('AI model settings offers known services and explains a model name until the helper reports its list', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
  const saves: Record<string, unknown>[] = [];
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON();
      if (input.action === 'save') saves.push(input);
      await route.fulfill({ json: settings });
    } else {
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [] } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  const service = page.getByLabel('AI service', { exact: true });
  await expect(nativeField(service).locator('option')).toHaveText(['Choose a service', 'Anthropic', 'OpenAI', 'Google', 'Other (type a name)']);
  await expect(page.getByLabel('Other AI service', { exact: true })).toHaveCount(0);
  await expect(page.getByLabel('Model name', { exact: true })).toHaveAccessibleDescription(/Use the name from your AI service/);
  await chooseOption(service, 'openai');
  await page.getByLabel('Model name', { exact: true }).fill('gpt-6.2-sol');
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  await expect.poll(() => saves.length).toBe(1);
  expect(saves[0]).toMatchObject({ provider: 'openai', model: 'gpt-6.2-sol' });
  await expect(page.getByRole('button', { name: 'Use this model', exact: true })).toBeEnabled();

  // Other still takes a typed name for a local or self-hosted service.
  await chooseOption(service, 'other');
  await page.getByLabel('Other AI service', { exact: true }).fill('local');
  await page.getByLabel('Model name', { exact: true }).fill('safe-model');
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  await expect.poll(() => saves.length).toBe(2);
  expect(saves[1]).toMatchObject({ provider: 'local', model: 'safe-model' });
});

test('a newer test started elsewhere stops this check without confirming', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let settings = { revision: 1, validation: 0, provider: 'local', model: 'safe-model', status: '', confirmed: false };
  const actions: string[] = [];
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON(); actions.push(input.action);
      if (input.action === 'validate') settings = { ...settings, validation: 1, status: 'pending' };
      await route.fulfill({ json: settings });
    } else {
      // Another window starts a newer test while this one waits.
      if (settings.validation === 1) settings = { ...settings, validation: 2 };
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'local', model: 'safe-model' }] } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  const alert = page.getByRole('region', { name: 'AI model', exact: true }).locator('[data-message="error"]');
  await expect(alert).toHaveText('A newer test started, perhaps from another window. Its result appears below.', { timeout: 15_000 });
  expect(actions).toEqual(['validate']);
});

test('a status check that keeps failing mid-test says the result appears after a refresh', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let settings = { revision: 1, validation: 0, provider: 'local', model: 'safe-model', status: '', confirmed: false };
  const actions: string[] = [];
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON(); actions.push(input.action);
      if (input.action === 'validate') settings = { ...settings, validation: 1, status: 'pending' };
      await route.fulfill({ json: settings });
    } else if (settings.status === 'pending') {
      await route.fulfill({ status: 500, json: { error: { code: 'unavailable', message: 'raw server text' } } });
    } else {
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'local', model: 'safe-model' }] } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  const alert = page.getByRole('region', { name: 'AI model', exact: true }).locator('[data-message="error"]');
  await expect(alert).toHaveText('Could not check the test result. The test may still be running; its result will appear after you refresh the page.', { timeout: 20_000 });
  expect(actions).toEqual(['validate']);
});

test('operator saves an API key that is never shown again, then removes it',{ tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let settings = { revision: 1, validation: 1, provider: 'anthropic', model: 'sonnet', status: 'failed', confirmed: false, failure_reason: 'credentials_unavailable' };
  let savedKeys: { provider: string; saved_at: string }[] = [];
  const posts: Record<string, unknown>[] = [];
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      const input = route.request().postDataJSON(); posts.push(input);
      if (input.action === 'save') {
        settings = { ...settings, revision: settings.revision + 1, status: 'unvalidated', failure_reason: '' };
        if (input.api_key) savedKeys = [{ provider: input.provider, saved_at: new Date().toISOString() }];
        if (input.remove_key) savedKeys = [];
      }
      if (input.action === 'validate') settings = { ...settings, validation: settings.validation + 1, status: 'pending' };
      await route.fulfill({ json: settings });
    } else {
      if (settings.status === 'pending') settings = { ...settings, status: 'failed', failure_reason: 'authentication_rejected' };
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'anthropic', model: 'sonnet' }], saved_keys: savedKeys, api_key_providers: ['anthropic'] } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await expect(page.getByText("Factory's helper has no login or key for Anthropic. Paste a key in the API key box.", { exact: true })).toBeVisible();
  const key = page.getByLabel('API key for Anthropic', { exact: true });
  await expect(key).toHaveAttribute('type', 'password');
  await expect(page.getByText("No key. Uses the server’s own sign-in, if any.", { exact: true })).toBeVisible();
  await key.fill('sk-ant-e2e-0123456789');
  await expect(page.getByText('Unsaved', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Use this model', exact: true }).click();
  await expect(page.getByText(/^Saved \D+ \d+$/)).toBeVisible();
  await expect(key).toHaveValue('');
  expect(posts.map((input) => input.action)).toEqual(['save', 'validate']);
  expect(posts[0].api_key).toBe('sk-ant-e2e-0123456789');
  expect(await page.locator('main').innerText()).not.toContain('sk-ant-e2e');
  await page.getByRole('button', { name: 'Remove saved key', exact: true }).click();
  await expect(page.getByText("No key. Uses the server’s own sign-in, if any.", { exact: true })).toBeVisible();
  expect(posts[2]).toMatchObject({ action: 'save', provider: 'anthropic', model: 'sonnet', remove_key: true });
  expect(posts[2].api_key).toBeUndefined();
});

test('AI model settings labels every field and says why actions are off', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toBeVisible();
  const section = page.getByRole('region', { name: 'AI model', exact: true });
  await expect(section).toContainText('AI service');
  await expect(page.getByLabel('AI service', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Model name', { exact: true })).toBeVisible();
  const save = page.getByRole('button', { name: 'Use this model', exact: true });
  await expect(save).toBeDisabled();
  await expect(page.getByText('Choose an AI service and a model to test.', { exact: true })).toBeVisible();
  await expect(page.getByText('Not tested', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Use this model for new work', exact: true })).toHaveCount(0);
  await chooseOption(page.getByLabel('AI service', { exact: true }), 'other');
  await page.getByLabel('Other AI service', { exact: true }).fill('local');
  await page.getByLabel('Model name', { exact: true }).fill('safe-model');
  await expect(save).toBeEnabled();
  await expect(page.getByText('Unsaved', { exact: true })).toBeVisible();
  const text = (await section.innerText()).toLowerCase();
  for (const term of ['harness', 'provider', 'revision', 'validation', 'unvalidated']) expect(text).not.toContain(term);
});

test('AI model settings turns each failed save into a next step', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 0, provider: 'local', model: 'safe-model', status: '', confirmed: false };
  const replies: ((route: import('@playwright/test').Route) => Promise<void>)[] = [
    (route) => route.fulfill({ status: 400, json: { error: { code: 'invalid_request', message: 'raw server text' } } }),
    (route) => route.fulfill({ status: 409, json: { error: { code: 'conflict', message: 'raw server text' } } }),
    (route) => route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'raw server text' } } }),
    (route) => route.fulfill({ status: 500, contentType: 'text/plain', body: 'not json' }),
    (route) => route.abort('connectionfailed'),
  ];
  await page.route('**/ui/api/v1/harness', (route) => route.request().method() === 'POST'
    ? replies.shift()!(route)
    : route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await page.getByLabel('Model name', { exact: true }).fill('other-model');
  const alert = page.getByRole('region', { name: 'AI model', exact: true }).locator('[data-message="error"]');
  for (const expected of [
    'Names must start with a letter or digit and use only letters, digits, dots, underscores, slashes, and dashes. Pick a name from the list if you are unsure.',
    'These settings changed in another window. Reload this page, then try again.',
    'Factory could not save your settings. Wait a moment, then try again.',
    'Something went wrong. Try again.',
    'Could not reach Factory. Check your connection, then try again.',
  ]) {
    await page.getByRole('button', { name: 'Use this model', exact: true }).click();
    await expect(alert).toHaveText(expected);
  }
  await expect(page.getByText('raw server text')).toHaveCount(0);
});

test('a confirmed model that is not ready yet says what to check', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 1, provider: 'local', model: 'safe-model', status: 'passed', confirmed: true };
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await expect(page.locator('.model-state')).toHaveText('Blocked');
  await expect(page.getByText("Check that Factory's helper is running and signed in.", { exact: true })).toBeVisible();
});

test('operator returning from confirmed AI model settings sees readiness without reloading', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  let ready = false;
  let settings = { revision: 1, validation: 1, provider: 'local', model: 'safe-model', status: 'passed', confirmed: false, failure_reason: '', checked_at: new Date().toISOString() };
  const withReadiness = (route: Route) => route.fetch().then(async (response) => route.fulfill({ response, json: { ...(await response.json()), execution_ready: ready } }));
  await page.route('**/ui/login', (route) => withReadiness(route));
  await page.route('**/ui/session', (route) => withReadiness(route));
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') {
      if (route.request().postDataJSON().action === 'confirm') { settings = { ...settings, confirmed: true }; ready = true; }
      await route.fulfill({ json: settings });
    } else {
      await route.fulfill({ json: { settings, worker_online: true, execution_ready: ready, worker_models: [{ provider: 'local', model: 'safe-model' }] } });
    }
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('link', { name: 'Set up agent' })).toBeVisible();

  await openAiModelSettings(page);
  await expect(page.getByRole('region', { name: 'AI model', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Use this model for new work', exact: true }).click();
  await expect(page.locator('.model-state').filter({ hasText: 'In use' })).toBeVisible();

  await page.getByRole('link', { name: 'Board', exact: true }).click();
  await expect(page.getByRole('link', { name: 'Set up agent' })).toHaveCount(0);
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill('Ready after confirming the model.');
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeEnabled();
});

test('operator sees a specific message for a failed Worker check', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const settings = { revision: 1, validation: 1, provider: 'litellm', model: 'chatgpt/gpt-6-astra', status: 'failed', confirmed: false, failure_reason: 'credentials_unavailable' };
  await page.route('**/ui/api/v1/harness', async (route) => {
    await route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'litellm', model: 'chatgpt/gpt-6-astra' }] } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await expect(page.getByText("Factory's helper has no login or key for litellm. Sign in with claude for Claude Code, or add the key to Pi's models.json or auth.json, then restart the helper with make up.", { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Use this model for new work', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Use this model', exact: true })).toBeEnabled();
});

for (const [reason, words] of [
  ['authentication_rejected', "Anthropic did not accept the helper's login or key. Replace the key or sign the helper in again."],
  ['model_unavailable', 'Anthropic does not offer sonnet. Pick another model.'],
  ['provider_unreachable', "Factory's helper could not connect to Anthropic. Check its internet connection and the AI service address."],
  ['timeout', 'Anthropic took too long to answer. Wait a few minutes.'],
  ['unknown_provider', "Factory's helper does not know an AI service named Anthropic. Choose one from the list or correct the name."],
  ['something_new', "The test failed for an unknown reason. Check the helper's lines in make logs."],
]) {
  test(`a failed model test says what happened and what to do: ${reason}`, async ({ page }) => {
    const fixture = await runtime();
    const settings = { revision: 1, validation: 1, provider: 'anthropic', model: 'sonnet', status: 'failed', confirmed: false, failure_reason: reason };
    await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings, worker_online: true, execution_ready: false, worker_models: [{ provider: 'anthropic', model: 'sonnet' }], saved_keys: [{ provider: 'anthropic', saved_at: '2020-12-07T12:00:00Z' }], api_key_providers: ['anthropic'] } }));
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await openAiModelSettings(page);
    await expect(page.locator('.settings-page p.error')).toHaveText(words);
    await expect(page.getByText('New tasks wait until a model passes.', { exact: true })).toBeVisible();
    // Nothing was in use, so nothing is said to be paused. A key from another year is dated with it.
    await expect(page.getByText('is paused too')).toHaveCount(0);
    await expect(page.getByText(/^Saved .*2020/)).toBeVisible();
  });
}

test('a failed test of the model in use says that it is paused too', async ({ page }) => {
  const fixture = await runtime();
  let settings = { revision: 1, validation: 1, provider: 'anthropic', model: 'sonnet', status: 'passed', confirmed: true, failure_reason: '' };
  await page.route('**/ui/api/v1/harness', async (route) => {
    if (route.request().method() === 'POST') settings = { ...settings, validation: 2, status: 'failed', confirmed: false, failure_reason: 'timeout' };
    await route.fulfill({ json: route.request().method() === 'POST' ? settings : { settings, worker_online: true, execution_ready: settings.confirmed, worker_models: [{ provider: 'anthropic', model: 'sonnet' }] } });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAiModelSettings(page);
  await page.getByRole('button', { name: 'Test again', exact: true }).click();
  await expect(page.locator('.settings-page p.error')).toHaveText('Anthropic took too long to answer. Wait a few minutes.');
  await expect(page.getByText('The model that was in use is paused too. New tasks wait until a model passes.', { exact: true })).toBeVisible();
});

test('operator can create, edit, pause and remove a schedule', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const marker = 'schedule task shown on its row';
  const requests: { method: string; path: string; ifMatch?: string }[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/ui/api/v1/schedules/')) requests.push({ method: request.method(), path: new URL(request.url()).pathname, ifMatch: request.headers()['if-match'] });
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();

  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  await page.locator('#schedule-task').fill(marker);
  await page.locator('#schedule-repeat').getByRole('radio', { name: 'Custom', exact: true }).check();
  await page.getByLabel('Cron', { exact: true }).fill('0 9 * * 1-5');
  await chooseOption(page.locator('#schedule-repository'), 'fixture');
  await page.getByRole('button', { name: 'Create schedule' }).click();
  const createdRow = page.locator('.schedule-row').filter({ has: page.getByRole('heading', { name: marker, exact: true }) });
  await expect(createdRow).toBeVisible();
  const scheduleID = await createdRow.locator('.schedule-id').getAttribute('title');
  expect(scheduleID).toBeTruthy();
  const row = page.locator('.schedule-row').filter({ has: page.locator(`.schedule-id[title="${scheduleID!}"]`) });
  await expect(row.locator('h3')).toHaveText(marker);
  const clock = (hour: number, minute: number) => page.evaluate(([h, m]) => new Date(2026, 0, 1, h, m).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }), [hour, minute]);
  const when = row.locator('.schedule-line .schedule-when');
  await expect(when).toHaveAccessibleName(new RegExp(` at ${await clock(9, 0)}`));

  const more = row.getByRole('button', { name: /^More for / });
  const choose = async (name: string) => {
    await more.click();
    await page.getByRole('button', { name, exact: true }).click();
  };
  await choose('Edit');
  const editForm = page.getByRole('form', { name: `Edit schedule ${scheduleID}` });
  await expect(editForm.getByLabel('Ticket', { exact: true })).toHaveValue(marker);
  await editForm.getByRole('radio', { name: 'Custom', exact: true }).check();
  await editForm.getByLabel('Cron', { exact: true }).fill('30 10 * * 1-5');
  await editForm.getByLabel('Ticket', { exact: true }).fill('updated schedule task');
  await editForm.getByRole('button', { name: 'Save schedule' }).click();
  await expect(editForm).toHaveCount(0);
  await expect(when).toHaveAccessibleName(new RegExp(` at ${await clock(10, 30)}`));
  await expect(row.locator('h3')).toHaveText('updated schedule task');

  await choose('Pause');
  const mark = row.locator('.schedule-mark');
  await expect(mark).toHaveAccessibleName('Paused');
  await expect(when).not.toHaveAccessibleName(/next/);
  await expect(page.locator('.action-toast')).toHaveText('Schedule paused.');
  await expect(page.locator('.action-toast')).toHaveAttribute('data-toast', 'note');
  await choose('Resume');
  await expect(mark).not.toHaveAccessibleName('Paused');
  await expect(when).toHaveAccessibleName(/next/);
  const confirm = page.getByRole('dialog', { name: 'Remove schedule?', exact: true });
  await choose('Remove');
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await expect(more).toBeFocused();
  await choose('Remove');
  await expect(confirm).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(confirm).toHaveCount(0);
  await expect(more).toBeFocused();
  // Neither Cancel nor Escape sent anything.
  expect(requests.filter((request) => request.method === 'DELETE')).toEqual([]);
  await choose('Remove');
  await confirm.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Schedule removed.' })).toBeVisible();
  await expect(row).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeFocused();
  // A removed schedule stays readable, folded away, and can no longer be changed.
  await page.locator('.removed-schedules summary').click();
  await expect(row.locator('h3')).toHaveText('updated schedule task');
  await expect(more).toHaveCount(0);
  expect(requests.filter((request) => ['PATCH', 'DELETE'].includes(request.method)).map((request) => request.ifMatch)).toEqual(['"1"', '"2"', '"3"', '"4"']);
});

test('operator sees the recovery count and can refresh it without inferring Worker health', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  const panel = page.getByRole('region', { name: 'Tickets needing recovery' });
  const count = panel.locator('[data-message="note"]');
  const recent = page.getByRole('region', { name: 'Recent tickets' });
  // With nothing to recover, activity is only in Settings.
  await expect(recent).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Helper sessions' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  await expect(panel).toHaveCount(0);
  await expect(page.locator('.job-link:visible')).toHaveCount(0);

  // Each answer stays until it is removed, not { times: 1 }: a background read of the count could use up a one-time
  // answer before the Refresh click, and the click would then get the real count.
  const operationsURL = '**/ui/api/v1/operations';
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
  await page.route(operationsURL, async (route) => {
    expect(route.request().method()).toBe('GET');
    await route.fulfill({ json: { recovery_needed: 3, running: 9 } });
  });
  await refresh.click();
  await expect(count).toHaveText('3');
  // What recovery means is one press away, beside the count.
  const meaning = panel.getByText(/Factory does not run it again/);
  await expect(meaning).toBeHidden();
  await panel.getByRole('button', { name: 'About recovery' }).click();
  await expect(meaning).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(recent).toBeVisible();
  await expect(recent.getByRole('heading')).toHaveText('Recent tickets');
  await page.unroute(operationsURL);

  await page.route(operationsURL, (route) => route.fulfill({ status: 503, json: { error: { message: 'private diagnostic' } } }));
  await refresh.click();
  await expect(count).toHaveText('Not loaded');
  await expect(panel).not.toContainText('private diagnostic');
  await page.unroute(operationsURL);

  await refresh.click();
  await expect(panel).toHaveCount(0);
  await expect(page.locator('.job-link:visible')).toHaveCount(0);
  await page.route(operationsURL, (route) => route.fulfill({ json: { running: 9 } }));
  await refresh.click();
  await expect(count).toHaveText('Not loaded');
});

test('a recovery count that cannot be read says so, and Try again reads it', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  const panel = page.getByRole('region', { name: 'Tickets needing recovery' });
  const count = panel.locator('[data-message="note"]');
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();

  // Each answer stays until it is removed, so a background read of the count cannot use it up before the click.
  const operationsURL = '**/ui/api/v1/operations';
  await page.route(operationsURL, (route) => route.fulfill({ status: 503, json: { error: { message: 'private diagnostic' } } }));
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(count).toHaveText('Not loaded');
  await expect(panel).not.toContainText('private diagnostic');
  const retry = panel.getByRole('button', { name: 'Try again', exact: true });
  await expect(retry).toBeVisible();
  await page.unroute(operationsURL);

  await page.route(operationsURL, (route) => route.fulfill({ json: { recovery_needed: 2, running: 1 } }));
  await retry.click();
  await expect(count).toHaveText('2');
  await expect(panel.getByRole('button', { name: 'Try again', exact: true })).toHaveCount(0);
  await page.unroute(operationsURL);

  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route(operationsURL, async (route) => { await held; await route.fulfill({ json: { recovery_needed: 3, running: 1 } }); });
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  // The last count stays while the next one is read.
  await expect(count).toHaveText('2');
  await expect(panel).not.toContainText('could not load');
  release();
  await expect(count).toHaveText('3');
  await expect(panel).not.toContainText('could not load');
});

test('signing out cancels a pending recovery count before entering the submitter workbench', async ({ page }) => {
  const fixture = await runtime();
  let capture!: (route: Route) => void;
  const pending = new Promise<Route>((resolve) => { capture = resolve; });
  await page.route('**/ui/api/v1/operations', (route) => capture(route), { times: 1 });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  const route = await pending;
  const panel = page.getByRole('region', { name: 'Tickets needing recovery' });
  const canceled = page.waitForEvent('requestfailed', (request) => request === route.request());
  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await canceled;
  await expect(panel).toHaveCount(0);

  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board' })).toBeVisible();
  await route.fulfill({ json: { recovery_needed: 42 } });
  await expect(panel).toHaveCount(0);
});

test('operator can inspect worker session summaries through the read-only dashboard', async ({ page }) => {
  const fixture = await runtime();
  const requests: { method: string; url: string }[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/ui/api/v1/worker-sessions')) requests.push({ method: request.method(), url: request.url() });
  });
  await page.goto(fixture.url);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  const denied = await page.request.get(`${fixture.url}/ui/api/v1/worker-sessions?limit=50`);
  expect(denied.status()).toBe(401);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await visitSettings(page, 'activity');
  const panel = page.getByRole('region', { name: 'Helper sessions' });
  // The table is folded away until the person opens it, and the summary shows how many rows are loaded.
  await expect(panel.locator('summary')).toContainText(/Helper sessions \(\d+\+?\)/);
  await expect(panel.getByText('session-latest')).toBeHidden();
  await panel.locator('summary').click();
  await expect(panel.getByRole('row')).toHaveCount(51);
  await expect(panel.getByText('worker-zeta')).toBeVisible();
  await expect(panel.getByText('session-latest')).toBeVisible();
  await expect(panel.getByRole('cell', { name: 'active' }).first()).toBeVisible();
  await expect(panel.getByRole('cell', { name: '—' }).first()).toBeVisible();
  await expect(panel.getByText('hidden-boot-id')).toHaveCount(0);
  const caveat = panel.getByText('It does not prove that the helper is running now.');
  await expect(caveat).toBeHidden();
  await panel.getByRole('columnheader', { name: /^Last seen/ }).getByRole('button', { name: 'About last seen' }).click();
  await expect(caveat).toBeVisible();
  await page.keyboard.press('Escape');
  const rendered = await panel.innerText();
  for (const forbidden of ['boot_id', 'capability', 'offline', 'assignment', 'progress']) expect(rendered).not.toContain(forbidden);
  expect(requests.some((request) => request.method !== 'GET')).toBe(false);
  expect(requests.some((request) => new URL(request.url).searchParams.has('before_id') !== new URL(request.url).searchParams.has('before_created_at'))).toBe(false);
  await panel.getByRole('button', { name: 'Load older sessions' }).click();
  await expect(panel.getByText('session-first')).toBeVisible();
  await expect(panel.getByText('session-oldest')).toBeVisible();
  const olderRequest = requests.find((request) => new URL(request.url).searchParams.has('before_id'));
  expect(olderRequest).toBeDefined();
  const cursor = new URL(olderRequest!.url).searchParams;
  expect(cursor.get('before_id')).toBe('session-48');
  expect(cursor.get('before_created_at')).toBe('2025-01-02T23:11:00Z');
  expect(requests.every((request) => request.method === 'GET')).toBe(true);
});

test('unsent task text and draft cards survive a reload in this tab until they are queued or discarded', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
  const drafts = threads.getByRole('region', { name: 'Drafts', exact: true });
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await threads.getByLabel('Ticket title', { exact: true }).fill('Keep this unsent task text');
  await reopen(page);
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await expect(threads.getByLabel('Ticket title', { exact: true })).toHaveValue('Keep this unsent task text');

  await chooseProject(page, 'fixture');
  await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await expect(page.locator('.drafts-tray summary').filter({ hasText: /^Drafts1$/ })).toBeVisible();
  await expect(page.locator('.draft-ticket')).toBeHidden();
  await page.locator('.drafts-tray summary').click();
  await expect(drafts.getByText('Keep this unsent task text')).toBeVisible();
  await reopen(page);
  await expect(drafts.getByText('Keep this unsent task text')).toBeVisible();
  await expect(threads.getByLabel('Ticket title', { exact: true })).toHaveValue('');

  await drafts.locator('.draft-ticket').getByRole('button', { name: 'More', exact: true }).click();
  await drafts.locator('.draft-ticket').getByRole('button', { name: 'Discard', exact: true }).click();
  await expect(drafts.getByText('Keep this unsent task text')).toHaveCount(0);
  await reopen(page);
  await expect(drafts.getByText('Keep this unsent task text')).toHaveCount(0);
});

test('a queued draft is removed from browser storage once it is sent', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
  const drafts = threads.getByRole('region', { name: 'Drafts', exact: true });
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await threads.getByLabel('Ticket title', { exact: true }).fill('Queue this draft and then reload');
  await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await reopen(page);
  await page.locator('.drafts-tray summary').click();
  await expect(drafts.getByText('Queue this draft and then reload')).toBeVisible();

  await drafts.locator('.draft-ticket').getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  const id = await page.locator('.thread-result h2').getAttribute('data-current-thread');
  await reopen(page);
  const queued = threads.locator(`.ticket-open[data-thread-id="${id}"]`);
  await expect(queued).toBeVisible();
  await expect(queued).toHaveText('Queue this draft and then reload');
  await expect(drafts.getByText('Queue this draft and then reload')).toHaveCount(0);
  await expect(drafts.locator('.draft-ticket')).toHaveCount(0);
});

test('a follow-up typed in a request survives a reload and is cleared once it is sent', async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await threads.getByLabel('Ticket title', { exact: true }).fill('Start a request for the follow-up check');
  await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await threads.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', /.+/);
  const threadID = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
  expect(threadID).toBeTruthy();
  const followUp = page.getByPlaceholder('Add a comment');
  await followUp.fill('Keep this follow-up text');
  // Escape closes the review even with text in the field, because the text is kept.
  await followUp.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true })).toHaveCount(0);
  const card = page.locator(`[data-thread-id="${threadID}"]`);
  await expect(card).toBeFocused();
  await card.click();
  await expect(followUp).toHaveValue('Keep this follow-up text');
  await reopen(page);
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', threadID);
  await expect(followUp).toHaveValue('Keep this follow-up text');

  await page.getByRole('button', { name: 'Send back', exact: true }).click();
  // The sent notice clears itself once the quick fixture job finishes, so check the request instead.
  await expect(page.locator('.submitted-specification .specification-text').last()).toHaveText('Keep this follow-up text');
  await expect(followUp).toHaveValue('');
  await reopen(page);
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', threadID);
  await expect(followUp).toBeVisible();
  await expect(followUp).toHaveValue('');
  await expect(page.locator('[data-kind=comment]')).toContainText('Keep this follow-up text');
});

test('unavailable browser storage does not stop drafting or show an error', async ({ page }) => {
  const fixture = await runtime();
  await page.addInitScript(() => {
    const deny = () => { throw new DOMException('The quota has been exceeded.', 'QuotaExceededError'); };
    Storage.prototype.setItem = deny;
    Storage.prototype.getItem = deny;
    Storage.prototype.removeItem = deny;
  });
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await threads.getByLabel('Ticket title', { exact: true }).fill('Draft while storage is blocked');
  await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await expect(threads.getByRole('region', { name: 'Drafts', exact: true }).getByText('Draft while storage is blocked')).toBeVisible();
  await expect(page.locator('[data-message="error"]')).toHaveCount(0);
});

test('Thread owner sees a verified source edit and inbox notice after reload without operator controls', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Inbox' })).toBeVisible();
  const submitterCookie = (await page.context().cookies(new URL(fixture.url).origin)).find((cookie) => cookie.name === 'factory_operator_session');
  expect(submitterCookie?.httpOnly).toBe(true);
  expect(submitterCookie?.secure).toBe(true);
  for (const forbidden of ['Schedules', 'Helper sessions', 'Tickets needing recovery', 'Recent tickets']) {
    await expect(page.getByRole('heading', { name: forbidden, exact: true })).toHaveCount(0);
  }

  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill(sourceEditTask);
  await page.getByRole('button', { name: 'Save as draft' }).click();
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  const threadHeading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
  await expect(threadHeading).toBeVisible();
  const threadID = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
  expect(threadID).toBeTruthy();
  const job = page.locator('.thread-job').first();
  await expect(page.locator('.thread-result .ticket-facts .status-chip')).toContainText('Ready to review', { timeout: 30_000 });
  const passedCheck = job.getByRole('button', { name: '1 passed: Project check 1 passed', exact: true });
  await expect(passedCheck).toBeVisible();
  await expect(job.locator('.check-mark')).toHaveText('Project check 1');
  await expect(job.locator('.diff-line, .change-bar')).toHaveCount(0);
  await expect(page.locator('.submitted-specification')).toContainText(sourceEditTask);
  await expect(page.locator('.ticket-board').getByText(sourceEditTask).first()).toBeVisible();

  await reopen(page);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', threadID);
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await expect(page.locator('.thread-result .ticket-facts .status-chip')).toContainText('Ready to review');
  await expect(page.locator('.submitted-specification')).toContainText(sourceEditTask);
  await expect(page.locator('.submitted-specification script')).toHaveCount(0);
  await expect(passedCheck).toBeVisible();
  await expect(job.locator('.check-mark')).toHaveText('Project check 1');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
  await visitPage(page, 'Inbox');
  // The fixture reuses this exact task to trigger a verified source edit on each run.
  const latest = page.locator('.notification-list').getByRole('button', { name: sourceEditTask, exact: true }).first();
  await expect(latest).toBeVisible({ timeout: 10_000 });
  await latest.click();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', threadID);
  await expect(page.getByRole('heading', { name: 'Schedules' })).toHaveCount(0);
});

for (const role of ['submitter', 'operator'] as const) {
  test(`${role} Thread selection moves mobile focus and viewport, but polling does not`, async ({ page }) => {
    const fixture = await runtime();
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(role === 'submitter' ? fixture.submitterToken : fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();

    const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
    await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
    await chooseProject(page, 'fixture');
    await threads.getByLabel('Ticket title', { exact: true }).fill('Create a Thread to reopen on mobile.');
    await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
    await page.locator('.drafts-tray summary').click();
    await threads.getByRole('button', { name: 'Send', exact: true }).click();
    const heading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
    await expect(heading).toBeVisible();
    const threadID = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
    if (role === 'operator') {
      // Unrelated list updates above Threads can change the page height during this assertion.
      await page.route('**/ui/api/v1/jobs?newest=true&limit=50', (route) => route.fulfill({ json: { jobs: [] } }));
      await page.route('**/ui/api/v1/schedules', (route) => route.fulfill({ json: { schedules: [] } }));
    }
    await reopen(page);

    const select = threads.locator(`[data-thread-id="${threadID}"]`);
    const detail = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
    await expect(detail).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(select).toBeFocused();
    // The run may be working, in the last lane, or already failed, in the first one. Opening the card hides its tools and the
    // poll can change its lane, so the page gets shorter: at the end of the page the browser must then scroll up. Room above
    // and below the board leaves only scrolling that the app causes.
    await page.evaluate(() => { document.body.style.paddingBlock = '100vh'; });
    await select.evaluate(button => button.scrollIntoView({ block: 'center' }));
    const before = await page.evaluate(() => window.scrollY);
    expect(before).toBeGreaterThan(0);
    await select.press('Enter');
    await expect(detail).toBeFocused();
    await expect(detail).toBeInViewport({ ratio: 0.95 });
    const close = page.getByRole('button', { name: 'Close', exact: true });
    await close.focus();
    await page.route(`**/ui/api/v1/threads/${threadID}`, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      body.thread.status = 'need_attention';
      body.thread.outcome = 'failed';
      body.thread.failure_reason = 'Updated on poll';
      await route.fulfill({ response, json: body });
    }, { times: 1 });
    await expect(threads.locator('.decision-block .outcome-sentence')).toHaveText('Updated on poll.', { timeout: 10_000 });
    await expect(close).toBeFocused();
    await expect(detail).toBeInViewport();
    expect(await page.evaluate(() => window.scrollY)).toBe(before);
  });
}

for (const failure of ['none', 'refresh', 'selection'] as const) {
  test(`Thread reselection during completion (failure: ${failure})`, async ({ page }) => {
    const fixture = await runtime();
    await page.clock.install({ time: new Date('2025-01-01T00:00:00Z') });
    await page.clock.pauseAt(new Date('2025-01-01T00:01:00Z'));
    await page.emulateMedia({ reducedMotion: 'reduce' });
    // A notification can reselect the same ticket while its modal keeps the board inert.
    await page.addInitScript(() => {
      localStorage.setItem('factory.alerts', 'on');
      const alerts = new Map<string, () => void>();
      Object.assign(window, { alerts });
      Object.defineProperty(window, 'Notification', { value: class {
        static permission = 'granted';
        onclick?: () => void;
        constructor(_title: string, options: NotificationOptions) {
          if (options.tag) alerts.set(options.tag, () => this.onclick?.());
        }
        close() {}
      } });
    });
    await page.goto(fixture.url);
    await page.getByLabel('Access token').fill(fixture.token);
    await page.getByRole('button', { name: 'Sign in' }).click();

    const threads = page.getByRole('region', { name: 'Your tickets', exact: true });
    await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
    await chooseProject(page, 'fixture');
    await threads.getByLabel('Ticket title', { exact: true }).fill('Create a Thread for the completion race.');
    await threads.getByRole('button', { name: 'Save as draft', exact: true }).click();
    await page.locator('.drafts-tray summary').click();
    await threads.getByRole('button', { name: 'Send', exact: true }).click();
    await expect(threads.locator('.thread-job')).toHaveCount(1);
    const heading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
    const id = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
    const detailURL = `**/ui/api/v1/threads/${id}`;
    const selection = page.getByRole('link', { name: 'Open full page' });
    const reselect = async () => {
      await selection.focus();
      await page.evaluate(id => (window as unknown as { alerts: Map<string, () => void> }).alerts.get(id)!(), id);
    };
    // Simulate a new question arriving while this tab is in the background.
    await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, value: true }); });
    await page.route(detailURL, async route => {
      const response = await route.fetch();
      const body = await response.json();
      body.thread.mine = true;
      body.thread.state = 'needs_you';
      await route.fulfill({ response, json: body });
    }, { times: 1 });
    await page.clock.runFor(5000);
    await page.waitForFunction(id => (window as unknown as { alerts: Map<string, () => void> }).alerts.has(id), id);
    await page.evaluate(() => Reflect.deleteProperty(document, 'hidden'));
    async function holdNextRequest(url: string) {
      let capture!: (route: Route) => void;
      const request = new Promise<Route>((resolve) => { capture = resolve; });
      let held = false;
      await page.route(url, (route) => {
        if (held) return route.fallback();
        held = true;
        capture(route);
      });
      return { request };
    }
    const completionRequest = await holdNextRequest(`${detailURL}/complete`);
    const selectionRequest = await holdNextRequest(detailURL);

    const peek = threads.getByRole('dialog', { name: 'Ticket review' });
    const controls = peek.getByLabel('More actions', { exact: true });
    await expect(controls).toBeVisible();
    const complete = peek.getByRole('button', { name: 'Close ticket' });
    await peek.getByLabel('More actions', { exact: true }).click();
    await complete.click();
    await page.getByRole('dialog', { name: 'Close this ticket?', exact: true }).getByRole('button', { name: 'Close ticket', exact: true }).click();
    const completion = await completionRequest.request;
    await reselect();
    const selectionRoute = await selectionRequest.request;
    const openDetail = await selectionRoute.fetch();
    expect(openDetail.ok()).toBe(true);
    await expect(selection).toBeFocused();
    const refreshRequest = await holdNextRequest(detailURL);
    await completion.continue();
    const refreshRoute = await refreshRequest.request;
    const selectionFinished = page.waitForEvent('requestfinished', (request) => request === selectionRoute.request());
    if (failure === 'selection') {
      await selectionRoute.fulfill({ status: 503, json: { message: 'Selection unavailable' } });
      await selectionFinished;
      await refreshRoute.continue();
      await expect(heading).toBeVisible();
      await expect(controls).toHaveCount(0);
      await expect(selection).toBeFocused();
      return;
    }

    if (failure === 'refresh') {
      await refreshRoute.fulfill({ status: 503, json: { message: 'Completion refresh unavailable' } });
      await expect(page.locator('[data-message="error"]').filter({ hasText: 'Completion refresh unavailable' })).toBeVisible();
      await expect(selection).toBeFocused();
    } else {
      await refreshRoute.continue();
      await expect(controls).toHaveCount(0);
      await expect(heading).toBeFocused();
    }
    await selectionRoute.fulfill({ response: openDetail });
    await selectionFinished;
    await page.unrouteAll({ behavior: 'wait' });
    if (failure === 'refresh') {
      await page.clock.runFor(6000);
      await expect(controls).toHaveCount(0);
      await expect(heading).toBeFocused();
      return;
    }

    await page.route(detailURL, (route) => route.fulfill({ status: 503, json: { message: 'Detail unavailable' } }), { times: 1 });
    await reselect();
    await expect(page.locator('[data-message="error"]').filter({ hasText: 'Detail unavailable' })).toBeVisible();
    await expect(controls).toHaveCount(0);
    await page.route(detailURL, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      body.thread.title = 'Updated on poll';
      body.thread.status = 'done';
      body.thread.outcome = 'failed';
      body.thread.failure_reason = 'The build broke';
      body.jobs.at(-1).status = 'failed';
      await route.fulfill({ response, json: body });
    }, { times: 1 });
    await page.clock.runFor(6000);
    await expect(heading).toHaveText('Updated on poll');
    await expect(threads.locator('.request-context .status-chip')).toHaveText('Done');
    await expect(threads.locator('.decision-block .outcome-sentence')).toHaveText('The build broke.');
    await expect(selection).toBeFocused();
  });
}

test('operator can sign in, admit and inspect a job, and sign out', { tag: '@core' }, async ({ page, context }) => {
  const fixture = await runtime();
  const origin = new URL(fixture.url).origin;
  await page.goto(fixture.url);
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await expect(page.locator('#new-request')).toHaveCount(0);

  await page.getByLabel('Access token').fill('not-the-operator-token');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-message="error"]')).toContainText('access token was not accepted');
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();

  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  const cookies = await context.cookies(origin);
  const session = cookies.find((cookie) => cookie.name === 'factory_operator_session');
  expect(session, 'dashboard session cookie').toBeDefined();
  expect(session?.secure).toBe(true);
  expect(session?.httpOnly).toBe(true);
  expect(session?.sameSite).toBe('Strict');
  expect(session?.value).not.toBe(fixture.token);

  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill(sourceEditTask);
  const admission = page.waitForResponse((response) => response.request().method() === 'POST' && new URL(response.url()).pathname === '/ui/api/v1/threads');
  await page.getByRole('dialog', { name: 'New ticket' }).getByRole('button', { name: 'Start', exact: true }).click();
  const jobID = (await (await admission).json() as { job: { id: string } }).job.id;
  expect(jobID).toBeTruthy();
  await expect(page.getByRole('dialog', { name: 'Ticket review' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Ticket review' })).toHaveCount(0);
  // Recent requests is on the page while a request needs recovery.
  await page.route('**/ui/api/v1/operations', (route) => route.fulfill({ json: { recovery_needed: 1, running: 0 } }));
  await page.getByRole('link', { name: 'Schedules', exact: true }).click();
  const jobLink = page.locator(`.job-link[title="${jobID}"]`);
  await expect(jobLink).toBeVisible({ timeout: 10_000 });
  // The real job list names the operator's own request by its task.
  await expect(jobLink).toHaveText(sourceEditTask);
  await jobLink.click();
  await expect(page.locator('#detail-title')).toHaveText(sourceEditTask);
  const detail = page.locator('#detail');
  await expect(detail.getByText('Ready to review', { exact: true })).toBeVisible({ timeout: 15_000 });
  await expect(page.getByText('Pull request')).toHaveCount(0);
  await expect(detail.getByText('Not needed', { exact: true })).toBeVisible();
  const close = page.getByRole('button', { name: 'Close', exact: true });
  await close.click();
  const jobURL = `**/ui/api/v1/jobs/${jobID}`;
  for (const [state, label] of [['needs_operator', 'Needs an admin'], ['unavailable', 'Unavailable']]) {
    await page.route(jobURL, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...(await response.json()), status: 'running', recovery_state: state } });
    });
    await jobLink.click();
    await expect(detail.getByText(label, { exact: true })).toBeVisible();
    await expect(detail.getByText('Working', { exact: true })).toBeVisible();
    if (state === 'needs_operator') await expect(detail.getByText(/does not prove the process stopped/)).toBeVisible();
    await page.unroute(jobURL);
    await close.click();
    await expect(detail).toHaveCount(0);
  }

  // The fixture has no live model. Add its reply to the real timeline response.
  await page.route('**/ui/api/v1/threads/*/entries?*', async route => {
    const response = await route.fetch();
    const body = await response.json();
    const request = body.entries.find((entry: { kind: string; body: string }) => entry.kind === 'request' && entry.body === sourceEditTask);
    if (request) body.entries.push({ ...request, id: request.job_id + ':result', kind: 'result', author_kind: 'agent', author: 'Agent', body: operatorReply });
    await route.fulfill({ response, json: body });
  });
  await page.getByRole('link', { name: 'Board', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  await chooseProject(page, 'fixture');
  await page.getByLabel('Ticket title', { exact: true }).fill(sourceEditTask);
  await page.getByRole('button', { name: 'Save as draft', exact: true }).click();
  await page.locator('.drafts-tray summary').click();
  await page.getByRole('button', { name: 'Send', exact: true }).click();
  const threadHeading = page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 });
  await expect(threadHeading).toBeVisible({ timeout: 10_000 });
  const threadID = (await page.locator('.thread-result h2').getAttribute('data-current-thread')) ?? '';
  expect(threadID).toBeTruthy();
  const review = page.getByRole('dialog', { name: 'Ticket review' });
  await expect(review.locator('.specification-text')).toHaveText(sourceEditTask);
  await expect(review.locator('.task-reply')).toHaveText(operatorReply);
  await reopen(page);
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await expect(page.locator('.thread-result h2')).toHaveAttribute('data-current-thread', threadID);
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await expect(review.locator('.specification-text')).toHaveText(sourceEditTask);
  await expect(review.locator('.task-reply')).toHaveText(operatorReply);
  await page.keyboard.press('Escape');
  await expect(review).toHaveCount(0);

  await openAccount(page);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  const protectedResponse = await page.request.get(`${origin}/ui/api/v1/jobs?limit=100`);
  expect(protectedResponse.status()).toBe(401);
  await expect.poll(async () => (await context.cookies(origin)).some((cookie) => cookie.name === 'factory_operator_session')).toBe(false);
});

test('with sign-in off the sidebar says so instead of offering Sign out', async ({ page }) => {
  const fixture = await runtime();
  const signInOff = (route: Route) => route.fetch().then(async (response) => route.fulfill({ response, json: { ...(await response.json()), sign_in_off: true } }));
  await page.route('**/ui/login', (route) => signInOff(route));
  await page.route('**/ui/session', (route) => signInOff(route));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openAccount(page);
  await expect(page.getByText('Sign-in is off on this computer', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toHaveCount(0);
});
