import { createHmac } from 'node:crypto';
import { expect, type APIRequestContext, type Page } from '@playwright/test';
import { owner } from './factory.js';
import { board, Given, invite, join, openMenu, openPage, openProject, review, sheet, signIn, signOut, Then, When } from './shared.js';

Given('{string} is on the team', async ({ page, users, browser }, name: string) => {
  const back = page.url();
  const user = await invite(page, browser, name);
  users.set(name, user);
  await join(user);
  await expect(board(user.page)).toBeVisible();
  await page.goto(back);
  await page.reload();
});
When('I add {string} with the email {string}', async ({ page, users, factory, browser }, name: string, email: string) => {
  await page.goto(factory.url + '/ui#users');
  await page.getByRole('button', { name: 'Add person' }).click();
  const dialog = sheet(page, 'Add person');
  await dialog.getByLabel('Name', { exact: true }).fill(name);
  await dialog.getByLabel('Email', { exact: true }).fill(email);
  await dialog.getByRole('button', { name: 'Add person' }).click();
  const password = await page.locator('.teammates-password code').innerText();
  await page.getByRole('button', { name: 'Done, I have passed it on' }).click();
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  users.set(name, { page: await context.newPage(), invite: '', login: { username: email, password } });
});
When('I invite {string}', async ({ page, users, browser }, name: string) => { users.set(name, await invite(page, browser, name)); });
When('{string} opens the link and chooses a password', ({ users }, name: string) => join(users.get(name)!));
Then('{string} sees the Board', ({ users }, name: string) => expect(board(users.get(name)!.page)).toBeVisible());
Then('{string} can open the project {string}', ({ users }, name: string, project: string) => openProject(users.get(name)!.page, project));

When("{string} finds {string} on everyone's Board", async ({ users }, name: string, title: string) => {
  const { page } = users.get(name)!;
  await page.getByRole('button', { name: 'Everyone', exact: true }).click();
  await expect(page.locator('[data-thread-id]').filter({ hasText: title })).toBeVisible();
});
When('{string} loses project access while the ticket list is unavailable', async ({ users }, name: string) => {
  const { page } = users.get(name)!;
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ status: 503, json: {} }));
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), repositories: [], folder_projects: [] } });
  });
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(page.locator('.board-error')).toBeVisible();
});
Then('{string} no longer sees {string} on the Board', async ({ users }, name: string, title: string) => {
  const { page } = users.get(name)!;
  await expect(board(page)).toBeVisible();
  await expect(page.locator('[data-thread-id]').filter({ hasText: title })).toHaveCount(0);
});

const refused = 'Username or password was not accepted.';

When('I remove {string} from the team', async ({ page, factory }, name: string) => {
  await page.goto(`${factory.url}/ui#users`);
  await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click();
  await page.getByRole('button', { name: `Remove ${name}`, exact: true }).click();
  await page.getByRole('group', { name: `Remove ${name}`, exact: true }).getByRole('button', { name: `Remove ${name}`, exact: true }).click();
  await expect(page.getByRole('list', { name: 'People', exact: true }).getByRole('listitem').filter({ hasText: name })).toContainText('Removed');
});
Then('{string} cannot sign in any more', async ({ users, factory }, name: string) => {
  const { page, login } = users.get(name)!;
  await page.goto(factory.url);
  await signIn(page, login);
  await expect(page.getByText(refused, { exact: true })).toBeVisible();
});

When('I name the agent {string}', async ({ page, factory }, name: string) => {
  const back = page.url();
  await page.goto(`${factory.url}/ui#users`);
  await page.getByRole('list', { name: 'Agents', exact: true }).getByRole('link', { name: /^Claude Code/ }).click();
  await page.getByRole('button', { name: 'Edit agent', exact: true }).click();
  await sheet(page, 'Edit agent').getByLabel('Name', { exact: true }).fill(name);
  await sheet(page, 'Edit agent').getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  await page.goto(back);
});

