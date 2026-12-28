import { test } from 'node:test';
import { expect } from '@playwright/test';
import { agentMarks, faceInitials } from '../src/face-initials.ts';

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

const marks = (...agents: [string, string?][]) => [...agentMarks(agents.map(([label, initials]) => ({ label, initials }))).values()];

test('agents keep the usual letters while they differ', () => {
  expect(marks(['Claude Code'], ['Codex'], ['Product'])).toEqual(['CC', 'CO', 'PR']);
});

test('an agent never gets letters another agent has', () => {
  // The ones the admin chose win, wherever that agent is in the list.
  expect(marks(['Toast', 'TO'], ['Tomato'])).toEqual(['TO', 'TM']);
  expect(agentMarks([{ label: 'Codex' }, { label: 'Reviewer', initials: 'CO' }]).get('Codex')).toBe('CD');
  const same = marks(['Aa'], ['aA'], ['AA'], ['A']);
  expect(new Set(same).size).toBe(4);
  for (const mark of same) expect(Array.from(mark).length).toBeLessThanOrEqual(2);
});
