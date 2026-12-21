import { expect, test } from './fixture.js';
import { faceInitials } from '../src/face-initials.js';

// Every face shows at most two letters, so names that look alike still read apart and nothing overflows the circle.
const cases: [string, string][] = [
  ['Mira Chen', 'MC'],
  ['Claude Code', 'CC'],
  ['Codex', 'CX'],
  ['Pi', 'PI'],
  ['OpenCode', 'OC'],
  ['  mira   chen  ', 'MC'],
  ['Ana María López', 'AM'],
  ['Émile Zola', 'ÉZ'],
  ['李雷', '李雷'],
  ['mira.chen@example.com', 'MC'],
  ['mira@example.com', 'MA'],
  ['Q', 'Q'],
  ['', ''],
  ['   ', ''],
];

for (const [name, initials] of cases) {
  test(`face for ${JSON.stringify(name)} is ${JSON.stringify(initials)}`, () => {
    expect(faceInitials(name)).toBe(initials);
    expect(Array.from(faceInitials(name)).length).toBeLessThanOrEqual(2);
  });
}
