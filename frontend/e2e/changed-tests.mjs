// Prints the browser tests that a pull request adds or changes, as `file:line` for Playwright, one per line.
// Use: node e2e/changed-tests.mjs <base commit>
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

const diff = execFileSync('git', ['diff', '--relative', '--unified=0', '--no-ext-diff', '--no-color', '--diff-filter=d', `${process.argv[2]}...HEAD`, '--', 'e2e/*.spec.ts'], { encoding: 'utf8', maxBuffer: 1 << 28 });
const found = new Set();
let file = '';
let starts = [];
for (const line of diff.split('\n')) {
  if (line.startsWith('+++ b/')) {
    file = line.slice(6);
    starts = readFileSync(file, 'utf8').split('\n').flatMap((text, index) => /(^|[^.\w])test\(/.test(text) ? [index + 1] : []);
  }
  const hunk = /^@@ \S+ \+(\d+)(?:,(\d+))? @@/.exec(line);
  if (!hunk) continue;
  const first = Number(hunk[1]);
  const last = first + Math.max(Number(hunk[2] ?? 1) - 1, 0);
  // The test a change stands in starts at or before it. Imports and helpers above the first test pick no test.
  for (const [index, start] of starts.entries()) if (start <= last && (starts[index + 1] ?? Infinity) > first) found.add(`${file}:${start}`);
}
console.log([...found].join('\n'));
