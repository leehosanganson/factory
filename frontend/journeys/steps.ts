import { expect, type APIRequestContext, type Page } from '@playwright/test';
import { createBdd, test as base } from 'playwright-bdd';
import { Factory, owner } from './factory.js';

type Login = { username: string; password: string };

// factory is one installation per scenario, so no journey depends on what another one did.
export const test = base.extend<{ factory: Factory; teammates: Map<string, { page: Page; invite: string }> }>({
  // eslint-disable-next-line no-empty-pattern
  factory: async ({}, use, info) => {
    const factory = new Factory();
    try {
      await factory.start();
      await use(factory);
    } finally {
      if (info.status !== info.expectedStatus) await info.attach('logs', { body: factory.logs(), contentType: 'text/plain' });
      await factory.stop();
    }
  },
  // eslint-disable-next-line no-empty-pattern
  teammates: async ({}, use) => {
    const joined = new Map<string, { page: Page; invite: string }>();
    await use(joined);
    for (const { page } of joined.values()) await page.context().close();
  },
});

const { Given, When, Then } = createBdd(test);

const onPhone = (page: Page) => page.evaluate(() => matchMedia('(width < 941px)').matches);
const sheet = (page: Page, name: string) => page.getByRole('dialog', { name, exact: true });
const board = (page: Page) => page.getByRole('heading', { level: 1, name: 'Board', exact: true });
const projectTitle = (page: Page, name: string) => page.getByRole('heading', { level: 1, name, exact: true });

