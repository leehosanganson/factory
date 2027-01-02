import { basename } from 'node:path';
import { expect, type APIRequestContext, type Browser, type Locator, type Page } from '@playwright/test';
import { createBdd, test as base } from 'playwright-bdd';
import { Factory, owner } from './factory.js';
import { Recorder } from './record.js';

type Login = { username: string; password: string };
export type User = { page: Page; invite: string; login: Login };

// factory is one installation per scenario, so no journey depends on what another one did.
export const test = base.extend<{ factory: Factory; users: Map<string, User>; phone: { key: string; codes: string[] }; paper: { id: string }; recorder: Recorder | undefined }>({
  // eslint-disable-next-line no-empty-pattern
  factory: async ({}, use, info) => {
    const factory = new Factory();
    try {
      await factory.start(info.tags);
      await use(factory);
    } finally {
      if (info.status !== info.expectedStatus) await info.attach('logs', { body: factory.logs(), contentType: 'text/plain' });
      await factory.stop();
    }
  },
  // eslint-disable-next-line no-empty-pattern
  users: async ({}, use) => {
    const joined = new Map<string, User>();
    await use(joined);
    for (const { page } of joined.values()) await page.context().close();
  },
  // phone holds the key of an authenticator app, and the recovery codes its owner wrote down.
  // eslint-disable-next-line no-empty-pattern
  phone: async ({}, use) => use({ key: '', codes: [] }),
  // paper holds the ID of an asset that a person wrote down.
  // eslint-disable-next-line no-empty-pattern
  paper: async ({}, use) => use({ id: '' }),
  // recorder writes the journey down for people and agents, only when `pnpm run journey` asks for it.
  recorder: async ({ page }, use, info) => {
    const out = process.env.JOURNEY_OUT;
    if (!out) return use(undefined);
    const recorder = new Recorder(page, info, out, `journeys/${basename(info.file).replace(/\.spec\.js$/, '')}`);
    await recorder.start();
    await use(recorder);
    await recorder.stop();
  },
});

export const { Given, When, Then, BeforeStep, AfterStep } = createBdd(test);

BeforeStep(async ({ recorder, $step }) => { await recorder?.before($step.title); });
AfterStep(async ({ recorder, $step }) => { await recorder?.after($step.title); });

const onPhone = (page: Page) => page.evaluate(() => matchMedia('(width < 941px)').matches);
export const sheet = (page: Page, name: string) => page.getByRole('dialog', { name, exact: true });
export const board = (page: Page) => page.getByRole('heading', { level: 1, name: 'Board', exact: true });
export const projectTitle = (page: Page, name: string) => page.getByRole('heading', { level: 1, name, exact: true });