When('I let everyone in the {string} group join through the team service', async ({ page }, group: string) => {
  await page.getByRole('button', { name: 'Team settings', exact: true }).click();
  const services = page.getByRole('region', { name: 'Sign-in services' });
  await expect(services).toContainText('Connected');
  await services.getByLabel('Who may join').click();
  await page.getByRole('option', { name: 'Everyone the service lets in' }).click();
  await services.getByLabel('Group (optional)').fill(group);
  await services.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(services.getByRole('button', { name: 'Saved' })).toBeVisible();
});

When('I sign out', ({ page }) => signOut(page));
When('I sign in with my password', ({ page }) => signIn(page, owner));
When('I sign in with the password {string}', ({ page }, password: string) => signIn(page, { ...owner, password }));
Then('I am in again', ({ page }) => expect(page.getByRole('button', { name: 'Your account', exact: true })).toBeVisible());
Then('I cannot sign in with my old password', async ({ page }) => {
  await signIn(page, owner);
  await expect(page.getByText(refused, { exact: true })).toBeVisible();
});

async function openAccount(page: Page) {
  await openMenu(page);
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('link', { name: 'Account settings', exact: true }).click();
}

When('I change my password to {string}', async ({ page }, password: string) => {
  await openAccount(page);
  await page.getByRole('button', { name: 'Change password', exact: true }).click();
  await page.getByLabel('Current password', { exact: true }).fill(owner.password);
  await page.getByLabel('New password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
  await expect(page.getByLabel('New password', { exact: true })).toBeHidden();
});

// phoneCode is what an authenticator app shows for this key: a new six-digit code every 30 seconds (RFC 6238).
function phoneCode(key: string, later = 0) {
  const bits = [...key.replace(/\s/g, '')].map((letter) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(letter).toString(2).padStart(5, '0')).join('');
  const secret = Buffer.from(bits.match(/.{8}/g)!.map((byte) => parseInt(byte, 2)));
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000) + later));
  const mac = createHmac('sha1', secret).update(step).digest();
  return String((mac.readUInt32BE(mac[19] & 15) & 0x7fffffff) % 1e6).padStart(6, '0');
}

async function turnOnTwoStep(page: Page, password: string, phone: { key: string; codes: string[] }) {
  await openAccount(page);
  await page.getByRole('button', { name: 'Turn on two-step sign-in', exact: true }).click();
  await page.getByText('Type a key instead', { exact: true }).click();
  phone.key = await page.getByRole('main').locator('code').first().innerText();
  await page.getByRole('textbox', { name: 'Password', exact: true }).fill(password);
  await page.getByLabel('6-digit code the app shows').fill(phoneCode(phone.key));
  await page.getByRole('button', { name: 'Turn on', exact: true }).click();
  const done = page.getByRole('button', { name: 'Done, I have saved them', exact: true });
  await expect(done).toBeVisible();
  phone.codes = await page.getByRole('main').locator('code').allInnerTexts();
  await done.click();
}
When('I turn on two-step sign-in', ({ page, phone }) => turnOnTwoStep(page, owner.password, phone));
Then('Factory asks for a code', ({ page }) => expect(page.getByRole('heading', { name: 'Enter your code' })).toBeVisible());
When('I enter the code from my phone', async ({ page, phone }) => {
  // Each code works once. The next one is accepted a little early, so the journey does not wait half a minute for it.
  await page.getByRole('textbox', { name: /code/i }).fill(phoneCode(phone.key, 1));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
});

const people = (page: Page) => page.getByRole('list', { name: 'People', exact: true }).getByRole('listitem');
async function forUser(page: Page, name: string, action: string) {
  await page.goto(`${new URL(page.url()).origin}/ui#users`);
  await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click();
  await page.getByRole('button', { name: action, exact: true }).click();
}

