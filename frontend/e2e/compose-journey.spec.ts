import { test, expect } from '@playwright/test';
import { readFile, mkdtemp, chmod, unlink } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';

test('journey collector submits and follows up through visible controls @core', async ({ page }, info) => {
  test.setTimeout(100_000);
  const runtime = JSON.parse(await readFile(info.config.metadata.dashboardRuntimeFile, 'utf8'));
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
  const evidence = await mkdtemp(join(tmpdir(), 'factory-journey-fixture-'));
  const state = join(evidence, 'private-session.json');
  await page.context().storageState({ path: state });
  await chmod(state, 0o600);
  try {
  await promisify(execFile)(process.execPath, ['e2e/compose-journey.mjs'], {
    timeout: 90_000,
    env: { ...process.env, FACTORY_TEST_ORIGIN: runtime.url, FACTORY_TEST_STORAGE_STATE: state, FACTORY_TEST_EVIDENCE: evidence, FACTORY_TEST_PROVIDER: 'fixture', FACTORY_TEST_REPOSITORY: 'fixture', FACTORY_TEST_TASK: 'Change RELEASE_LABEL in release.py from draft to ready.', FACTORY_TEST_FOLLOWUP: 'Change RELEASE_LABEL in release.py from draft to ready.' },
  });
  } finally { await unlink(state); }
  const result = JSON.parse(await readFile(join(evidence, 'journey.json'), 'utf8'));
  expect(result.status).toBe('ui-journey-passed');
  expect(result.provider).toBe('fixture');
  expect(result.followupJob).not.toBe(result.firstJob);
});
