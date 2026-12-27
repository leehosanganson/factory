import AxeBuilder from '@axe-core/playwright';
import { claude, codex, mockAgents, openAgent } from './agents-mock.js';
import { expect, test } from './fixture.js';

const names = ['Priya Nair', 'Riley Chen', 'Ana Silva', 'Tom Becker'];
const people = names.map((name, i) => ({ id: 'person-' + i, name }));
const teammates = people.slice(1).map(({ id, name }, i) => ({
  principal_id: id, name, username: 'login-' + i, enabled: true, two_step: i === 0, sign_in_providers: ['github'],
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
      await expect(list.getByText('login-0', { exact: true })).toBeVisible();
      await expect(list.getByText('Two-step sign-in on')).toHaveCount(1);
      await expect(list.getByRole('button')).toHaveCount(3);
      if (width === 390) expect((await invite.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    } else {
      await expect(directory.locator('.teammates-settings')).not.toContainText(/login-|GitHub|Two-step|Admin|Member/);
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
  await expect(page.getByRole('button', { name: 'Add person' })).toBeVisible();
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