Given('{string} asks for a code from the phone at every sign-in', async ({ users, phone }, name: string) => {
  const { page, login } = users.get(name)!;
  await turnOnTwoStep(page, login.password, phone);
});
When('I reset the two-step sign-in of {string}', async ({ page }, name: string) => {
  await forUser(page, name, 'Reset two-step sign-in');
  await page.getByRole('group', { name: `Reset two-step sign-in for ${name}` }).getByRole('button', { name: 'Reset two-step sign-in', exact: true }).click();
  await expect(page.getByText(`Two-step sign-in is off for ${name}.`)).toBeVisible();
});
When('I reset the password of {string}', async ({ page, users }, name: string) => {
  await forUser(page, name, 'Reset password');
  const panel = page.getByRole('region', { name: `New starting password for ${name}` });
  users.get(name)!.login.password = await panel.locator('code').last().innerText();
  await panel.getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();
});
When('{string} signs in with the starting password and chooses a new one', async ({ users, factory }, name: string) => {
  const { page, login } = users.get(name)!;
  // A page that was signed out reloads by itself. Opening Factory at that moment would collide with it.
  if (page.url().startsWith(factory.url)) await expect(page.getByLabel('Email or username', { exact: true })).toBeVisible({ timeout: 15000 });
  await page.goto(factory.url);
  await signIn(page, login);
  await expect(page.getByRole('heading', { name: 'Choose your password', exact: true })).toBeVisible();
  await page.getByLabel('New password', { exact: true }).fill('a-third-long-password');
  await page.getByRole('button', { name: 'Save password', exact: true }).click();
});

When('I name the team {string} and let members invite people', async ({ page, factory }, team: string) => {
  await page.goto(`${factory.url}/ui#users`);
  await page.getByText('Team settings', { exact: true }).click();
  await page.getByLabel('Team name (optional)', { exact: true }).fill(team);
  await page.getByRole('button', { name: 'Save team name', exact: true }).click();
  await expect(page.getByText('Team name saved.')).toBeVisible();
  const allow = page.getByRole('switch', { name: 'Members can invite people', exact: true });
  await allow.click();
  await expect(allow).toBeChecked();
});
When('{string} invites {string}', async ({ users, browser }, name: string, friend: string) => {
  const { page } = users.get(name)!;
  await page.reload();
  users.set(friend, await invite(page, browser, friend));
});
Then('{string} is invited to {string}', async ({ users }, name: string, team: string) => {
  const { page, invite: link } = users.get(name)!;
  await page.goto(link);
  await expect(page.getByRole('heading', { name: new RegExp(`invited.* to ${team}$`) })).toBeVisible();
});
Then('I see that {string} invited {string}', async ({ page }, name: string, friend: string) => {
  await page.reload();
  await expect(people(page).filter({ hasText: friend })).toContainText(`Invited by ${name}`);
});

When('I open the page of the agent {string}', async ({ page, factory }, name: string) => {
  await page.goto(`${factory.url}/ui#users`);
  await page.getByRole('list', { name: 'Agents', exact: true }).getByRole('link', { name: new RegExp(`^${name}`) }).click();
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
});
When('I follow the mention of {string}', ({ page }, name: string) => review(page).getByRole('link', { name: 'Person @' + name, exact: true }).click());
Then('I see {string} next for {string}', async ({ page }, title: string, name: string) => {
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Up next' }).getByRole('link').filter({ hasText: title })).toBeVisible();
});
Then('the agent is working on {string}', async ({ page }, title: string) => {
  await expect(page.getByRole('main').getByText('Working', { exact: true }).first()).toBeVisible();
  await expect(page.getByRole('region', { name: 'Working on', exact: true }).getByRole('link', { name: new RegExp(title) })).toBeVisible();
});
When('I open the ticket {string} from there', ({ page }, title: string) => page.getByRole('region', { name: 'Working on', exact: true }).getByRole('link', { name: new RegExp(title) }).click());

// My own agent is a program outside Factory. It writes tickets through the address and the key that the page shows.
const own = (page: Page) => page.getByRole('main');
let access = { address: '', key: '' };
const mcp = (request: APIRequestContext, method: string, params: object) => request.post(access.address, {
  headers: { Authorization: access.key, Accept: 'application/json, text/event-stream', 'MCP-Protocol-Version': '2025-11-25' },
  data: { jsonrpc: '2.0', id: 1, method, params },
});
const callTool = (request: APIRequestContext, name: string, input: object) => mcp(request, 'tools/call', { name, arguments: input });
const writeTicket = (request: APIRequestContext, folder: string, text: string) => callTool(request, 'create_ticket', { folder, text });
const askFactory = async (request: APIRequestContext, name: string, input: object): Promise<{ isError?: boolean; content: { text: string }[] }> => (await (await callTool(request, name, input)).json()).result;
const mainFolder = async (request: APIRequestContext, project: string): Promise<string> =>
  JSON.parse((await askFactory(request, 'list_projects', {})).content[0].text).projects.find(({ name }: { name: string }) => name === project).main_folder;