export async function signIn(page: Page, { username, password }: Login) {
  await page.getByLabel('Email or username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

// openMenu shows the navigation, which a phone keeps behind More.
export async function openMenu(page: Page) {
  if (await onPhone(page)) await page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('button', { name: 'More', exact: true }).click();
  return page.getByRole('complementary', { name: 'Workspace navigation' });
}

export async function openProject(page: Page, name: string) {
  await (await openMenu(page)).getByRole('link', { name, exact: true }).click();
  await expect(projectTitle(page, name)).toBeVisible();
}

export async function makeProject(page: Page, name: string) {
  const start = page.getByRole('region', { name: 'Get started' }).getByRole('button', { name: 'New project' });
  if (await start.isVisible()) await start.click();
  else await (await openMenu(page)).getByRole('button', { name: 'New project' }).click();
  await sheet(page, 'New project').getByLabel('Name', { exact: true }).fill(name);
  await sheet(page, 'New project').getByRole('button', { name: 'Create project' }).click();
  await expect(projectTitle(page, name)).toBeVisible();
}

export const startTicket = (page: Page) => page.getByRole('button', { name: 'New ticket', exact: true }).first().click();

// activateAgent puts the computer's agent to use, for the journeys that start after setup.
export async function activateAgent(request: APIRequestContext, origin: string) {
  type State = { settings: { revision: number; validation: number }; setups: object[]; agents: { name: string }[]; execution_ready: boolean };
  const path = `${origin}/ui/api/v1/harness`;
  const read = async () => await (await request.get(path)).json() as State;
  await request.post(`${origin}/ui/login`, { form: owner, headers: { Origin: origin } });
  const { csrf } = await (await request.get(`${origin}/ui/session`)).json() as { csrf: string };
  const send = async (data: object) => await (await request.post(path, { data, headers: { Origin: origin, 'X-CSRF-Token': csrf }, failOnStatusCode: true })).json() as State['settings'];
  await expect.poll(async () => (await read()).setups?.length, { message: 'the computer connects' }).toBeGreaterThan(0);
  const { settings: { revision, validation }, agents } = await read();
  const agent = agents[0].name;
  const saved = await send({ agent, action: 'save', revision, validation });
  await send({ agent, action: 'validate', use: true, revision: saved.revision, validation: saved.validation });
  await expect.poll(async () => (await read()).execution_ready, { message: 'the agent is ready' }).toBe(true);
}

// openPage opens a page of the navigation. Its link may carry a count, such as Inbox 1.
export async function openPage(page: Page, name: string) {
  await closeTicket(page);
  await (await openMenu(page)).getByRole('link', { name: new RegExp(`^${name}\\b`) }).first().click();
  await expect(page.getByRole('heading', { level: 1, name: new RegExp(`^${name}\\b`) })).toBeVisible();
}

export async function signOut(page: Page) {
  await openMenu(page);
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
}

export const review = (page: Page) => sheet(page, 'Ticket review');

export async function closeTicket(page: Page) {
  if (!await review(page).isVisible()) return;
  await review(page).getByRole('button', { name: 'Close', exact: true }).click();
  await expect(review(page)).toBeHidden();
}

type Ticket = { criteria?: string[]; due?: 'Today' | 'Tomorrow'; assignee?: string; goal?: string; priority?: string; label?: string };

// awayFromMidnight keeps "today" the same day from here to the end of the scenario.
export async function awayFromMidnight() {
  const midnight = new Date();
  midnight.setHours(24, 0, 0, 0);
  const left = midnight.getTime() - Date.now();
  if (left > 60_000) return;
  test.setTimeout(test.info().timeout + left);
  await new Promise((next) => setTimeout(next, left));
}

// addTicket writes a ticket that no agent starts on, from the page of its project.
export async function addTicket(page: Page, title: string, { criteria, due, assignee = 'No one', goal, priority, label }: Ticket = {}) {
  if (due) await awayFromMidnight();
  await startTicket(page);
  const form = sheet(page, 'New ticket');
  await form.getByLabel('Ticket title', { exact: true }).fill(title);
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name: assignee, exact: true }).click();
  if (criteria) {
    await form.getByRole('button', { name: 'Add success criteria' }).click();
    await form.getByLabel('Success criteria', { exact: true }).fill(criteria.join('\n'));
  }
  if (due) {
    await form.getByRole('button', { name: 'Due', exact: true }).click();
    await form.getByRole('button', { name: due, exact: true }).click();
  }
  if (goal) {
    await form.getByRole('button', { name: 'Goal', exact: true }).click();
    await page.getByRole('option', { name: goal }).click();
  }
  if (priority) {
    await form.getByRole('button', { name: 'Priority', exact: true }).click();
    await page.getByRole('menuitemradio', { name: priority }).click();
  }
  if (label) {
    await form.getByRole('button', { name: 'Labels', exact: true }).click();
    await page.getByRole('combobox', { name: 'Find or create a label' }).fill(label);
    await page.keyboard.press('Enter');
    await page.keyboard.press('Escape');
  }
  await form.getByRole('button', { name: 'Add to Todo', exact: true }).click();
  await expect(form).toBeHidden();
}

const userPassword = 'another-long-password';

export async function invite(page: Page, browser: Browser, name: string) {
  await page.goto(`${new URL(page.url()).origin}/ui#users`);
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  const card = page.getByRole('region', { name: 'People', exact: true });
  await card.getByLabel('Their name (optional)', { exact: true }).fill(name);
  await card.getByRole('button', { name: 'Create invite link', exact: true }).click();
  const link = await page.getByRole('region', { name: /^Invite link/ }).locator('code').innerText();
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  return { page: await context.newPage(), invite: link, login: { username: name.toLowerCase(), password: userPassword } };
}

export async function join({ page, invite: link, login }: User) {
  await page.goto(link);
  await page.getByLabel('Username', { exact: true }).fill(login.username);
  await page.getByLabel('Password', { exact: true }).fill(login.password);
  await page.getByRole('button', { name: 'Join', exact: true }).click();
}

// choose picks from a list that opens under its field.
export async function choose(page: Page, field: Locator, option: string | RegExp) {
  await field.click();
  await page.getByRole('option', { name: option, exact: true }).click();
}

// openSettings opens one page of the settings.
export async function openSettings(page: Page, name: string) {
  await openPage(page, 'Settings');
  await page.getByRole('main').getByRole('link', { name: new RegExp(`^${name}\\b`) }).click();
  await expect(page.getByRole('heading', { name, exact: true }).first()).toBeVisible();
}
