import type { Page, TestInfo } from '@playwright/test';
import { mockAgents, openAgent } from './agents-mock.js';
import { colour } from './colours.js';
import { expect, test } from './fixture.js';
import { expectGap, expectSizes } from './sizes.js';

const add = 'Add a computer';
const command = 'factory worker join https://factory.example.com';
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });

async function compute(page: Page, info: TestInfo) {
  const server = { localOnly: false, joined: [] as { id: string; name: string; online: boolean }[], status: 'waiting', reads: 0, creates: 0, command, available: true };
  await mockAgents(page, []);
  await page.route('**/ui/api/v1/compute', route => route.fulfill({ json: { compute: server.status !== 'used' ? [] : [{
    id: 'mac-mini', online: true, agents: [], harnesses: [
      { name: 'claude', program: 'Claude Code', ready: true }, { name: 'pi', program: 'Pi', ready: false, reason: 'credentials_unavailable' },
    ],
  }] } }));
  await page.route('**/ui/api/v1/joined-computers', route => route.fulfill({ json: { can_join: server.available, local_only: server.localOnly, computers: server.joined } }));
  await page.route('**/ui/api/v1/worker-codes', route => {
    server.creates++;
    return route.fulfill({ json: { id: 'one', command: server.command, code: 'example-code' } });
  });
  await page.route('**/ui/api/v1/worker-codes/one', route => {
    server.reads++;
    return route.fulfill(server.status === 'failed' ? { status: 503 } : server.status === 'lost' ? { status: 404 } : { json: { status: server.status, worker_id: 'mac-mini' } });
  });
  await openAgent(page, '#settings/compute', info);
  await expect(button(page, add)).toBeVisible();
  return server;
}

