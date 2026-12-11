import { expect } from '@playwright/test';
import type { Page } from '@playwright/test';

// The words a notebook screen must never show, from the notebook wording rules. Each is matched as
// a whole word, so "digital" or "chatbot" is not a hit. Only text a person can see is scanned.
const bannedWords = [
  'Ask Factory',
  'chat',
  'assistant',
  'repository',
  'branch',
  'commit',
  'merge',
  'conflict',
  'revert',
  'diff',
  'git',
  'version control',
  'pull request',
];

const bannedPattern = new RegExp(`\\b(${bannedWords.map((word) => word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})\\b`, 'gi');

// expectNoBannedNotebookWords fails with each banned word found in the visible text of the page.
export async function expectNoBannedNotebookWords(page: Page) {
  const visible = await page.evaluate(() => document.body.innerText);
  const found = [...visible.matchAll(bannedPattern)].map((match) => match[0]);
  expect(found, 'banned wording on a notebook screen').toEqual([]);
}