async function prepareOwn(page: Page, url: string, name: string, choices: [field: string, option: string][]) {
  await page.goto(`${url}/ui#users`);
  await own(page).getByRole('button', { name: 'Add agent' }).click();
  await own(page).getByRole('button', { name: 'I run it' }).click();
  await own(page).getByLabel("Name", { exact: true }).fill(name);
  for (const [field, option] of choices) {
    await own(page).getByRole('button', { name: field, exact: true }).click();
    await page.getByRole('option', { name: option, exact: true }).click();
  }
}

Given('I set up my own agent {string} for one project', async ({ page, factory }, name: string) => {
  await prepareOwn(page, factory.url, name, [['Projects', 'One project']]);
  // Let Factory issue the real key, but never show it in the journey film.
  await page.route('**/ui/api/v1/account/agents', async route => {
    if (route.request().method() !== 'POST') return route.continue();
    const response = await route.fetch();
    const reply = await response.json();
    access = { address: `${factory.url}/ui/api/mcp`, key: `Bearer ${reply.key}` };
    await route.fulfill({ response, json: { ...reply, key: 'EXAMPLE_ONLY' } });
  });
});
When('I choose {string} for my agent', async ({ page }, choice: string) => {
  await page.getByRole('option', { name: choice, exact: true }).click();
});
Then('I copy the project instructions', async ({ page }) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.getByRole('button', { name: 'Copy project instructions' }).click();
  await expect(page.getByRole('button', { name: 'Copied project instructions' })).toBeVisible();
});
Then('my agent has only the project memory tools', async ({ request }) => {
  const { result } = await (await mcp(request, 'tools/list', {})).json();
  expect(result.tools.map(({ name }: { name: string }) => name).sort()).toEqual(['project_memory', 'read_memory', 'remember', 'search_memory']);
});

async function connectOwn(page: Page, url: string, name: string, choices: [field: string, option: string][]) {
  await prepareOwn(page, url, name, choices);
  await own(page).getByRole('button', { name: 'Get command', exact: true }).click();
  const command = await own(page).getByRole('group', { name: 'connect command' }).textContent();
  const [, address, key] = /(http\S+) --header "Authorization: (Bearer \S+)"/.exec(command!)!;
  access = { address, key };
}
When('I connect my own agent {string}', ({ page, factory }, name: string) => connectOwn(page, factory.url, name, [['Access', 'Read and write']]));
When('I connect my own agent {string}, which may only read {string}', ({ page, factory }, name: string, project: string) =>
  connectOwn(page, factory.url, name, [['Access', 'Read only'], ['Projects', 'One project'], ['Project', project]]));