for (const phone of [false, true]) test(`join sizes on ${phone ? 'phone' : 'computer'}`, async ({ page }, info) => {
  await page.setViewportSize(phone ? { width: 412, height: 839 } : { width: 1280, height: 720 });
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  const server = await compute(page, info);
  const text = phone ? 15 : 14;
  const control = { text, height: phone ? 44 : 30, radius: 7 };
  const icon = { ...control, width: control.height };
  const small = { text: text - 1, height: 18 };
  await expectSizes(button(page, add), { ...control, width: phone ? 146 : 136 });
  await expect(button(page, add)).toHaveCSS('color', await colour(page, 'accent'));
  await button(page, add).click();
  await expectSizes(button(page, 'Close'), icon);
  for (const label of ['Command', 'Code']) {
    const line = page.getByLabel(label, { exact: true });
    const copy = button(page, 'Copy ' + label.toLowerCase());
    await expectSizes(line, { width: phone ? 280 : 422, text, height: phone && label === 'Command' ? 40 : 20 });
    await expectSizes(copy, icon);
    await expectGap(line, copy, 8);
    await copy.click();
    await expectSizes(button(page, 'Copied'), icon);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(label === 'Command' ? command : 'example-code');
  }
  await expectSizes(page.getByText('Waiting for the computer…'), { ...small, width: phone ? 170 : 163 });
  await expectSizes(page.getByText('Valid for 15 minutes'), { width: phone ? 130 : 124, height: 18, text });
  server.status = 'expired';
  await expectSizes(page.getByRole('listitem').getByText('Code too old'), { width: phone ? 92 : 89, height: 20, text });
  await expectSizes(button(page, 'Get new code'), { ...control, width: phone ? 124 : 122 });
  server.status = 'used';
  await button(page, 'Get new code').click();
  const joined = page.getByRole('dialog', { name: add });
  await expect(joined.getByRole('paragraph').filter({ hasText: 'mac-mini is connected.' })).toBeVisible();
  await expectSizes(joined.getByText('Claude Code'), { width: phone ? 94 : 90, height: 20, text });
  await expectSizes(joined.getByText('Pi', { exact: true }), { width: 13, height: 20, text });
  await expect(joined.getByText('Ready')).toBeVisible();
  await expect(joined.getByText('Needs a login')).toBeVisible();
  await expectSizes(joined.getByRole('button', { name: 'Done' }), { ...control, width: 61 });
  await expectSizes(joined.getByRole('button', { name: 'New ticket' }), { ...control, width: phone ? 104 : 100 });
  server.localOnly = true;
  await page.reload();
  await button(page, add).click();
  await expect(page.getByRole('paragraph').getByText('Other computers can’t reach localhost.')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Share this server' })).toHaveAttribute('href', /#share-factory-with-others$/);
  expect(server.creates).toBe(2);
});

test('old servers and servers without Worker codes keep the guide', async ({ page }, info) => {
  const server = await compute(page, info);
  server.available = false;
  const guide = page.getByRole('link', { name: 'Add compute' });
  await page.reload();
  await expect(guide).toHaveAttribute('href', /add-a-computer.md/);
  await page.route('**/ui/api/v1/joined-computers', route => route.fulfill({ status: 404 }));
  await page.reload();
  await expect(guide).toBeVisible();
  await expect(button(page, add)).toHaveCount(0);
  expect(server.creates).toBe(0);
});

test('retry reads the same code; hiding, cancelling and leaving stop checks', async ({ page }, info) => {
  const server = await compute(page, info);
  await page.clock.install();
  server.status = 'failed';
  await button(page, add).click();
  await expect(page.getByRole('dialog').locator('[data-message]').getByText('Could not check the code.')).toBeVisible();
  server.status = 'waiting';
  await button(page, 'Try again').click();
  await expect.poll(() => server.reads).toBe(2);
  expect(server.creates).toBe(1);
  const hide = (hidden: boolean) => page.evaluate(value => {
    Object.defineProperty(document, 'hidden', { configurable: true, value });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  await hide(true);
  await page.clock.fastForward(10000);
  expect(server.reads).toBe(2);
  await hide(false);
  await expect.poll(() => server.reads).toBe(3);
  await button(page, 'Close').click();
  await expect(page.getByLabel('Code', { exact: true })).toHaveCount(0);
  await page.clock.fastForward(10000);
  expect(server.reads).toBe(3);
  await button(page, add).click();
  await expect(page.getByText('Waiting for the computer…')).toBeVisible();
  await page.evaluate(() => { location.hash = '#settings'; });
  await expect(button(page, 'Copy code')).toHaveCount(0);
  await page.clock.fastForward(10000);
  expect(server.reads).toBe(3);
});

test('the keyboard keeps its place, and a code the server lost can be replaced', async ({ page }, info) => {
  const server = await compute(page, info);
  await button(page, add).press('Enter');
  const panel = page.getByRole('dialog', { name: add });
  await expect(panel.getByRole('heading', { name: add })).toBeFocused();
  await button(page, 'Close').press('Enter');
  await expect(button(page, add)).toBeFocused();
  server.status = 'lost';
  await button(page, add).press('Enter');
  await expect(panel.getByRole('listitem').getByText('Code too old')).toBeVisible();
  server.status = 'waiting';
  await button(page, 'Get new code').press('Enter');
  await expect(panel.getByRole('heading', { name: add })).toBeFocused();
  await expect(panel.getByText('Waiting for the computer…')).toBeVisible();
  expect(server.creates).toBe(3);
  server.status = 'failed';
  await button(page, 'Copy code').focus();
  const again = button(page, 'Try again');
  await expect(again).toBeVisible();
  await expect(panel.getByRole('heading', { name: add })).toBeFocused();
  server.status = 'waiting';
  await again.press('Enter');
  await expect(panel.getByText('Waiting for the computer…')).toBeVisible();
  await expect(panel.getByRole('heading', { name: add })).toBeFocused();
});

test('a computer that joins after the window is closed appears in the list', async ({ page }, info) => {
  const server = await compute(page, info);
  await page.clock.install();
  await button(page, add).click();
  await expect(page.getByText('Waiting for the computer…')).toBeVisible();
  await button(page, 'Close').click();
  await page.evaluate(() => { location.hash = '#settings'; });
  await expect(button(page, add)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#settings/compute'; });
  await expect(button(page, add)).toBeVisible();
  server.joined = [{ id: 'shelf', name: 'shelf', online: false }];
  await page.clock.fastForward(5000);
  await expect(page.getByRole('list', { name: 'Compute' }).getByText('shelf')).toBeVisible();
});

test('a used code stops checks and announces the connection once across Compute refreshes', async ({ page }, info) => {
  const server = await compute(page, info);
  await page.clock.install();
  const heard = await page.evaluateHandle(() => {
    const messages: string[] = [];
    const news = document.querySelector('[data-announcer="polite"]')!; // It moves into the window, the element stays.
    new MutationObserver(() => {
      if (news.textContent?.includes('mac-mini is connected')) messages.push(news.textContent);
    }).observe(news, { childList: true });
    return messages;
  });
  server.status = 'used';
  await button(page, add).click();
  const announcements = () => heard.evaluate(messages => messages.length);
  await expect(page.getByText('Waiting for mac-mini to start…')).toBeVisible();
  await page.clock.fastForward(10000);
  await expect.poll(announcements).toBe(1);
  await expect(page.getByRole('dialog', { name: add }).getByText('Ready')).toBeVisible();
  await page.clock.fastForward(10000);
  expect(server.reads).toBe(1);
  expect(await announcements()).toBe(1);
});

test('a long certificate wraps in both themes', async ({ page }, info) => {
  const server = await compute(page, info);
  server.command += ' --certificate sha256:' + 'ab'.repeat(32);
  await button(page, add).click();
  const line = page.getByLabel('Command', { exact: true });
  await expect(line).toHaveText(server.command);
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    for (const [width, height] of [[390, 844], [768, 1024], [1024, 768], [1280, 720]]) {
      await page.setViewportSize({ width, height });
      await expect(button(page, 'Copy command')).toBeInViewport();
      await expect(line).toHaveCSS('color', await colour(page, 'ink'));
      expect(await line.evaluate(el => el.scrollWidth <= el.clientWidth && document.body.scrollWidth <= innerWidth)).toBe(true);
    }
  }
});
