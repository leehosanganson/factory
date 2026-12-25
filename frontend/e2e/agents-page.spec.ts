import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// The Agents page shows everyone what runs each agent. The session's agents are mocked so each state is exact.
type Agent = { name: string; label: string; ready: boolean; service_label?: string; model?: string; isolation?: string };
const agents: Agent[] = [
  { name: 'claude', label: 'Claude Code', ready: true, service_label: 'Anthropic', model: 'claude-opus-5-5', isolation: 'sandbox' },
  { name: 'codex', label: 'Codex', ready: false, service_label: 'OpenAI', model: 'gpt-5.6-sol', isolation: 'process' },
];
const sizes = [{ width: 1280, height: 900 }, { width: 390, height: 844 }];

async function signIn(page: Page, role: 'operator' | 'submitter', session: () => Record<string, unknown>) {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), ...session() } });
    });
  }
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

async function openAgents(page: Page) {
  // The phone bar's More, not the one a card on the Board shows when the mouse is over it.
  const more = page.locator('.phone-bar').getByRole('button', { name: 'More', exact: true });
  if (await more.isVisible()) await more.click();
  await page.getByRole('button', { name: 'Your account', exact: true }).click();
  await page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Agents', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Agents', level: 1, exact: true })).toBeVisible();
  await expect(page.getByRole('dialog', { name: 'Account menu' })).toHaveCount(0);
}

const row = (page: Page, name: string) => page.locator('.agent-list > li').filter({ has: page.getByText(name, { exact: true }) });
const facts = (page: Page, name: string) => page.getByRole('list', { name: `What runs ${name}` }).getByRole('listitem');

for (const size of sizes) {
  for (const role of ['submitter', 'operator'] as const) {
    test(`${role} sees what runs each agent at ${size.width}`, async ({ page }) => {
      await page.setViewportSize(size);
      await signIn(page, role, () => ({ agents }));
      await openAgents(page);
      await expect(facts(page, 'Claude Code')).toHaveText(['Anthropic', 'claude-opus-5-5', 'In a sandbox on your server']);
      await expect(row(page, 'Claude Code').locator('.agent-state')).toHaveText('Ready');
      await expect(facts(page, 'Codex')).toHaveText(['OpenAI', 'gpt-5.6-sol', 'On your server, without a sandbox']);
      await expect(row(page, 'Codex').locator('.agent-state')).toHaveText('Not ready');
      const main = page.locator('[data-page="agents"]');
      const note = main.getByText('Only the admin can change these.', { exact: true });
      const link = main.getByRole('link', { name: 'Change in AI settings', exact: true });
      await expect(note).toHaveCount(role === 'operator' ? 0 : 1);
      await expect(link).toHaveCount(role === 'operator' ? 1 : 0);
      await expect(main.locator('button, input, select, textarea')).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
        const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
        expect(results.violations).toEqual([]);
      }
      if (role === 'operator') {
        await link.click();
        await expect(page).toHaveURL(/#settings\/ai-model$/);
      }
    });
  }
}

test('the page says plainly what is not known', async ({ page }) => {
  await signIn(page, 'submitter', () => ({ agents: [
    { name: 'claude', label: 'Claude Code', ready: false },
    { name: 'codex', label: 'Codex', ready: true, service_label: 'OpenAI', isolation: 'process' },
    { name: 'pi', label: 'Pi', ready: true, model: 'local-model', isolation: 'sandbox' },
  ] }));
  await openAgents(page);
  await expect(facts(page, 'Claude Code')).toHaveText(['AI service and model not known', 'Where it runs is not known']);
  await expect(facts(page, 'Codex')).toHaveText(['OpenAI', 'Model not known', 'On your server, without a sandbox']);
  await expect(facts(page, 'Pi')).toHaveText(['Other AI service', 'local-model', 'In a sandbox on your server']);
});

test('the page says when there are no agents', async ({ page }) => {
  await signIn(page, 'submitter', () => ({ agents: [] }));
  await openAgents(page);
  await expect(page.locator('[data-page="agents"] .page-content')).toHaveText('Factory does not know of any agents yet.');
});

test('an open teammate page follows the admin\'s changes', async ({ page }) => {
  let current = agents;
  await signIn(page, 'submitter', () => ({ agents: current }));
  await openAgents(page);
  await expect(facts(page, 'Codex').nth(1)).toHaveText('gpt-5.6-sol');
  current = [{ ...agents[1], ready: true, model: 'gpt-5.6-terra' }];
  await expect(facts(page, 'Codex').nth(1)).toHaveText('gpt-5.6-terra', { timeout: 15_000 });
  await expect(row(page, 'Codex').locator('.agent-state')).toHaveText('Ready');
  await expect(row(page, 'Claude Code')).toHaveCount(0);
});

test('the account menu opens the page from the keyboard, also when sign-in is off', async ({ page }) => {
  await signIn(page, 'operator', () => ({ agents, sign_in_off: true }));
  await page.getByRole('button', { name: 'Your account', exact: true }).focus();
  await page.keyboard.press('Enter');
  const link = page.getByRole('dialog', { name: 'Account menu' }).getByRole('link', { name: 'Agents', exact: true });
  await expect(link).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Agents', level: 1, exact: true })).toBeVisible();
  await expect(page.getByRole('complementary', { name: 'Workspace navigation' }).getByRole('link', { name: 'Settings' })).toHaveAttribute('aria-current', 'page');
  const change = page.getByRole('link', { name: 'Change in AI settings', exact: true });
  for (let presses = 0; presses < 20 && !await change.evaluate((element) => element === document.activeElement); presses++) await page.keyboard.press('Tab');
  await expect(change).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/#settings\/ai-model$/);
});
