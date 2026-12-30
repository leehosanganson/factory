import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import { visitPage, visitSettings } from './navigation.js';
import { expect, test, type Locator, type Page } from './fixture.js';
import { mockProjectAccess, mockSettings, openSettingsPage, type ProjectAccess } from './settings-mocks.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const open = (project: string) => ({ project, limited: false, members: [], revision: 0 });
const team = [['alice', 'Alice Ray'], ['bob', 'Bob Lee'], ['cleo', 'Cleo Marsh'], ['dan', 'Dan Osei'], ['eve', 'Eve Hart']].map(([id, name]) => ({ id, name }));
const access = (change: Partial<ProjectAccess> = {}): ProjectAccess => ({
  projects: [
    { project: 'archive', limited: true, members: [], revision: 1 },
    { project: 'cafe', notebook: true, title: 'Spring at the cafe', limited: true, members: ['bob'], revision: 1 },
    { project: 'docs', limited: true, members: team.map(person => person.id), revision: 2 },
    open('market'), open('website'),
  ],
  people: [{ id: 'admin', name: 'Kim Admin', admin: true }, ...team], limiting: { offered: true }, ...change,
});

async function openCode(page: Page, state: ProjectAccess) {
  await mockSettings(page, 'many');
  const writes = await mockProjectAccess(page, state);
  await openSettingsPage(page, '#settings/code');
  return writes;
}
const control = (page: Page, project: string) => page.getByRole('button', { name: `Who can open ${project}:` });
const popover = (page: Page, project: string) => page.getByRole('group', { name: `Who can open ${project}`, exact: true });
const choices = (scope: Locator) => scope.getByRole('checkbox');
const ticked = (scope: Locator) => scope.getByRole('checkbox', { checked: true });

test('each project and notebook shows who can open it', async ({ page }) => {
  await openCode(page, access());
  await expect(control(page, 'website')).toHaveAccessibleName('Who can open website: Everyone');
  await expect(control(page, 'website').locator('.ticket-face')).toHaveCount(0);
  await expect(control(page, 'docs')).toHaveAccessibleName('Who can open docs: Kim Admin, Alice Ray, Bob Lee, Cleo Marsh, Dan Osei, Eve Hart');
  await expect(control(page, 'docs').locator('.ticket-face')).toHaveText(['KA', 'AR', 'BL', 'CM', '+2']);
  // A project that starts closed shows only the admin, and one that is offline is still listed.
  await expect(control(page, 'archive').locator('.ticket-face')).toHaveText(['KA']);
  await expect(page.locator('.project-directory li').filter({ hasText: 'archive' })).toContainText('Offline');
  const notebooks = page.locator('.settings-group').filter({ has: page.getByRole('heading', { name: 'Notes', exact: true }) });
  await expect(notebooks.getByRole('listitem')).toHaveCount(1);
  await expect(notebooks).toContainText('Spring at the cafe');
  await expect(control(page, 'Spring at the cafe')).toHaveAccessibleName('Who can open Spring at the cafe: Kim Admin, Bob Lee');
});

// SETTINGS_SHOT_DIR set to a folder saves pictures of the list.
test('a folder that cannot be used yet says why, and only one no Worker reports is offline', async ({ page }) => {
  await mockSettings(page, 'many');
  await mockProjectAccess(page, access({ projects: ['archive', 'big', 'blog', 'docs', 'market', 'taken', 'website'].map(open) }));
  const folder = (name: string, state: string) => ({ name, versioned: false, state, reason: '' });
  let answer: object = { json: { path: '/projects', available: true, truncated: false, refresh_pending: false, projects: [folder('blog', 'needs_version_control'), folder('big', 'too_large'), folder('taken', 'rename')] } };
  await page.route('**/ui/api/v1/folder/projects', route => route.fulfill(answer));
  await openSettingsPage(page, '#settings/code');
  const row = (name: string) => page.locator('.project-directory li').filter({ has: page.getByTitle(name, { exact: true }) });
  await expect(row('blog').locator('.muted')).toHaveText('Not tracking changes yet');
  await expect(row('big').locator('.muted')).toHaveText('Too large');
  await expect(row('taken').locator('.muted')).toHaveText('Rename this folder');
  await expect(row('archive').locator('.muted')).toHaveText('Offline');
  for (const width of [1280, 390]) for (const colorScheme of ['light', 'dark'] as const) {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme });
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
    if (process.env.SETTINGS_SHOT_DIR) await page.screenshot({ path: `${process.env.SETTINGS_SHOT_DIR}/code-${width}-${colorScheme}.png`, fullPage: true, animations: 'disabled' });
  }
  // Without the folder's own answer, the page does not guess.
  answer = { status: 500, json: {} };
  await openSettingsPage(page, '#settings/code');
  await expect(row('blog').locator('.muted')).toHaveText('Status unavailable');
});

