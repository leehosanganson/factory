import { expect, test, type Page } from './fixture.js';
import { mockInvites } from './settings-mocks.js';
import { visitSettings } from './navigation.js';

const card = (page: Page) => page.getByRole('region', { name: 'People', exact: true });
const allow = (page: Page) => page.getByRole('switch', { name: 'Members can invite people', exact: true });
const own = (page: Page) => card(page).getByRole('list', { name: 'Your open invites', exact: true });
const invites = (count: number) => Array.from({ length: count }, (_, i) => ({ id: `own-${i}`, name: ['Jo Park', 'Sam Ortiz', 'Lee Wong', 'Ana Silva', 'Max Berg'][i] }));

async function openAsMember(page: Page) {
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('link', { name: 'Users', exact: true }).click();
  await page.getByRole('button', { name: 'Invite', exact: true }).click();
  await expect(card(page)).toBeVisible();
}

test('the admin allows invites from members, sees who made each one, and is told what stops before turning it off', async ({ page }) => {
  const server = await mockInvites(page, 'operator', {
    invites: [{ id: 'mine', name: 'Lee Wong', created_by: 'operator', created_by_name: 'Priya Nair' }],
    teammates: [
      { username: 'tom', name: 'Tom Becker', principal_id: 'teammate:tom', enabled: true, must_change_password: false },
      { username: 'ana', name: 'Ana Silva', principal_id: 'teammate:ana', enabled: true, must_change_password: false, invited_by: 'Tom Becker' },
    ],
  });
  await visitSettings(page, 'users');
  await page.getByText('Team settings', { exact: true }).click();
  await expect(allow(page)).not.toBeChecked();
  await expect(allow(page)).toHaveAccessibleDescription('Up to 5 open links each, up to 7 days, never admins');
  await allow(page).click();
  await expect(allow(page)).toBeChecked();
  server.invites.push(
    { id: 'one', name: 'Jo Park', created_by: 'tom', created_by_name: 'Tom Becker', from_member: true },
    { id: 'two', name: '', created_by: 'tom', created_by_name: 'Tom Becker', from_member: true },
  );
  await page.reload();
  await page.getByText('Team settings', { exact: true }).click();
  const pending = card(page).getByRole('list', { name: 'Open invites', exact: true });
  await expect(pending.locator('li').nth(0)).toContainText(/From PN\s*Priya Nair/);
  await expect(pending.locator('li').nth(1)).toContainText(/From TB\s*Tom Becker/);
  // Accounts from before this was recorded say nothing.
  await expect(card(page).locator('li', { hasText: 'Ana Silva' })).toContainText('Invited by Tom Becker');
  await expect(card(page).getByText('Invited by')).toHaveCount(1);

  const more = page.getByRole('button', { name: 'Actions for Tom Becker' });
  await more.click();
  await expect(page.getByRole('dialog', { name: 'Tom Becker' })).toBeVisible();
  await page.getByRole('button', { name: 'Remove Tom Becker', exact: true }).click();
  await expect(page.getByRole('group', { name: 'Remove Tom Becker' })).toContainText('2 open invite links they made will stop working.');
  await page.getByRole('button', { name: 'Keep user', exact: true }).click();
  await page.getByRole('button', { name: 'Close', exact: true }).click();

  const confirm = page.getByRole('group', { name: 'Turn off invites from members' });
  await allow(page).click();
  await expect(confirm).toContainText('Members have 2 open invite links. They will stop working for good.');
  await expect(confirm.getByRole('button', { name: 'Turn off', exact: true })).toBeFocused();
  await confirm.getByRole('button', { name: 'Keep on', exact: true }).click();
  await expect(allow(page)).toBeFocused();
  await expect(allow(page)).toBeChecked();
  expect(server.sent).toEqual([{ enabled: true }]);

  await allow(page).click();
  await confirm.getByRole('button', { name: 'Turn off', exact: true }).click();
  await expect(card(page).getByText("Members can't invite people now. 2 open invite links stopped working.")).toBeFocused();
  await expect(allow(page)).not.toBeChecked();
  await expect(pending.locator('li')).toHaveCount(1);
  expect(server.sent).toEqual([{ enabled: true }, { enabled: false }]);
});

