import AxeBuilder from '@axe-core/playwright';
import { claude, codex, mockAgents, openAgent } from './agents-mock.js';
import { expect, test } from './fixture.js';

const names = ['Priya Nair', 'Riley Chen', 'Ana Silva', 'Tom Becker'];
const people = names.map((name, i) => ({ id: 'person-' + i, name }));
const teammates = people.slice(1).map(({ id, name }, i) => ({
  principal_id: id, name, username: 'login-' + i, email: i ? '' : 'riley@example.com', enabled: true, removed: false, has_password: i !== 1, must_change_password: false, two_step: i === 0, sign_in_providers: ['github'],
}));

for (const width of [1280, 390]) for (const role of ['operator', 'submitter'] as const) {
  test(`${role} sees people and agents at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    await mockAgents(page, [claude(), codex()], { accountName: names[role === 'operator' ? 0 : 1] });
    await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people } }));
    const reads: string[] = [];
    await page.route('**/ui/api/v1/{teammates,invites}', route => {
      reads.push(route.request().url());
      return route.fulfill({ json: route.request().url().endsWith('/invites') ? { invites: [] } : { teammates } });
    });
    await openAgent(page, '#users', info, role);
    const directory = page.locator('[data-page="users"]');
    const list = directory.getByRole('list', { name: 'People', exact: true });
    const agents = directory.getByRole('list', { name: 'Agents', exact: true });
    await expect(directory.getByRole('heading', { level: 1 })).toHaveText('Users');
    await expect(list.locator('strong')).toHaveText(names);
    await expect(agents.locator('strong')).toHaveText(['Claude Code', 'Codex']);
    await expect(list.locator('[data-kind=person]')).toHaveCount(names.length);
    await expect(agents.locator('[data-kind=agent]')).toHaveCount(2);
    const invite = directory.getByRole('button', { name: 'Invite', exact: true });
    if (role === 'operator') {
      await expect(invite).toBeVisible();
      await expect(list.getByText('riley@example.com', { exact: true })).toBeVisible();
      await expect(list.getByText('Two-step sign-in on')).toHaveCount(1);
      await expect(list.getByRole('button')).toHaveCount(3);
      if (width === 390) expect((await invite.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    } else {
      await expect(directory.locator('.teammates-settings')).not.toContainText(/@example|login-|GitHub|Two-step|Admin|Member/);
      await expect(directory.locator('.teammates-settings :is(button, input, a:not([href^="#users/"]), summary)')).toHaveCount(0);
      await expect(list.getByRole('link')).toHaveText(names);
      await expect(invite).toHaveCount(0);
      expect(reads).toEqual([]);
    }
    const rows = await directory.locator('.teammates-list > li, .agents-list > li').evaluateAll(items => items.map(item => {
      const mark = item.querySelector('[data-face]')!.getBoundingClientRect();
      return [mark.x, mark.width, item.getBoundingClientRect().height];
    }));
    expect(rows).toEqual(Array(6).fill(rows[0]));
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
    }
  });
}

test('the admin can add with a starting password when invite links are unavailable', async ({ page }, info) => {
  await mockAgents(page, [claude()], { accountName: names[0] });
  await page.route('**/ui/api/v1/teammates', route => route.fulfill({ json: { teammates: [] } }));
  await page.route('**/ui/api/v1/invites', route => route.fulfill({ status: 404 }));
  await openAgent(page, '#users', info);
  await page.getByRole('button', { name: 'Add person' }).click();
  await expect(page.getByLabel('Name', { exact: true })).toBeFocused();
  await expect(page.getByRole('dialog').getByRole('button', { name: 'Add person' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create invite link' })).toHaveCount(0);
});

for (const old of ['#teammates', '#settings/teammates', '#teammates/people']) test(`the old address ${old} opens Users`, async ({ page }, info) => {
  await mockAgents(page, [claude()], { signInOff: true });
  await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people } }));
  await openAgent(page, old, info);
  // Once from an open page and once as the first address of a new visit.
  for (const visit of [() => page.evaluate(hash => { location.hash = '#goals'; location.hash = hash; }, old), async () => { await page.evaluate(hash => { history.replaceState(null, '', hash); }, old); await page.reload(); }]) {
    await visit();
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Users');
    await expect(page.getByRole('list', { name: 'People' }).locator('strong')).toHaveText(names);
    await expect(page).toHaveURL(/\/ui\/?#users$/);
  }
});

for (const signInOff of [true, false]) test(signInOff ? 'sign-in off skips account reads' : 'no accounts falls back to assignee names', async ({ page }, info) => {
  await mockAgents(page, [claude()], { signInOff });
  await page.route('**/ui/api/v1/people', route => route.fulfill({ json: { people: signInOff ? [] : people } }));
  let reads = 0;
  await page.route('**/ui/api/v1/teammates', route => { reads++; return route.fulfill({ status: 404 }); });
  await openAgent(page, '#settings/users', info);
  for (const hash of ['#settings/users', '#agents']) {
    await page.evaluate(value => { location.hash = value; }, hash);
    await expect(page.locator('h1')).toHaveText('Users');
    await expect(page.locator('.agents-list strong')).toHaveText('Claude Code');
    if (signInOff) await expect(page.getByText('Sign-in is off.')).toBeVisible();
    else await expect(page.locator('.teammates-list strong')).toHaveText(names);
    await expect(page.locator('.teammates-page .list-error')).toHaveCount(0);
  }
  expect(reads).toBe(signInOff ? 0 : 1);
});

for (const colorScheme of ['light', 'dark'] as const) test(`the admin can read every button beside people and invites in ${colorScheme}`, async ({ page }, info) => {
  await page.emulateMedia({ colorScheme });
  await mockAgents(page, [claude()], { accountName: names[0] });
  await page.route('**/ui/api/v1/{teammates,invites}', route => route.fulfill({ json: route.request().url().endsWith('/invites')
    ? { invites: [{ id: 'open', name: 'Sam Ortiz', expires_at: new Date(Date.now() + 86400000).toISOString() }] } : { teammates } }));
  await openAgent(page, '#users', info);
  await expect(page.getByRole('button', { name: 'Revoke invite for Sam Ortiz' })).toBeVisible();
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await page.getByRole('list', { name: 'People', exact: true }).getByRole('button').first().click();
  await expect(page.getByRole('button', { name: 'Remove Riley Chen' })).toBeVisible();
  if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/menu-${colorScheme}.png` });
  expect((await new AxeBuilder({ page }).include('[data-page="users"]').withRules(['color-contrast']).analyze()).violations.flatMap(item => item.nodes.map(node => node.html))).toEqual([]);
});