test('nothing changes before Save, and the row then shows who was let in', async ({ page }) => {
  const writes = await openCode(page, access());
  const box = popover(page, 'website');
  await control(page, 'website').click();
  await expect(choices(box)).toHaveText(['Everyone', 'KAKim Admin', 'ARAlice Ray', 'BLBob Lee', 'CMCleo Marsh', 'DODan Osei', 'EHEve Hart']);
  await expect(ticked(box)).toHaveText(['Everyone', 'KAKim Admin']);
  await box.getByRole('checkbox', { name: 'Bob Lee' }).click();
  await expect(ticked(box)).toHaveText(['KAKim Admin', 'BLBob Lee']);
  // The admin always stays in.
  await box.getByRole('checkbox', { name: 'Kim Admin' }).click({ force: true });
  await expect(ticked(box)).toHaveText(['KAKim Admin', 'BLBob Lee']);
  await box.getByRole('button', { name: 'Cancel' }).click();
  await expect(box).toHaveCount(0);
  await expect(control(page, 'website')).toBeFocused();
  await control(page, 'website').click();
  await expect(ticked(box)).toHaveText(['Everyone', 'KAKim Admin']);
  expect(writes).toEqual([]);

  await box.getByRole('checkbox', { name: 'Bob Lee' }).click();
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(box).toHaveCount(0);
  await expect(control(page, 'website')).toHaveAccessibleName('Who can open website: Kim Admin, Bob Lee');
  await expect(control(page, 'website')).toBeFocused();
  await control(page, 'website').click();
  await box.getByRole('checkbox', { name: 'Everyone' }).click();
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(control(page, 'website')).toHaveAccessibleName('Who can open website: Everyone');
  expect(writes).toEqual([
    { project: 'website', limited: true, members: ['bob'], revision: 0 },
    { project: 'website', limited: false, members: [], revision: 1 },
  ]);
});

