import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import test from 'node:test';

const projects = ['../package.json', '../../e2e/package.json', '../../agent-tools/package.json'].map(path => new URL(path, import.meta.url));

test('the three projects use one version of pnpm, and each has its lock file', () => {
  const [web, ...others] = projects.map(path => JSON.parse(readFileSync(path, 'utf8')) as { packageManager: string; engines: object });
  assert.match(web.packageManager, /^pnpm@\d+\.\d+\.\d+$/);
  for (const other of others) assert.deepEqual([other.packageManager, other.engines], [web.packageManager, web.engines]);
  for (const path of projects) {
    assert.ok(existsSync(new URL('pnpm-lock.yaml', path)), `${path} has no pnpm-lock.yaml`);
    assert.ok(!existsSync(new URL('package-lock.json', path)), `${path} has a lock file of npm`);
  }
});