test('the admin comes first in the list of Users, with nothing to do to their own row', async ({ page }) => {
  await mockInvites(page, 'operator', { accountName: 'Priya Nair', teammates: [{ username: 'ana', name: 'Ana Silva', principal_id: 'teammate:ana', enabled: true, must_change_password: false }] });
  await visitSettings(page, 'users');
  const people = card(page).getByRole('list', { name: 'People', exact: true }).getByRole('listitem');
  await expect(people).toHaveCount(2);
  await expect(people.first()).toContainText('Priya Nair');
  await expect(people.first().locator('.teammate-role')).toHaveText('Admin');
  await expect(people.first().getByRole('button')).toHaveCount(0);
  await expect(people.last().getByRole('button', { name: 'Actions for Ana Silva' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Back to Settings', exact: true })).toHaveAttribute('href', '#settings');
});

test('turning invites from members off asks nothing when no member has an open link', async ({ page }) => {
  const server = await mockInvites(page, 'operator', { on: true, invites: [{ id: 'mine', name: 'Lee Wong', created_by: 'operator', created_by_name: 'Priya Nair' }] });
  await visitSettings(page, 'users');
  await page.getByText('Team settings', { exact: true }).click();
  await allow(page).click();
  await expect(allow(page)).not.toBeChecked();
  await expect(page.getByRole('group', { name: 'Turn off invites from members' })).toHaveCount(0);
  expect(server.sent).toEqual([{ enabled: false }]);
});

test('a member the admin allows makes and revokes their own invites without seeing account controls', async ({ page }) => {
  const server = await mockInvites(page, 'submitter');
  await openAsMember(page);
  await expect(card(page).getByLabel('Team name (optional)')).toHaveCount(0);
  await expect(allow(page)).toHaveCount(0);
  await expect(card(page).getByText('Add with a starting password')).toHaveCount(0);
  await expect(card(page).getByText('No members yet')).toHaveCount(0);
  await card(page).getByLabel('Link works for', { exact: true }).click();
  await expect(page.getByRole('option')).toHaveText(['1 day', '2 days', '3 days', '7 days']);
  await page.keyboard.press('Escape');
  await card(page).getByLabel('Their name (optional)', { exact: true }).fill('Jo Park');
  await card(page).getByRole('button', { name: 'Create invite link', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Invite link for Jo Park' })).toContainText(`/ui/invite#${'a'.repeat(43)}`);
  await page.getByRole('button', { name: 'Done, I have sent it', exact: true }).click();
  await expect(card(page).getByText('a'.repeat(43))).toHaveCount(0);
  await expect(own(page).locator('li')).toHaveCount(1);
  await expect(own(page)).not.toContainText('From');
  await own(page).getByRole('button', { name: 'Revoke invite for Jo Park', exact: true }).click();
  await expect(card(page).getByText('The invite for Jo Park was revoked. Its link no longer works.')).toBeFocused();
  await expect(own(page)).toHaveCount(0);
  expect(server.sent).toEqual([{ name: 'Jo Park', expires_in_days: 7 }]);
});

test('revoking an invite takes away its link', async ({ page }) => {
  await mockInvites(page, 'submitter');
  await openAsMember(page);
  await card(page).getByLabel('Their name (optional)', { exact: true }).fill('Jo Park');
  await card(page).getByRole('button', { name: 'Create invite link', exact: true }).click();
  const link = page.getByRole('region', { name: 'Invite link for Jo Park' });
  await expect(link).toBeVisible();
  await own(page).getByRole('button', { name: 'Revoke invite for Jo Park', exact: true }).click();
  await expect(link).toHaveCount(0);
});

test('a member with five open invites is told to revoke one before making another', async ({ page }) => {
  await mockInvites(page, 'submitter', { invites: invites(5) });
  await openAsMember(page);
  await expect(card(page).getByText('You have 5 open invites, the most you can have. Revoke one to make another.')).toBeVisible();
  await expect(card(page).getByRole('button', { name: 'Create invite link' })).toHaveCount(0);
  await own(page).getByRole('button', { name: 'Revoke invite for Jo Park', exact: true }).click();
  await expect(card(page).getByRole('button', { name: 'Create invite link' })).toBeVisible();
});

test('a member is told in plain words when the admin turned invites off while the page was open', async ({ page }) => {
  const server = await mockInvites(page, 'submitter', { invites: invites(2) });
  await openAsMember(page);
  await expect(own(page).locator('li')).toHaveCount(2);
  server.on = false;
  await card(page).getByRole('button', { name: 'Create invite link', exact: true }).click();
  await expect(page.getByText('The admin turned off invites from members. Any open links you made no longer work.', { exact: true })).toBeFocused();
  await expect(page.getByRole('button', { name: 'Create invite link' })).toHaveCount(0);
});

test('a member sees no way to invite while the admin does not allow it', async ({ page }) => {
  await mockInvites(page, 'submitter', { on: false });
  await page.getByRole('button', { name: 'Your account' }).click();
  await expect(page.getByRole('link', { name: 'Account settings' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Invite a teammate' })).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#settings/users'; });
  await expect(page.getByRole('heading', { name: 'Users', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Invite', exact: true })).toHaveCount(0);
  await expect(page.getByLabel('Their name (optional)')).toHaveCount(0);
  await page.getByRole('link', { name: 'Back to the Board', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
});

test('on a phone long names stay inside the page and every control is easy to tap', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const long = 'Alexandria Montgomery-Featherstonehaugh of the Neighbourhood Garden Volunteers';
  await mockInvites(page, 'operator', {
    on: true,
    invites: [{ id: 'one', name: long, created_by: 'alex', created_by_name: long, from_member: true }],
    teammates: [{ username: 'jo', name: long, principal_id: 'teammate:jo', enabled: true, must_change_password: false, invited_by: 'n'.repeat(80) }],
  });
  await visitSettings(page, 'users');
  await page.getByText('Team settings', { exact: true }).click();
  await allow(page).click();
  await expect(page.getByRole('group', { name: 'Turn off invites from members' })).toContainText('Members have 1 open invite link. It will stop working for good.');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  for (const target of [page.locator('.member-invites label'), page.getByRole('button', { name: 'Turn off', exact: true }), page.getByRole('button', { name: 'Keep on', exact: true }), page.getByRole('button', { name: /^Revoke invite for/ })]) {
    expect((await target.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  }
});

test('a name written right to left never rearranges the words around it', async ({ page }) => {
  const name = 'שרה לוי (!';
  const sara = { username: 'sara', name, principal_id: 'teammate:sara', enabled: true, must_change_password: false, two_step: true };
  await mockInvites(page, 'operator', { invites: [{ id: 'open', name, created_by: 'operator', created_by_name: name }], teammates: [sara] });
  await page.route('**/ui/api/v1/teammates/{reset,remove,two-step/reset}', (route) => route.fulfill({ json: { teammate: sara, starting_password: 'q7Xh-29ab-Lm4c-Tt8w' } }));
  await visitSettings(page, 'users');
  const loose = () => page.locator('.teammates-settings').evaluate((root, wanted) => {
    // The small label of an icon button ends with the name, so no words follow it there.
    const found: string[] = [];
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      const parent = walker.currentNode.parentElement;
      if (walker.currentNode.textContent?.includes(wanted) && parent?.closest('p, h2, li strong, .danger') && !parent.closest('bdi')) found.push(parent.textContent ?? '');
    }
    return found;
  }, name);
  const choose = async (action: string) => {
    await page.getByRole('button', { name: `Actions for ${name}`, exact: true }).click();
    await page.getByRole('button', { name: action, exact: true }).click();
  };
  const shows = async (words: string) => {
    await expect(page.getByText(words, { exact: true })).toBeVisible();
    expect(await loose()).toEqual([]);
  };

  await choose('Reset password');
  await shows(`New starting password for ${name}`);
  await shows(`Pass this on privately. ${name} must choose a new password at first sign-in.`);
  await page.getByRole('button', { name: 'Done, I have passed it on', exact: true }).click();

  await choose('Reset two-step sign-in');
  expect(await loose()).toEqual([]);
  await page.getByRole('group', { name: `Reset two-step sign-in for ${name}` }).getByRole('button', { name: 'Reset two-step sign-in', exact: true }).click();
  await shows(`Two-step sign-in is off for ${name}. They can sign in with their password and turn it on again.`);

  await choose(`Remove ${name}`);
  expect(await loose()).toEqual([]);
  await page.getByRole('group', { name: `Remove ${name}` }).getByRole('button', { name: `Remove ${name}`, exact: true }).click();
  await shows(`${name} was removed. Their tickets keep their name.`);

  await card(page).getByRole('button', { name: /^Revoke/ }).click();
  await shows(`The invite for ${name} was revoked. Its link no longer works.`);
});