test('the keyboard opens, chooses and leaves', async ({ page }) => {
  await openCode(page, access());
  const box = popover(page, 'website');
  await control(page, 'website').focus();
  await page.keyboard.press('Enter');
  await expect(box.getByRole('checkbox', { name: 'Everyone' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Space');
  await expect(box.getByRole('checkbox', { name: 'Alice Ray' })).toBeFocused();
  await expect(ticked(box)).toHaveText(['KAKim Admin', 'ARAlice Ray']);
  await page.keyboard.press('Escape');
  await expect(box).toHaveCount(0);
  await expect(control(page, 'website')).toBeFocused();
});

test('a change by someone else is shown instead of saving over it', async ({ page }) => {
  const state = access();
  const writes = await openCode(page, state);
  const box = popover(page, 'website');
  await control(page, 'website').click();
  await box.getByRole('checkbox', { name: 'Bob Lee' }).click();
  Object.assign(state.projects[4], { limited: true, members: ['cleo'], revision: 1 });
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(box.getByText('This changed meanwhile.', { exact: true })).toBeVisible();
  await expect(page.locator('[data-announcer]').filter({ hasText: 'This changed meanwhile.' })).toHaveCount(1);
  await expect(ticked(box)).toHaveText(['KAKim Admin', 'CMCleo Marsh']);
  await box.getByRole('checkbox', { name: 'Bob Lee' }).click();
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(control(page, 'website')).toHaveAccessibleName('Who can open website: Kim Admin, Bob Lee, Cleo Marsh');
  expect(writes.map(write => write.revision)).toEqual([0, 1]);
});

test('a failed save keeps the choice', async ({ page }) => {
  await openCode(page, access());
  await page.route('**/ui/api/v1/projects/website/access', route => route.fulfill({ status: 503, json: { error: { code: 'projects_unavailable', message: 'Projects are unavailable. Try again.' } } }));
  const box = popover(page, 'website');
  await control(page, 'website').click();
  await box.getByRole('checkbox', { name: 'Bob Lee' }).click();
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(box.getByText('Not saved. Try again.', { exact: true })).toBeVisible();
  await expect(ticked(box)).toHaveText(['KAKim Admin', 'BLBob Lee']);
});

for (const [reason, words] of [
  ['storage', 'Needs PostgreSQL'], ['no_worker', "Factory's helper is offline"],
  ['no_sandbox', 'Needs the sandbox'], ['names_unknown', 'Waiting for the projects folder'],
] as const) test(`without a limit to offer (${reason}) the reason stands in for the people`, async ({ page }) => {
  const writes = await openCode(page, access({ limiting: { offered: false, reason } }));
  await expect(control(page, 'website')).toHaveAccessibleName('Who can open website: Everyone');
  await control(page, 'website').click();
  const box = popover(page, 'website');
  await expect(box).toHaveText(words);
  await expect(box.getByRole('link', { name: words })).toHaveAttribute('href', /server-install\.md#limiting-who-can-open-a-project$/);
  await expect(choices(box)).toHaveCount(0);
  await page.keyboard.press('Escape');

  // People can still be taken out of a limited project, but nobody else can be let in.
  await control(page, 'Spring at the cafe').click();
  const limited = popover(page, 'Spring at the cafe');
  await expect(choices(limited)).toHaveText(['Everyone', 'KAKim Admin', 'BLBob Lee']);
  await limited.getByRole('checkbox', { name: 'Bob Lee' }).click();
  await limited.getByRole('button', { name: 'Save' }).click();
  await expect(control(page, 'Spring at the cafe')).toHaveAccessibleName('Who can open Spring at the cafe: Kim Admin');
  expect(writes).toEqual([{ project: 'cafe', limited: true, members: [], revision: 1 }]);
});

for (const width of [390, 1280]) test(`the row and the choice fit at ${width}px`, async ({ page }) => {
  const height = width === 390 ? 44 : 30;
  await page.setViewportSize({ width, height: 844 });
  await openCode(page, access());
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await control(page, 'docs').click();
    const box = width === 390 ? page.getByRole('dialog', { name: 'Who can open docs' }) : popover(page, 'docs');
    await expect(box.getByRole('button', { name: 'Save' })).toBeInViewport({ ratio: 1 });
    for (const target of [control(page, 'website'), choices(box).first(), box.getByRole('button', { name: 'Cancel' }), box.getByRole('button', { name: 'Save' })]) {
      expect((await target.boundingBox())!.height).toBeGreaterThanOrEqual(height - 0.01);
    }
    await page.waitForFunction(() => document.getAnimations().every(animation => animation.playState !== 'running'));
    const result = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(result.violations.map(violation => violation.id)).toEqual([]);
    await page.keyboard.press('Escape');
    await expect(box).toHaveCount(0);
  }
});

// A teammate's page: the session, the board and the notebooks follow what the server lets them open.
async function openAsTeammate(page: Page) {
  const world = { repositories: ['fixture', 'site'], limited: ['site'], notebooks: [{ name: 'cafe', title: 'Spring at the cafe' }, { name: 'plan', title: 'House plan' }] };
  const created = '2026-12-10T09:00:00Z';
  const thread = (id: string, project: string) => ({ id, title: `Work on ${project}`, project, mine: true, status: 'todo', created_at: created, updated_at: created });
  for (const path of ['**/ui/session', '**/ui/login']) await page.route(path, async route => {
    let response, body;
    try { response = await route.fetch(); body = await response.json(); }
    catch { return; } // The page dropped this read while it was in flight.
    await route.fulfill({ response, json: { ...body, execution_ready: true, repositories: world.repositories, folder_projects: [], limited_projects: world.limited } });
  });
  // The board comes in two parts, and each project has a request in both.
  await page.route('**/ui/api/v1/threads?*', route => {
    const older = route.request().url().includes('cursor=');
    return route.fulfill({ json: { threads: world.repositories.map(name => thread(older ? `${name}-older` : name, name)), has_more: !older, ...!older && { next_cursor: 'older' } } });
  });
  await page.route('**/ui/api/v1/folder/notebooks', route => route.fulfill({ json: { notebooks: world.notebooks } }));
  await page.route('**/ui/api/v1/folder/notebooks/working', route => route.fulfill({ json: { hand_offs: [], more: false } }));
  const { url, submitterToken }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(submitterToken);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.locator('[data-thread-id="fixture"]')).toBeVisible();
  return world;
}
const lock = (scope: Locator) => scope.getByRole('img', { name: 'Only some people can open this' });

test('a member sees a lock beside a limited project in the picker', async ({ page }) => {
  await openAsTeammate(page);
  await page.getByRole('button', { name: /^New ticket/ }).filter({ visible: true }).first().click();
  const picker = page.getByRole('dialog').getByRole('button', { name: 'Project', exact: true });
  await picker.click();
  await expect(lock(page.getByRole('option', { name: /^site/ }))).toBeVisible();
  await expect(lock(page.getByRole('option', { name: 'fixture' }))).toHaveCount(0);
  await page.getByRole('option', { name: /^site/ }).click();
  await expect(lock(picker)).toBeVisible();
  await expect(picker).toHaveAccessibleDescription(/site Only some people can open this/);
});

test('a change of who can open a project reaches a signed-in member without a reload', async ({ page }) => {
  const world = await openAsTeammate(page);
  await page.getByRole('button', { name: 'Load older tickets', exact: true }).click();
  await expect(page.locator('[data-thread-id="site-older"]')).toBeVisible();
  world.repositories = ['fixture'];
  world.limited = [];
  await expect(page.locator('[data-thread-id^="site"]')).toHaveCount(0, { timeout: 15_000 });
  await expect(page.locator('[data-thread-id="fixture"]')).toBeVisible();

  await visitPage(page, 'Notebooks');
  const row = (title: string) => page.locator('.every-row').filter({ hasText: title });
  await expect(row('House plan')).toBeVisible();
  await expect(lock(page.locator('.everything-page'))).toHaveCount(0);
  world.repositories = ['fixture', 'cafe'];
  world.limited = ['cafe'];
  world.notebooks = [{ name: 'cafe', title: 'Spring at the cafe' }];
  await expect(row('House plan')).toHaveCount(0, { timeout: 15_000 });
  await expect(lock(row('Spring at the cafe'))).toBeVisible();
});

for (const scope of ['Mine', 'Everyone']) test(`${scope} drops revoked tickets even when the list refresh fails`, async ({ page }) => {
  await page.addInitScript(() => {
    class LiveStream extends EventTarget {
      constructor() {
        super();
        queueMicrotask(() => this.dispatchEvent(new Event('ready')));
      }
      close() {}
    }
    Object.assign(window, { EventSource: LiveStream });
  });
  const world = await openAsTeammate(page);
  if (scope === 'Everyone') await page.getByRole('button', { name: scope, exact: true }).click();
  await page.getByRole('button', { name: 'Load older tickets', exact: true }).click();
  const revoked = page.locator('[data-thread-id^="site"]');
  const retained = page.locator('[data-thread-id^="fixture"]');
  await expect(revoked).toHaveCount(2);
  await expect(retained).toHaveCount(2);
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ status: 503, json: {} }));
  world.repositories = ['fixture'];
  world.limited = [];
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(page.locator('.board-error')).toBeVisible();
  await expect(revoked).toHaveCount(0);
  await expect(retained).toHaveCount(2);
});

