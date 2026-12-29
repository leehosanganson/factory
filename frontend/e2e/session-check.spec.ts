// Change while the tab is open                 | Expected result (guard = also passes on main)
// 1. Signed out elsewhere, same person returns | Show their words again
// 2. Signed out elsewhere, someone else enters | Drop the words
// 3. Someone else replaces the session         | Remove the page and words before reload, even with a dirty note
// 4. Same person changes roles either way      | Reload with the words
// 5. Sign-in, second step or password change  | Ignore the old read (guards; first password in teammate-accounts)
// 6. Failed, 500 or incomplete read            | Keep the page (guard)
// 7. Sign-in off or shared token               | Keep the page (guards)
// 8. Settings or notebook refresh              | Update in place (dashboard, setup-gate-send guards); reload if signed out
// 9. Comment or note draft                     | Keep for the same person only (ticket-discussion guards comment reload)
// 10. Dirty note, signed out, warning dismissed| Ask once, keep checking for a new person
// 11. Older projects or signed-out reply last  | Keep newer projects (signed-out case is a guard)
// 12. Timer only, no focus                     | Notice sign-out
// 13. Session unavailable or hanging            | Abort the hang; other reads continue (operator reads are a guard)
// 14. Dirty note, same person signs in again   | Ask once per replacement or role change, still remove for a new person
// 15. Back/forward cache restore                | Hide before suspension; show again when the same, else reload
// 16. Reload without a personal ID              | Drop stored words; named sessions keep them (guard)
import { readFile } from 'node:fs/promises';
import type { Page, Request, Route, TestInfo } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openEditor } from './editor-page.js';
import { openAccount } from './controls.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const sessionURL = '**/ui/session';
const focus = (page: Page) => page.evaluate(() => window.dispatchEvent(new Event('focus')));
const title = (page: Page) => page.getByPlaceholder('Ticket title');

async function signIn(page: Page, token: string) {
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.locator('#new-request').click();
}

async function start(page: Page, info: TestInfo, identity: { principal_id?: string; sign_in_off?: boolean; password_change?: string } = { principal_id: 'alice' }, submitter = false) {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(info), 'utf8'));
  for (const path of [sessionURL, '**/ui/login']) await page.route(path, async route => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: body.authenticated ? { ...body, ...identity } : body });
  });
  await page.goto(fixture.url);
  await signIn(page, submitter ? fixture.submitterToken : fixture.token);
  await title(page).fill('Private idea');
  return { fixture, identity };
}

for (const person of ['alice', 'bob', undefined]) {
  test(`operator signed out elsewhere, ${person ?? 'a shared token'} signs in`, async ({ page }, info) => {
    const { fixture, identity } = await start(page, info);
    await page.context().clearCookies();
    await focus(page);
    await expect(page.getByLabel('Access token')).toBeVisible();
    identity.principal_id = person;
    await signIn(page, fixture.token);
    await expect(title(page)).toHaveValue(person === 'alice' ? 'Private idea' : '');
  });
}

async function changed(page: Page, values: Record<string, string>) {
  const response = await page.request.get(new URL('/ui/session', page.url()).href);
  const json = { ...await response.json(), principal_id: 'alice', ...values };
  await page.route(sessionURL, route => route.fulfill({ json }));
  const reload = page.waitForEvent('domcontentloaded', { timeout: 5000 });
  await focus(page);
  await reload;
  await page.locator('#new-request').click();
}

test('another operator replaces the session without signing out first', async ({ page }, info) => {
  await start(page, info);
  await changed(page, { principal_id: 'bob', csrf: 'replacement' });
  await expect(title(page)).toHaveValue('');
});

test('the same person switches from operator to submitter and back', async ({ page }, info) => {
  await start(page, info);
  for (const role of ['submitter', 'operator']) {
    await changed(page, { role });
    await expect(title(page)).toHaveValue('Private idea');
  }
});

test('a replaced operator session keeps only its own comment and note drafts', async ({ page }, info) => {
  await start(page, info);
  // Simulate stored drafts from other screens in this tab.
  await page.evaluate(() => {
    sessionStorage.setItem('factory.followup.v2:ticket', JSON.stringify({ text: 'Private comment', links: [] }));
    sessionStorage.setItem('factory-notebook-draft:book/page/version', 'Private note');
  });
  const stored = () => page.evaluate(() => JSON.stringify(Object.entries(sessionStorage)));
  await changed(page, { csrf: 'another' });
  await expect(title(page)).toHaveValue('Private idea');
  expect(await stored()).toContain('Private comment');
  expect(await stored()).toContain('Private note');
  await changed(page, { principal_id: 'bob', csrf: 'replacement' });
  expect(await stored()).not.toContain('Private');
});

