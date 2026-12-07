import { test, expect } from '@playwright/test';
import { readFileSync, writeFileSync } from 'node:fs';
import { runJourney } from '../e2e/compose-journey.mjs';

test('real-model Thread survives reload and accepts a follow-up', async ({ page, context }) => {
  test.setTimeout(420_000);
  test.skip(process.env.FACTORY_TEST_LIVE_AUTHORIZATION !== 'approved', 'Requires explicit live-model authorization');
  const input = JSON.parse(readFileSync('/run/browser-input/account.json', 'utf8'));
  let operation = 'sign in';
  try {
    await page.goto('/ui');
    await page.getByLabel('Username', { exact: true }).fill('test-operator');
    await page.getByLabel('Password', { exact: true }).fill(input.password);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
    operation = 'save private browser session';
    const state = '/run/browser-state/journey.json';
    writeFileSync(state, JSON.stringify(await context.storageState()), { mode: 0o600, flag: 'wx' });
    operation = 'submit task, reload, and follow up';
    await runJourney({
      origin: 'https://localhost', provider: 'real', state,
      evidence: '/evidence/journey', repository: 'local',
      task: 'Change label.txt from draft to ready. Change no other files. Do not access network or publish anything.',
      followup: 'Change label.txt from ready to verified. Change no other files. Do not access network or publish anything.',
    });
  } catch {
    throw new Error(`Live journey failed during ${operation}; inspect private evidence.`);
  }
});