test('an open request goes away when its project closes', async ({ page }) => {
  const world = await openAsTeammate(page);
  await page.route('**/ui/api/v1/threads/site', route => route.fulfill(!world.repositories.includes('site') ? { status: 404, json: { error: { code: 'not_found', message: 'Resource not found.' } } } : { json: { thread: { id: 'site', title: 'Work on site', project: 'site', mine: true, status: 'todo', created_at: '2026-12-10T09:00:00Z', updated_at: '2026-12-10T09:00:00Z' }, jobs: [] } }));
  await page.route('**/ui/api/v1/threads/site/entries?*', route => route.fulfill({ json: { entries: [], has_more: false, next_cursor: '' } }));
  await page.locator('[data-thread-id="site"]').click();
  await expect(page.getByRole('heading', { name: 'Work on site' })).toBeVisible();
  world.repositories = ['fixture'];
  world.limited = [];
  await expect(page.getByText('This ticket is not available.')).toBeVisible({ timeout: 15_000 });
  await expect(page.getByRole('heading', { name: 'Work on site' })).toHaveCount(0);
});

test('a real server that runs agents itself says why it cannot limit a project', async ({ page }) => {
  const { url, token }: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await visitSettings(page, 'code');
  await expect(control(page, 'fixture')).toHaveAccessibleName('Who can open fixture: Everyone');
  await control(page, 'fixture').click();
  await expect(popover(page, 'fixture')).toHaveText('Needs the sandbox');
});
