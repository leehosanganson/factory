import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

const script = resolve(import.meta.dirname, 'changed-tests.mjs');
const spec = "import { test } from './fixture.js';\nconst word = 'a';\n\ntest('one', () => {\n  use(word);\n});\n\nfor (const size of [1, 2]) test(`two ${size}`, () => {\n  use(size);\n});\n";

// picked says which tests the script names after `change` was made to a folder with two spec files.
function picked(t, change) {
  const root = mkdtempSync(join(tmpdir(), 'changed-tests-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const git = (...args) => execFileSync('git', ['-c', 'user.name=Test', '-c', 'user.email=test@example.com', '-c', 'commit.gpgsign=false', ...args], { cwd: root, encoding: 'utf8' });
  const folder = join(root, 'frontend');
  const write = (name, text) => writeFileSync(join(folder, 'e2e', name), text);
  mkdirSync(join(folder, 'e2e'), { recursive: true });
  git('init', '--quiet');
  write('a.spec.ts', spec);
  write('b.spec.ts', spec);
  git('add', '.');
  git('commit', '--quiet', '--no-verify', '-m', 'before');
  const before = git('rev-parse', 'HEAD').trim();
  change(write, join(folder, 'e2e'));
  git('add', '.');
  git('commit', '--quiet', '--no-verify', '--allow-empty', '-m', 'after');
  const { status, stdout } = spawnSync('node', [script, before], { cwd: folder, encoding: 'utf8' });
  return { status, tests: stdout.split('\n').filter(Boolean) };
}
const ok = (...tests) => ({ status: 0, tests });

test('nothing changed names no test', (t) => assert.deepEqual(picked(t, () => {}), ok()));
test('a changed line names the test it stands in', (t) => assert.deepEqual(picked(t, (write) => write('a.spec.ts', spec.replace('use(word)', 'use(word, 2)'))), ok('e2e/a.spec.ts:4')));
test('a line taken out names the test it stood in', (t) => assert.deepEqual(picked(t, (write) => write('a.spec.ts', spec.replace('  use(size);\n', ''))), ok('e2e/a.spec.ts:8')));
test('a changed helper above the tests names no test', (t) => assert.deepEqual(picked(t, (write) => write('a.spec.ts', spec.replace("'a'", "'b'"))), ok()));
test('a new file names all its tests', (t) => assert.deepEqual(picked(t, (write) => write('c.spec.ts', spec)), ok('e2e/c.spec.ts:4', 'e2e/c.spec.ts:8')));
test('a deleted file names no test', (t) => assert.deepEqual(picked(t, (_, folder) => rmSync(join(folder, 'a.spec.ts'))), ok()));
test('a renamed file runs under its new name', (t) => assert.deepEqual(picked(t, (_, folder) => renameSync(join(folder, 'a.spec.ts'), join(folder, 'c.spec.ts'))), ok('e2e/c.spec.ts:4', 'e2e/c.spec.ts:8')));
test('files that need their own server are left out', (t) => assert.deepEqual(picked(t, (write) => write('sso.spec.ts', spec)), ok()));
test('a name the shell could read as a command stops the check', (t) => assert.notEqual(picked(t, (write) => write('a;echo hello;.spec.ts', spec)).status, 0));
