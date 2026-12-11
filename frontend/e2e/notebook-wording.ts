import { expect } from '@playwright/test';
import type { Page } from '@playwright/test';

// The words a notebook screen must never show, from the notebook wording rules. Each is matched as a
// whole word in the common inflected forms, so "digital" or "different" is not a hit, but "branches"
// or "reverted" is. The text checked is what a person can read or hear: visible text, and the labels,
// titles, placeholders and alternative text the page exposes to assistive technology.
const bannedPatterns: RegExp[] = [
  /\bask factory\b/i,
  /\bchat(s|ted|ting)?\b/i,
  /\bassistants?\b/i,
  /\brepositor(y|ies)\b/i,
  /\bbranch(es|ed|ing)?\b/i,
  /\bcommit(s|ted|ting)?\b/i,
  /\bmerg(e|es|ed|ing)\b/i,
  /\bconflict(s|ed|ing)?\b/i,
  /\brevert(s|ed|ing)?\b/i,
  /\bdiffs?\b/i,
  /\bgit\b/i,
  /\bversion control\b/i,
  /\bpull requests?\b/i,
];

// expectNoBannedNotebookWords waits for the notebook screen to settle, then fails with each banned word
// found in the readable text or labels of the page.
export async function expectNoBannedNotebookWords(page: Page) {
  await expect(page.getByRole('status').filter({ hasText: /^Loading/ })).toHaveCount(0);
  const readable = await page.evaluate(() => {
    const parts = [document.body.innerText];
    for (const element of Array.from(document.querySelectorAll('*'))) {
      for (const name of ['aria-label', 'aria-describedby', 'title', 'placeholder', 'alt']) {
        const value = element.getAttribute(name);
        if (value) parts.push(value);
      }
      if (element instanceof HTMLSelectElement) {
        parts.push(...Array.from(element.options).map((option) => option.label));
      }
    }
    return parts.join('\n');
  });
  const found = bannedPatterns.flatMap((pattern) => readable.match(new RegExp(pattern.source, 'gi')) ?? []);
  expect(found, 'banned wording on a notebook screen').toEqual([]);
}