test.describe('while waiting for the server', () => {
  test.beforeEach(async ({ page }, info) => {
    await mockAgents(page, [claude()], { accountName: names[0] });
    await page.route('**/ui/api/v1/teammates', route => route.fulfill({ json: { teammates } }));
    await page.route('**/ui/api/v1/invites', route => route.fulfill({ json: { invites: [] } }));
    await openAgent(page, '#users', info);
    await expect(page.getByRole('button', { name: 'Actions for Riley Chen' })).toBeVisible();
  });

  for (const removed of [false, true]) test(removed ? 'removed people lose their actions before refresh' : 'off accounts offer Turn on before refresh', async ({ page }) => {
    const actions = page.getByRole('button', { name: 'Actions for Riley Chen' });
    await actions.click();
    let refresh!: () => void;
    const waiting = new Promise<void>(resolve => { refresh = resolve; });
    await page.route('**/ui/api/v1/teammates', async route => {
      await waiting;
      await route.fulfill({ json: { teammates: teammates.slice(1) } });
    });
    await page.route('**/ui/api/v1/teammates/*', route => route.fulfill({ json: { teammate: { ...teammates[0], enabled: false, removed } } }));
    const change = page.getByRole('button', { name: removed ? 'Remove Riley Chen' : 'Turn off', exact: true });
    await change.click();
    await change.click();
    await expect(page.getByRole('dialog')).toBeHidden();
    if (removed) await expect(actions).toHaveCount(0);
    else {
      await actions.click();
      await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible();
      await expect(page.getByRole('button', { name: /Reset password|Turn off/ })).toHaveCount(0);
    }
    refresh();
    await expect(page.getByRole('dialog')).toBeHidden();
    await expect(actions).toHaveCount(0);
  });

  test('Turn off never turns a person back on', async ({ page }) => {
    const actions = page.getByRole('button', { name: 'Actions for Riley Chen' });
    let refresh!: () => void;
    const waiting = new Promise<void>(resolve => { refresh = resolve; });
    await page.route('**/ui/api/v1/teammates', async route => {
      await waiting;
      await route.fulfill({ json: { teammates: [{ ...teammates[0], enabled: false, has_password: false }, ...teammates.slice(1)] } });
    });
    await page.route('**/ui/api/v1/teammates/*', route => route.fulfill({ json: { teammate: teammates[0] } }));
    await actions.click();
    await page.getByRole('textbox', { name: 'Email' }).fill('new@example.com');
    await page.getByRole('button', { name: 'Save email' }).click();
    await expect(page.getByRole('dialog')).toBeHidden();
    await actions.click();
    const turnOff = page.getByRole('button', { name: 'Turn off', exact: true });
    await turnOff.click();
    // Another admin turned the account off while the question is open.
    const refreshed = page.waitForResponse('**/ui/api/v1/teammates');
    refresh();
    await refreshed;
    await expect(page.locator('.person-heading')).not.toContainText('Password');
    const request = page.waitForRequest('**/ui/api/v1/teammates/enabled');
    await turnOff.click();
    expect((await request).postDataJSON()).toMatchObject({ enabled: false });
  });

  test('a closed invite link stays hidden', async ({ page }) => {
    await page.route('**/ui/api/v1/invites', route => route.fulfill({ json: { invite: { name: '', expires_at: new Date().toISOString() }, token: 'example' } }), { times: 1 });
    const invite = page.getByRole('button', { name: 'Invite', exact: true });
    await invite.click();
    await page.getByRole('button', { name: 'Create invite link' }).click();
    const link = page.getByText(/ui\/invite#example/);
    await expect(link).toBeVisible();
    await page.getByRole('button', { name: 'Close', exact: true }).click();
    await invite.click();
    await expect(link).toHaveCount(0);
  });

  test('testing a service and a failed save keep the join rule and group', async ({ page }) => {
    const settings = {
      services: [{ id: 'google', name: 'Google', on: false }, { id: 'github', name: 'GitHub', on: true }, { id: 'oidc', name: 'Authentik', on: true }],
      oidc: { issuer: 'https://id.example.com/factory/', client_id: 'factory-web', state: 'unreachable' },
      join: 'invited', group: '', revision: 'first',
    };
    let attempts = 0;
    await page.route('**/ui/api/v1/teammates/sign-in', route => {
      if (route.request().method() === 'GET') return route.fulfill({ json: settings });
      expect(route.request().method()).toBe('PUT');
      expect(route.request().postDataJSON()).toEqual({ join: attempts < 2 ? 'everyone' : 'invited', group: 'Design', revision: settings.revision });
      if (!attempts++) return route.fulfill({ status: 503, json: { error: { message: 'Could not save.' } } });
      if (attempts === 2) {
        settings.group = 'Finance';
        settings.revision = 'second';
        return route.fulfill({ status: 409, json: { error: { code: 'policy_changed' } } });
      }
      return route.fulfill({ json: { ...settings, ...route.request().postDataJSON() } });
    });
    await page.route('**/ui/api/v1/teammates/sign-in/test', route => {
      expect(route.request().method()).toBe('POST');
      return route.fulfill({ json: { ...settings, oidc: { ...settings.oidc, state: 'invalid' } } });
    });
    await page.getByRole('button', { name: 'Team settings' }).click();
    const region = page.getByRole('region', { name: 'Sign-in services' });
    for (const words of ['Google · Off', 'GitHub · On', 'Authentik', 'Cannot be reached', settings.oidc.issuer, settings.oidc.client_id]) await expect(region).toContainText(words);
    const join = region.getByLabel('Who may join');
    await join.press('Enter');
    await page.getByRole('option', { name: 'Everyone the service lets in' }).click();
    const group = region.getByLabel('Group (optional)');
    await group.fill('Design');
    await region.getByRole('button', { name: 'Test again' }).click();
    await expect(region).toContainText('Wrong settings');
    const save = region.getByRole('button', { name: 'Save', exact: true });
    await save.click();
    await expect(region).toContainText('Could not save.');
    await expect(group).toHaveValue('Design');
    await expect(join).toContainText('Everyone the service lets in');
    await save.click();
    await expect(region).toContainText('Someone else changed these settings.');
    const reopen = async () => {
      await page.getByRole('button', { name: 'Close team settings' }).click();
      await page.getByRole('button', { name: 'Team settings', exact: true }).click();
    };
    await reopen();
    await expect(group).toHaveValue('Design');
    await expect(join).toContainText('Everyone the service lets in');
    await region.getByRole('button', { name: 'Load current settings' }).click();
    await expect(group).toHaveValue('Finance');
    settings.group = 'Support';
    await reopen();
    await expect(group).toHaveValue('Support');
    await group.fill('Design');
    await save.click();
    await expect(region.getByRole('button', { name: 'Saved' })).toBeDisabled();
  });

  for (const setting of ['team-name', 'member-invites']) test(`a late ${setting} save error stays visible`, async ({ page }) => {
    let finish!: () => void;
    const saving = new Promise<void>(resolve => { finish = resolve; });
    const path = '**/ui/api/v1/teammates/' + setting;
    await page.route(path, async route => {
      await saving;
      await route.fulfill({ status: 503, json: { error: { message: 'Could not save team settings.' } } });
    });
    await page.getByRole('button', { name: 'Team settings' }).click();
    const request = page.waitForRequest(path);
    if (setting === 'team-name') {
      await page.getByLabel('Team name (optional)').fill('Harbour Lab');
      await page.getByRole('button', { name: 'Save team name' }).click();
    } else await page.getByRole('switch', { name: 'Members can invite people' }).click();
    await request;
    await page.getByRole('button', { name: 'Close team settings' }).click();
    finish();
    await expect(page.getByText('Could not save team settings.', { exact: true }).filter({ visible: true })).toHaveCount(1);
  });
});

for (const [width, height] of [[390, 844], [768, 1024], [1024, 768], [1440, 900]]) {
  test(`manage sign-in email and access at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height });
    await page.emulateMedia({ colorScheme: width === 768 || width === 390 ? 'dark' : 'light' });
    await mockAgents(page, [claude()], { accountName: names[0] });
    const team = teammates.map(user => ({ ...user }));
    const changes: unknown[] = [];
    await page.route('**/ui/api/v1/invites', route => route.fulfill({ json: { invites: [{ id: 'open', name: 'Sam Ortiz', created_by: 'owner', expires_at: new Date(Date.now() + 86400000).toISOString() }] } }));
    await page.route('**/ui/api/v1/teammates**', route => {
      const req = route.request();
      if (req.url().endsWith('/sign-in')) return route.fulfill({ json: { services: [{ id: 'oidc', name: 'Team', on: false }], oidc: { state: 'off' }, join: 'invited', group: '' } });
      if (req.method() === 'GET') return route.fulfill({ json: { teammates: team, team_name: 'Harbour Lab', members_can_invite: false } });
      const body = req.postDataJSON();
      const action = req.url().split('/').pop();
      changes.push([action, body]);
      if (body.email === 'riley@example.com') return route.fulfill({ status: 409, json: { error: { code: 'email_taken' } } });
      if (action === 'teammates') {
        const teammate = { ...team[0], ...body, username: 'member-4', principal_id: 'tm-member-4', two_step: false, sign_in_providers: [], must_change_password: true };
        team.push(teammate);
        return route.fulfill({ status: 201, json: { teammate, starting_password: 'example-phrase-12345' } });
      }
      const teammate = team.find(user => user.username === body.username)!;
      Object.assign(teammate, action === 'remove' ? { enabled: false, removed: true, email: '' } : body);
      return route.fulfill({ json: { teammate } });
    });
    await openAgent(page, '#users', info);
    await page.evaluate(() => { document.documentElement.style.fontSize = '107%'; });
    const button = (name: string) => page.getByRole('button', { name, exact: true });
    const dialog = page.getByRole('dialog');
    const email = page.getByLabel('Email', { exact: true });
    const snapshot = async (state: string) => {
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      const small = await page.locator('.teammates-settings :is(button, input:not([type=checkbox])):visible').evaluateAll(nodes => nodes.filter(n => n.getBoundingClientRect().height < 44 || n.getBoundingClientRect().width < 44).map(n => n.outerHTML));
      expect(small).toEqual([]);
      if (process.env.SHOTS) await page.screenshot({ animations: 'disabled', path: `${process.env.SHOTS}/${state}-${width}.png` });
    };
    await expect(button('Add person')).toBeVisible();
    await expect(button('Actions for Priya Nair')).toHaveCount(0);
    await snapshot('people');
    await button('Team settings').click();
    await expect(page.getByLabel('Team name (optional)')).toHaveValue('Harbour Lab');
    await expect(page.getByRole('link', { name: 'Setup guide' })).toHaveAttribute('href', /#team-sign-in-with-authentik$/);
    await expect(page.getByLabel('Who may join')).toHaveCount(0);
    await snapshot('settings');
    await button('Close team settings').click();
    await expect(button('Team settings')).toBeFocused();
    await button('Add person').press('Enter');
    await expect(dialog.getByLabel('Name', { exact: true })).toBeFocused();
    await dialog.getByRole('button', { name: 'Add person' }).click();
    await expect(dialog.getByLabel('Name', { exact: true })).toHaveAccessibleDescription('Enter a name.');
    await expect(email).not.toHaveAttribute('aria-invalid', 'true');
    await dialog.getByLabel('Name', { exact: true }).fill('Nina Park');
    await email.fill('riley@example.com');
    await email.press('Enter');
    await expect(email).toHaveAccessibleDescription(/already/);
    await email.fill('nina@example.com');
    await snapshot('add');
    await email.press('Enter');
    await expect(page.getByText('Shown only once')).toBeVisible();
    const password = page.getByText('example-phrase-12345', { exact: true });
    await expect(password).toHaveCount(1);
    await expect(password).toBeVisible();
    await snapshot('password');
    await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', { value: undefined }));
    await page.keyboard.press('Escape');
    await page.mouse.click(2, 2);
    // The Back button of a phone can close a dialog without asking.
    await dialog.evaluate((node: HTMLDialogElement) => node.close());
    await expect(password).toBeVisible();
    await button('Copy password').click();
    await expect(dialog).toContainText('Select the password and copy it by hand.');
    await button('Done, I have passed it on').click();
    await expect(password).toHaveCount(0);
    const actions = button('Actions for Nina Park');
    await actions.click();
    await expect(email).toHaveValue('nina@example.com');
    await snapshot('actions');
    await email.clear();
    await button('Save email').click();
    await expect(page.getByText('member-4', { exact: true })).toBeVisible();
    await actions.click();
    await email.fill('park@example.com');
    await button('Save email').click();
    await expect(page.getByText('park@example.com')).toBeVisible();
    await actions.click();
    await email.fill('unsaved@example.com');
    await button('Turn off').click();
    await expect(dialog).toContainText('agent keys');
    await snapshot('turn-off');
    await button('Cancel').click();
    await expect(button('Turn off')).toBeFocused();
    await expect(email).toHaveValue('unsaved@example.com');
    await button('Turn off').click();
    await button('Turn off').click();
    await expect(page.getByText('Off', { exact: true })).toBeVisible();
    await actions.click();
    await snapshot('off');
    await button('Turn on').click();
    await expect(page.getByText('Off', { exact: true })).toHaveCount(0);
    await actions.click();
    await button('Remove Nina Park').click();
    await button('Keep user').click();
    await expect(button('Remove Nina Park')).toBeFocused();
    await button('Remove Nina Park').click();
    await snapshot('remove');
    await button('Remove Nina Park').click();
    await expect(page.getByText('Removed', { exact: true })).toBeVisible();
    await expect(actions).toHaveCount(0);
    await snapshot('removed');
    expect(changes).toEqual([
      ['teammates', { name: 'Nina Park', email: 'riley@example.com' }], ['teammates', { name: 'Nina Park', email: 'nina@example.com' }],
      ['email', { username: 'member-4', email: '' }], ['email', { username: 'member-4', email: 'park@example.com' }],
      ['enabled', { username: 'member-4', enabled: false }], ['enabled', { username: 'member-4', enabled: true }], ['remove', { username: 'member-4' }],
    ]);
  });
}