async function settle(page: Page) {
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
}

async function stillOpen(page: Page) {
  await settle(page);
  await expect(title(page)).toHaveValue('Private idea');
}

async function holdCheck(page: Page) {
  let hold!: (route: Route) => void;
  const held = new Promise<Route>(resolve => { hold = resolve; });
  await page.route(sessionURL, hold, { times: 1 });
  await focus(page);
  return held;
}

async function answer(page: Page, route: Route, json: object) {
  const done = page.waitForEvent('requestfinished', request => request === route.request());
  await route.fulfill({ json });
  await done;
  await settle(page);
}

for (const step of ['sign-in', 'second step', 'password change']) {
  test(`a late signed-out answer cannot replace this tab's ${step}`, async ({ page }, info) => {
    const { fixture } = await start(page, info, { principal_id: 'alice', password_change: 'here' });
    await page.keyboard.press('Escape');
    if (step === 'password change') {
      await page.evaluate(() => { location.hash = 'account'; });
      await page.route('**/ui/api/v1/account/password', route => route.fulfill({ json: {} }));
      await page.getByRole('button', { name: 'Change password' }).click();
      await page.getByLabel('Current password', { exact: true }).fill('my current phrase');
      await page.getByLabel('New password', { exact: true }).fill('a different phrase for today');
      const route = await holdCheck(page);
      await page.getByRole('button', { name: 'Save password' }).click();
      await expect(page.getByText(/Password changed\./)).toBeVisible();
      await answer(page, route, { authenticated: false });
      await expect(page.getByText(/Password changed\./)).toBeVisible();
      return;
    }
    await openAccount(page);
    const route = await holdCheck(page);
    await page.getByRole('button', { name: 'Sign out' }).click();
    if (step === 'second step') {
      await page.route('**/ui/login', async login => {
        const response = await login.fetch();
        const json = { ...await response.json(), principal_id: 'alice' };
        await page.route('**/ui/login/code', code => code.fulfill({ json }));
        await login.fulfill({ response, json: { second_step: true } });
      });
      await page.getByLabel('Access token').fill(fixture.token);
      await page.getByRole('button', { name: 'Sign in' }).click();
      await page.getByLabel(/6-digit code/).fill('123456');
      await page.getByRole('button', { name: 'Sign in' }).click();
      await page.locator('#new-request').click();
    } else await signIn(page, fixture.token);
    await title(page).fill('Private idea');
    await answer(page, route, { authenticated: false });
    await stillOpen(page);
  });
}

test('a failed, server-error or interrupted read leaves the page open', async ({ page }, info) => {
  await start(page, info);
  for (const failure of ['failed', '500', 'incomplete']) {
    await page.route(sessionURL, route => failure === 'failed' ? route.abort() : route.fulfill(failure === '500' ? { status: 500, json: { authenticated: false } } : { body: '{' }), { times: 1 });
    const sessionRead = (request: Request) => request.url().endsWith('/ui/session');
    const done = failure === 'failed' ? page.waitForEvent('requestfailed', sessionRead) : page.waitForEvent('requestfinished', sessionRead);
    await focus(page);
    await done;
    await stillOpen(page);
  }
});

for (const off of [true, false]) {
  test(`${off ? 'sign-in off' : 'shared token without principal'} stays open`, async ({ page }, info) => {
    await start(page, info, { principal_id: off ? 'alice' : undefined, sign_in_off: off });
    for (let i = 0; i < 2; i++) {
      const read = page.waitForResponse(sessionURL);
      await focus(page);
      await read;
      await stillOpen(page);
    }
  });
}

for (const named of [false, true]) {
  test(`reload ${named ? 'keeps named drafts' : 'drops drafts without a personal ID'}`, async ({ page }, info) => {
    await start(page, info, { principal_id: named ? 'alice' : undefined });
    await page.reload();
    await page.locator('#new-request').click();
    await expect(title(page)).toHaveValue(named ? 'Private idea' : '');
  });
}