Then('my agent sees only the project {string}', async ({ request }, project: string) => {
  const answer = await askFactory(request, 'list_projects', {});
  expect(answer.isError).toBeFalsy();
  expect(JSON.parse(answer.content[0].text).projects.map(({ name }: { name: string }) => name)).toEqual([project]);
});
Then('my agent cannot write a ticket in {string}', async ({ request }, project: string) => {
  const answer = await askFactory(request, 'create_ticket', { folder: await mainFolder(request, project), text: 'Not allowed' });
  expect(answer.isError).toBe(true);
  expect(answer.content[0].text).toMatch(/may only (read|use project memory)/);
});
Then('my agent cannot clear the step on {string}', async ({ page, request }, title: string) => {
  const card = page.getByRole('article').filter({ hasText: title });
  await expect(card).toContainText('Claude Code is building');
  const id = await card.locator('[data-thread-id]').getAttribute('data-thread-id');
  const answer = await askFactory(request, 'update_ticket', { id, agent: '' });
  expect(answer.isError).toBe(true);
  expect(answer.content[0].text).toContain('Only a person can change ticket steps.');
});
Then('my agent cannot clear the reviewer on {string}', async ({ page, request }, title: string) => {
  const card = page.getByRole('article').filter({ hasText: title });
  const id = await card.locator('[data-thread-id]').getAttribute('data-thread-id');
  const answer = await askFactory(request, 'update_ticket', { id, assignee: '' });
  expect(answer.isError).toBe(true);
  expect(answer.content[0].text).toContain('This ticket changed. Read it again.');
});
When('my agent writes the ticket {string} in {string}', async ({ request }, title: string, project: string) => {
  const answer = await writeTicket(request, await mainFolder(request, project), title);
  expect(await answer.text()).not.toContain('"isError":true');
});
Then('{string} is connected', ({ page }, name: string) => expect(own(page).getByRole('heading', { name: `${name} is connected`, exact: true })).toBeVisible());
When('I disconnect my agent {string}', async ({ page, factory }, name: string) => {
  await page.goto(`${factory.url}/ui#users`);
  await own(page).getByRole('button', { name: `Disconnect ${name}`, exact: true }).click();
  await own(page).getByRole('group', { name: `Disconnect ${name}` }).getByRole('button', { name: 'Disconnect', exact: true }).click();
  await expect(own(page).getByText(name, { exact: true })).toHaveCount(0);
});
Then('my agent cannot write tickets any more', async ({ request }) => expect((await writeTicket(request, 'garden', 'One more')).status()).toBe(401));

When('I enter one of my recovery codes', async ({ page, phone }) => {
  await page.getByRole('button', { name: 'Use a recovery code', exact: true }).click();
  await page.getByLabel('Recovery code', { exact: true }).fill(phone.codes[0]);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
});
When('I change my name to {string}', async ({ page }, name: string) => {
  await openAccount(page);
  await page.getByLabel('Your name', { exact: true }).fill(name);
  await page.getByRole('button', { name: 'Save name', exact: true }).click();
  await expect(page.getByText('Name saved.')).toBeVisible();
});
Then('{string} sees {string} in the team', async ({ users, factory }, name: string, other: string) => {
  const { page } = users.get(name)!;
  await page.goto(`${factory.url}/ui#users`);
  await expect(people(page).filter({ hasText: other })).toBeVisible();
});
Then('the ticket {string} on the Board is from {string}', async ({ page }, title: string, name: string) => {
  await openPage(page, 'Board');
  await page.getByRole('button', { name: title, exact: true }).click();
  await expect(review(page).getByText(`${name}, for Admin`).first()).toBeVisible();
});

When('I give it the responsibility {string} and instructions {string}', async ({ page }, role: string, instructions: string) => {
  await page.getByRole('button', { name: 'Edit agent' }).click();
  const edit = sheet(page, 'Edit agent');
  await edit.getByLabel('Responsibility').fill(role);
  await edit.getByLabel('How to work').fill(instructions);
  await edit.getByRole('button', { name: 'Save' }).click();
  await expect(edit).toBeHidden();
});
Then('{string} can read {string} and {string} on the agent', async ({ users, page }, name: string, role: string, instructions: string) => {
  const member = users.get(name)!.page;
  await member.goto(page.url());
  await expect(member.getByText(role, { exact: true })).toBeVisible();
  await expect(member.getByText(instructions, { exact: true })).toBeVisible();
  await expect(member.getByRole('button', { name: 'Edit agent' })).toHaveCount(0);
});
async function changeCompute(page: Page, action: 'Pause' | 'Resume') {
  const back = page.url();
  await page.goto(new URL('/ui#settings/compute', back).href);
  await page.getByRole('list', { name: 'Compute' }).getByRole('link').click();
  await page.getByRole('button', { name: action, exact: true }).click();
  await expect(page.getByRole('button', { name: action === 'Pause' ? 'Resume' : 'Pause', exact: true })).toBeVisible();
  await page.goto(back);
}
When('I pause the compute', ({ page }) => changeCompute(page, 'Pause'));
Then('the ticket waits because the compute is paused', ({ page }) => expect(review(page).getByText(/is paused/)).toBeVisible());
When('I resume the compute', ({ page }) => changeCompute(page, 'Resume'));
