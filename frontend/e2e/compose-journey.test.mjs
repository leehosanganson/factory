import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, writeFile, readFile, chmod, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { execFile } from 'node:child_process';
import { journeyConfig } from './compose-journey.mjs';

const env = { FACTORY_TEST_ORIGIN: 'https://localhost:8446', FACTORY_TEST_STORAGE_STATE: '/tmp/beta-session.json', FACTORY_TEST_EVIDENCE: '/tmp/beta-journey', FACTORY_TEST_TASK: 'Add validation', FACTORY_TEST_FOLLOWUP: 'Add a check', FACTORY_TEST_PROVIDER: 'fixture' };
test('requires a loopback target and explicit evidence classification before submission', () => {
  assert.equal(journeyConfig(env).provider, 'fixture');
  assert.throws(() => journeyConfig({ ...env, FACTORY_TEST_ORIGIN: 'https://example.org' }), /loopback/);
  assert.throws(() => journeyConfig({ ...env, FACTORY_TEST_PROVIDER: 'real' }), /AUTHORIZATION/);
  assert.throws(() => journeyConfig({ ...env, FACTORY_TEST_ORIGIN: 'https://localhost:8446/?secret=x' }), /origin/);
  assert.throws(() => journeyConfig({ ...env, FACTORY_TEST_TASK: '' }), /TASK/);
});

test('rejects public session files and records browser launch failure', async () => {
  const root = await mkdtemp(join(tmpdir(), 'factory-collector-guard-'));
  const state = join(root, 'state.json');
  const options = { env: { ...process.env, ...env, FACTORY_TEST_STORAGE_STATE: state, FACTORY_TEST_EVIDENCE: root, PLAYWRIGHT_CHROMIUM_EXECUTABLE: join(root, 'missing-browser') } };
  try {
    await writeFile(state, '{}', { mode: 0o644 });
    await assert.rejects(promisify(execFile)(process.execPath, ['e2e/compose-journey.mjs'], options), /session file must be private/);
    await chmod(state, 0o600);
    await assert.rejects(promisify(execFile)(process.execPath, ['e2e/compose-journey.mjs'], options), /executable|launch/i);
    const result = JSON.parse(await readFile(join(root, 'journey.json'), 'utf8'));
    assert.equal(result.status, 'failed');
    assert.match(result.error, /executable|launch/i);
  } finally { await rm(root, { recursive: true, force: true }); }
});
