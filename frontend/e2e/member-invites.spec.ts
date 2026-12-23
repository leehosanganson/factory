import { expect, test, type Page } from './fixture.js';
import { mockInvites } from './settings-mocks.js';
import { visitSettings } from './navigation.js';

// The admin's page is Teammates; a member gets only its invite part.
const card = (page: Page) => page.getByRole('region', { name: /^(Teammates|Invite a teammate)$/ });
const allow = (page: Page) => page.getByRole('switch', { name: 'Members can invite people', exact: true });
const own = (page: Page) => card(page).getByRole('list', { name: 'Your open invites', exact: true });
const invites = (count: number) => Array.from({ length: count }, (_, i) => ({ id: `own-${i}`, name: ['Jo Park', 'Sam Ortiz', 'Lee Wong', 'Ana Silva', 'Max Berg'][i] }));

async function openAsMember(page: Page) {
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('link', { name: 'Invite a teammate', exact: true }).click();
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
  await visitSettings(page, 'teammates');
  await expect(allow(page)).not.toBeChecked();
  await expect(allow(page)).toHaveAccessibleDescription('Up to 5 open links each, for up to 7 days. They add members, never admins.');
  await allow(page).click();
  await expect(allow(page)).toBeChecked();
  server.invites.push(
    { id: 'one', name: 'Jo Park', created_by: 'tom', created_by_name: 'Tom Becker', from_member: true },
    { id: 'two', name: '', created_by: 'tom', created_by_name: 'Tom Becker', from_member: true },
  );
  await page.reload();
  const pending = card(page).getByRole('list', { name: 'Pending invites', exact: true });
  await expect(pending.locator('li').nth(0)).toContainText('From Priya Nair');
  await expect(pending.locator('li').nth(1)).toContainText('From Tom Becker');
  // Accounts from before this was recorded say nothing.
  await expect(card(page).locator('li', { hasText: 'Ana Silva' })).toContainText('Invited by Tom Becker');
  await expect(card(page).getByText('Invited by')).toHaveCount(1);

  await page.getByRole('button', { name: 'Actions for Tom Becker' }).click();
  await page.getByRole('button', { name: 'Remove Tom Becker', exact: true }).click();
  await expect(page.getByRole('group', { name: 'Remove Tom Becker' })).toContainText('2 open invite links they made will stop working.');
  await page.getByRole('button', { name: 'Keep teammate', exact: true }).click();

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

test('turning invites from members off asks nothing when no member has an open link', async ({ page }) => {
  const server = await mockInvites(page, 'operator', { on: true, invites: [{ id: 'mine', name: 'Lee Wong', created_by: 'operator', created_by_name: 'Priya Nair' }] });
  await visitSettings(page, 'teammates');
  await allow(page).click();
  await expect(allow(page)).not.toBeChecked();
  await expect(page.getByRole('group', { name: 'Turn off invites from members' })).toHaveCount(0);
  expect(server.sent).toEqual([{ enabled: false }]);
});

test('a member the admin allows makes and revokes their own invites and sees nothing else of the team', async ({ page }) => {
  const server = await mockInvites(page, 'submitter');
  await openAsMember(page);
  await expect(card(page).getByLabel('Team name (optional)')).toHaveCount(0);
  await expect(allow(page)).toHaveCount(0);
  await expect(card(page).getByText('Add with a starting password')).toHaveCount(0);
  await expect(card(page).getByText('No teammates yet.')).toHaveCount(0);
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
  await page.evaluate(() => { location.hash = '#settings/teammates'; });
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.getByLabel('Their name (optional)')).toHaveCount(0);
});

test('on a phone long names stay inside the page and every control is easy to tap', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const long = 'Alexandria Montgomery-Featherstonehaugh of the Neighbourhood Garden Volunteers';
  await mockInvites(page, 'operator', {
    on: true,
    invites: [{ id: 'one', name: long, created_by: 'alex', created_by_name: long, from_member: true }],
    teammates: [{ username: 'jo', name: long, principal_id: 'teammate:jo', enabled: true, must_change_password: false, invited_by: 'n'.repeat(80) }],
  });
  await visitSettings(page, 'teammates');
  await allow(page).click();
  await expect(page.getByRole('group', { name: 'Turn off invites from members' })).toContainText('Members have 1 open invite link. It will stop working for good.');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  for (const target of [page.locator('.member-invites label'), page.getByRole('button', { name: 'Turn off', exact: true }), page.getByRole('button', { name: 'Keep on', exact: true }), page.getByRole('button', { name: /^Revoke invite for/ })]) {
    expect((await target.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  }
});