for (const ended of [false, true]) {
  test(`a cached page hides before suspension and ${ended ? 'reloads for an ended session' : 'comes back unchanged for the same session'}`, async ({ page }, info) => {
    await start(page, info);
    await title(page).fill('Typed before Back');
    await page.evaluate(() => { Object.assign(window, { sameDocument: true }); window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })); });
    await expect(title(page)).toBeHidden();
    if (ended) await page.context().clearCookies();
    // A browser also sends focus, whose own check overtakes the first one.
    await page.evaluate(() => { window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true })); window.dispatchEvent(new Event('focus')); });
    if (ended) await expect(page.getByLabel('Access token')).toBeVisible();
    else await expect(title(page)).toHaveValue('Typed before Back');
    await expect(page.locator('html')).toBeVisible();
    expect(await page.evaluate(() => 'sameDocument' in window)).toBe(!ended);
  });
}

test('a cached page survives several checks that overtake its own', async ({ page }, info) => {
  await start(page, info);
  await title(page).fill('Typed before Back');
  const real = { ...await (await page.request.get(new URL('/ui/session', page.url()).href)).json(), principal_id: 'alice' };
  const asked: Route[] = [];
  await page.route(sessionURL, route => { asked.push(route); });
  await page.evaluate(() => {
    Object.assign(window, { sameDocument: true });
    window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
    window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
  });
  await expect.poll(() => asked.length).toBeGreaterThan(0);
  for (let round = 0; round < 3; round++) {
    // Focus asks while the page's own question is still open, then every answer arrives.
    const before = asked.length;
    await focus(page);
    await expect.poll(() => asked.length).toBeGreaterThan(before);
    for (const route of asked.splice(0)) await route.fulfill({ json: real });
    await expect.poll(() => asked.length).toBeGreaterThan(0);
    await expect(title(page)).toBeHidden();
  }
  await page.unroute(sessionURL);
  await page.route(sessionURL, route => route.fulfill({ json: real }));
  for (const route of asked) await route.fulfill({ json: real });
  await expect(title(page)).toHaveValue('Typed before Back');
  await expect(title(page)).toBeVisible();
  expect(await page.evaluate(() => 'sameDocument' in window)).toBe(true);
});

test('a cached page that is left and opened again asks only for the newest visit', async ({ page }, info) => {
  await start(page, info);
  await title(page).fill('Typed before Back');
  const real = { ...await (await page.request.get(new URL('/ui/session', page.url()).href)).json(), principal_id: 'alice' };
  const asked: Route[] = [];
  let hold = true;
  let reads = 0;
  await page.route(sessionURL, route => { reads++; if (hold) asked.push(route); else return route.fulfill({ json: real }); });
  const move = (name: string) => page.evaluate(event => window.dispatchEvent(new PageTransitionEvent(event, { persisted: true })), name);
  await move('pagehide');
  await move('pageshow');
  await expect.poll(() => asked.length).toBe(1);
  await move('pagehide');
  await move('pageshow');
  await expect.poll(() => asked.length).toBe(2);
  // The first visit's answer comes while the second one still waits.
  await answer(page, asked[0], real);
  await expect(title(page)).toBeHidden();
  expect(asked.length).toBe(2);
  hold = false;
  await answer(page, asked[1], real);
  await expect(title(page)).toHaveValue('Typed before Back');
  await expect(title(page)).toBeVisible();
  await page.waitForTimeout(300);
  expect(reads).toBeLessThan(5);
});

for (const change of ['direct', 'sign-out', 'same person']) {
  test(`dirty note: ${change} before someone else signs in`, async ({ page }) => {
    await page.clock.install();
    const { editor } = await openEditor(page, 'Original');
    await editor.click();
    await page.keyboard.insertText('Private note');
    const stored = () => page.evaluate(() => JSON.stringify(Object.entries(sessionStorage)));
    await expect.poll(stored).toContain('Private note');
    const warnings: string[] = [];
    page.on('dialog', async dialog => { warnings.push(dialog.type()); await dialog.dismiss(); });
    const session = await (await page.request.get(new URL('/ui/session', page.url()).href)).json();
    const replacements = change === 'direct' ? [] : change === 'sign-out' ? [{ authenticated: false }] : [
      { ...session, csrf: 'renewed' }, { ...session, csrf: 'renewed', role: 'submitter' },
    ];
    for (const [index, json] of replacements.entries()) {
      await page.route(sessionURL, route => route.fulfill({ json }));
      await focus(page);
      await expect.poll(() => warnings.length).toBe(index + 1);
      const next = page.waitForResponse(sessionURL);
      await page.clock.fastForward(5000);
      await next;
      await settle(page);
      await expect(editor).toContainText('Private note');
      expect(warnings).toEqual(Array(index + 1).fill('beforeunload'));
    }
    await page.evaluate(() => window.addEventListener('beforeunload', () => {
      sessionStorage.setItem('hadDraft', String(JSON.stringify(Object.entries(sessionStorage)).includes('Private note')));
      sessionStorage.setItem('oldPage', document.getElementById('root')!.innerHTML);
    }));
    await page.route(sessionURL, route => route.fulfill({ json: { authenticated: true, role: 'operator', principal_id: 'bob', csrf: 'replacement' } }));
    const reload = page.waitForEvent('domcontentloaded', { timeout: 4000 });
    await focus(page);
    await reload;
    expect(warnings).toHaveLength(replacements.length);
    expect(await page.evaluate(() => sessionStorage.getItem('hadDraft'))).toBe('false');
    expect(await page.evaluate(() => sessionStorage.getItem('oldPage'))).toBe('');
    expect(await stored()).not.toContain('Private note');
  });
}

