// Prints the browser tests that a pull request adds or changes, as `file:line` for Playwright, one per line.
// Use: node e2e/changed-tests.mjs <base commit>
// Leaves out the files that only `npm run test:e2e:accounts` runs: they need a server set up for them.
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

const git = (...args) => execFileSync('git', args, { encoding: 'utf8', maxBuffer: 1 << 28 });
const base = `${process.argv[2]}...HEAD`;
const accounts = /^e2e\/(teammate-accounts|two-step|sso|invite-links)\.spec\.ts$/;
const files = git('diff', '--relative', '--name-only', '-z', '--diff-filter=d', base, '--', 'e2e/*.spec.ts').split('\0').filter(Boolean);
for (const file of files) {
  // The names become part of a shell command.
  if (!/^e2e\/[\w./-]+$/.test(file)) throw new Error(`Name the file with letters, digits, dots and dashes only: ${JSON.stringify(file)}`);
  if (accounts.test(file)) continue;
  const starts = readFileSync(file, 'utf8').split('\n').flatMap((text, index) => /(^|[^.\w])test\(/.test(text) ? [index + 1] : []);
  const found = new Set();
  // Git compares this file alone, so a renamed file counts as new and all its tests run.
  for (const [, from, count] of git('diff', '--relative', '--unified=0', '--no-ext-diff', '--no-color', base, '--', file).matchAll(/^@@ \S+ \+(\d+)(?:,(\d+))? @@/gm)) {
    const first = Number(from);
    const last = first + Math.max(Number(count ?? 1) - 1, 0);
    // The test a change stands in starts at or before it. Imports and helpers above the first test pick no test.
    for (const [index, start] of starts.entries()) if (start <= last && (starts[index + 1] ?? Infinity) > first) found.add(start);
  }
  for (const start of found) console.log(`${file}:${start}`);
}
