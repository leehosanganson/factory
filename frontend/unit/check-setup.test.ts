import assert from 'node:assert/strict';
import { test } from 'node:test';
import { displayedCheck, programLabel, setupNeed, type CheckSetup } from '../src/check-setup.ts';

const setup: CheckSetup = { program: 'cmp', environment: 'sandbox' };
const failed = { name: 'tests', outcome: 'failed', setup, output: 'cmp: command not found' };

test('the display distinguishes setup without changing verification evidence', () => {
  for (const outcome of ['failed', 'not_completed']) {
    const check = { ...failed, outcome };
    assert.deepEqual(displayedCheck(check), { ...failed, outcome: 'setup' });
    assert.equal(check.outcome, outcome);
    assert.equal(displayedCheck({ ...check, setup: { ...setup, mixed: true } }).outcome, 'failed');
  }
});

test('unconfirmed output, even if truncated, cannot diagnose setup', () => {
  const check = { ...failed, setup: undefined, output_truncated: true };
  assert.deepEqual(displayedCheck(check), check);
  assert.equal(displayedCheck({ ...check, outcome: 'not_completed', output: undefined }).outcome, 'not_completed');
});

test('skipped, canceled and passing checks do not report setup', () => {
  for (const outcome of ['skipped', 'canceled', 'passed', 'not_run']) {
    assert.equal(displayedCheck({ ...failed, outcome }).setup, undefined);
  }
  assert.equal(displayedCheck({ ...failed, outcome: 'not_completed', detail: 'Check skipped.' }).setup, undefined);
});

test('versions must come as a pair, or both be absent for a missing program', () => {
  for (const partial of [{ installed: '1.26.11' }, { minimum: '1.26.12' }, { program: '' }]) {
    assert.equal(displayedCheck({ ...failed, setup: { ...setup, ...partial } }).outcome, 'failed');
  }
  assert.equal(setupNeed(setup), 'Missing');
  const older = { ...setup, program: 'go', installed: '1.26.11', minimum: '1.26.12' };
  assert.equal(programLabel(older), 'Go 1.26.11');
  assert.equal(setupNeed(older), 'Needs 1.26.12 or later');
});