for (const older of ['old projects', 'signed out']) {
  test(`a late answer with ${older} cannot undo newer projects`, async ({ page }, info) => {
    // Without the page's own timer, no later read can repair a wrong list before the test looks.
    await page.addInitScript(() => { const every = window.setInterval; window.setInterval = ((run: () => void, time?: number) => time === 5000 ? 0 : every(run, time)) as typeof window.setInterval; });
    await start(page, info);
    const session = { ...await (await page.request.get(new URL('/ui/session', page.url()).href)).json(), principal_id: 'alice', execution_ready: true };
    const newer = { ...session, repositories: ['garden'] };
    const first = await holdCheck(page);
    // The page also asks by itself. From here on every other answer is the newer one, as from a real server.
    await page.route(sessionURL, route => route.fulfill({ json: newer }));
    const second = await holdCheck(page);
    await answer(page, second, newer);
    const unavailable = page.getByText('This project is not available. Choose another project.');
    await expect(unavailable).toBeVisible();
    await answer(page, first, older === 'signed out' ? { authenticated: false } : { ...session, repositories: ['fixture', 'orchard'] });
    // Look at once: the next check would repair a wrong list.
    expect(await unavailable.isVisible()).toBe(true);
    await stillOpen(page);
  });
}

test('the timer notices sign-out without focus', async ({ page }, info) => {
  await page.clock.install();
  await start(page, info);
  await page.context().clearCookies();
  await page.clock.fastForward(5000);
  await expect(page.getByLabel('Access token')).toBeVisible({ timeout: 3000 });
});

test('checking the folder in Settings discovers sign-out', async ({ page }, info) => {
  await start(page, info);
  await page.keyboard.press('Escape');
  await page.route('**/ui/api/v1/folder/projects**', route => route.fulfill({ json: { available: true, projects: [] } }));
  await page.evaluate(() => { location.hash = 'settings/code/folder'; });
  const check = page.getByRole('button', { name: 'Check the folder again' });
  await expect(check).toBeVisible();
  await page.context().clearCookies();
  await check.click();
  await expect(page.getByLabel('Access token')).toBeVisible({ timeout: 3000 });
});

for (const role of ['operator', 'submitter']) {
  test(`${role} still gets updates when the session gives 503 or hangs`, async ({ page }, info) => {
    await page.clock.install();
    // Quiet refreshes skip the list while a previous read is still in flight.
    const initial = page.waitForEvent('requestfinished', request => new URL(request.url()).pathname === '/ui/api/v1/threads');
    await start(page, info, { principal_id: 'alice' }, role === 'submitter');
    await initial;
    await settle(page);
    for (const hangs of [false, true]) {
      await page.route(sessionURL, route => hangs ? undefined : route.fulfill({ status: 503 }));
      const paths = ['threads', 'notifications'];
      if (role === 'operator') paths.push('jobs', 'schedules');
      const reads = new Set<string>();
      page.on('requestfinished', request => reads.add(new URL(request.url()).pathname));
      const check = page.waitForRequest(sessionURL);
      await page.clock.fastForward(5000);
      const request = await check;
      if (hangs) {
        const aborted = page.waitForEvent('requestfailed', { predicate: failed => failed === request, timeout: 2500 });
        await page.clock.fastForward(4100);
        expect((await aborted).failure()?.errorText).toContain('ABORTED');
      }
      await expect.poll(() => paths.filter(path => !reads.has('/ui/api/v1/' + path)), { timeout: 2500 }).toEqual([]);
      await stillOpen(page);
    }
  });
}