async function signIn(page: Page, { username, password }: Login) {
  await page.getByLabel('Username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

// openMenu shows the navigation, which a phone keeps behind More.
async function openMenu(page: Page) {
  if (await onPhone(page)) await page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('button', { name: 'More', exact: true }).click();
  return page.getByRole('complementary', { name: 'Workspace navigation' });
}

async function openProject(page: Page, name: string) {
  await (await openMenu(page)).getByRole('link', { name, exact: true }).click();
  await expect(projectTitle(page, name)).toBeVisible();
}

async function makeProject(page: Page, name: string) {
  const start = page.getByRole('region', { name: 'Get started' }).getByRole('button', { name: 'New project' });
  if (await start.isVisible()) await start.click();
  else await (await openMenu(page)).getByRole('button', { name: 'New project' }).click();
  await sheet(page, 'New project').getByLabel('Name', { exact: true }).fill(name);
  await sheet(page, 'New project').getByRole('button', { name: 'Create project' }).click();
  await expect(projectTitle(page, name)).toBeVisible();
}

const startTicket = (page: Page) => page.getByRole('button', { name: 'New ticket', exact: true }).first().click();

// chooseModel puts the computer's first model to use, for the journeys that start after setup.
async function chooseModel(request: APIRequestContext, origin: string) {
  type State = { settings: { revision: number; validation: number }; worker_models: object[]; agents: { name: string }[]; execution_ready: boolean };
  const path = `${origin}/ui/api/v1/harness`;
  const read = async () => await (await request.get(path)).json() as State;
  await request.post(`${origin}/ui/login`, { form: owner, headers: { Origin: origin } });
  const { csrf } = await (await request.get(`${origin}/ui/session`)).json() as { csrf: string };
  const send = async (data: object) => await (await request.post(path, { data, headers: { Origin: origin, 'X-CSRF-Token': csrf }, failOnStatusCode: true })).json() as State['settings'];
  await expect.poll(async () => (await read()).worker_models?.length, { message: 'the computer connects' }).toBeGreaterThan(0);
  const { settings: { revision, validation }, worker_models: [model], agents } = await read();
  const agent = agents[0].name;
  const saved = await send({ agent, action: 'save', revision, validation, ...model });
  await send({ agent, action: 'validate', use: true, revision: saved.revision, validation: saved.validation });
  await expect.poll(async () => (await read()).execution_ready, { message: 'the model is in use' }).toBe(true);
}

Given('a new Factory with a computer that is signed in to Claude Code', ({ factory }) => factory.startWorker('good-login'));
Given('a new Factory with a computer that is not signed in', ({ factory }) => factory.startWorker());
Given('a new Factory with a computer whose login has expired', ({ factory }) => factory.startWorker('expired-login'));
Given('a Factory that is ready for work', async ({ factory, request }) => {
  factory.startWorker('good-login');
  await chooseModel(request, factory.url);
});

When(/^I (?:am signed|sign) in$/, async ({ factory, page }) => {
  await page.goto(`${factory.url}/ui`);
  await signIn(page, owner);
  await expect(board(page)).toBeVisible();
});
When('I sign out and come back the next day', async ({ page, factory }) => {
  await openMenu(page);
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
  await page.goto(factory.url);
  await signIn(page, owner);
});

When('I press {string}', ({ page }, name: string) => page.getByRole('button', { name, exact: true }).or(page.getByRole('link', { name, exact: true })).click());
When('I open the Board', async ({ page }) => { await (await openMenu(page)).getByRole('link', { name: 'Board', exact: true }).click(); });
Then('I see the Board', ({ page }) => expect(board(page)).toBeVisible());
Then('I read {string}', ({ page }, words: string) => expect(page.getByRole('main').getByText(words)).toBeVisible());
Then('the next step is {string}', ({ page }, step: string) => expect(page.getByRole('region', { name: 'Get started' }).locator('[aria-current="step"]')).toContainText(step));

When('I paste an API key and press {string}', async ({ page }, button: string) => {
  await page.getByLabel('API key for Anthropic').fill('good-login');
  await page.getByRole('button', { name: button, exact: true }).click();
});
Then('the model is in use', ({ page }) => expect(page.getByText('In use', { exact: true })).toBeVisible());

When('I make the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the project {string}', ({ page }, name: string) => makeProject(page, name));
Given('the projects {string} and {string}', async ({ page }, first: string, second: string) => {
  await makeProject(page, first);
  await makeProject(page, second);
});
When('I open the project {string}', ({ page }, name: string) => openProject(page, name));
Then('I can open the project {string}', ({ page }, name: string) => openProject(page, name));

When('I start a new ticket', ({ page }) => startTicket(page));
Then('the new ticket is for {string}', ({ page }, project: string) => expect(sheet(page, 'New ticket').getByRole('button', { name: 'Project', exact: true })).toHaveText(project));
When('I ask for {string}', async ({ page }, task: string) => {
  await startTicket(page);
  await sheet(page, 'New ticket').getByLabel('Ticket title', { exact: true }).fill(task);
  await sheet(page, 'New ticket').locator('#assign-request').click();
});
Then('the ticket belongs to {string}', async ({ page }, project: string) => {
  // Sending a ticket opens it.
  const ticket = sheet(page, 'Ticket review');
  await ticket.getByText('Details', { exact: true }).click();
  await expect(ticket.getByText(`: ${project}`)).toBeVisible();
});
Then('the agent answers {string}', ({ page }, words: string) => expect(page.getByText(words).first()).toBeVisible({ timeout: 45_000 }));
When('I keep the result', async ({ page }) => {
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, keep these changes', exact: true }).click();
});
Then('the ticket is done', ({ page }) => expect(sheet(page, 'Ticket review').getByText('Done', { exact: true }).first()).toBeVisible());

When('I write the note {string}', async ({ page }, title: string) => {
  await page.getByRole('button', { name: 'Add to project', exact: true }).click();
  await page.getByRole('button', { name: 'New note', exact: true }).click();
  await page.locator('.new-page > input').fill(title);
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
});
Then('{string} has the note {string}', async ({ page }, project: string, note: string) => {
  if (await page.getByRole('dialog').first().isVisible()) await page.keyboard.press('Escape');
  await openProject(page, project);
  await expect(page.getByRole('link', { name: note, exact: true }).first()).toBeVisible();
});

When('I invite {string}', async ({ page, teammates, browser }, name: string) => {
  await page.goto(`${new URL(page.url()).origin}/ui#teammates`);
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const card = page.getByRole('region', { name: 'People', exact: true });
  await card.getByLabel('Their name (optional)', { exact: true }).fill(name);
  await card.getByRole('button', { name: 'Create invite link', exact: true }).click();
  const invite = await page.getByRole('region', { name: /^Invite link/ }).locator('code').innerText();
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  teammates.set(name, { page: await context.newPage(), invite });
});
When('{string} opens the link and chooses a password', async ({ teammates }, name: string) => {
  const { page, invite } = teammates.get(name)!;
  await page.goto(invite);
  await page.getByLabel('Username', { exact: true }).fill(name);
  await page.getByLabel('Password', { exact: true }).fill('another-long-password');
  await page.getByRole('button', { name: 'Join', exact: true }).click();
});
Then('{string} sees the Board', ({ teammates }, name: string) => expect(board(teammates.get(name)!.page)).toBeVisible());
Then('{string} can open the project {string}', ({ teammates }, name: string, project: string) => openProject(teammates.get(name)!.page, project));
