import { expect } from '@playwright/test';
import type { Page } from '@playwright/test';

// The words a notebook screen must never show, from the notebook wording rules. Each is matched as a
// whole word in the common inflected forms, so "digital" or "different" is not a hit, but "branches"
// or "reverted" is. The text checked is what a person can read or hear: visible text, and the labels,
// titles, placeholders and alternative text the page exposes to assistive technology.
const bannedPatterns: RegExp[] = [
  /\bask(s|ed|ing)?[\s-]+(factory|(the[\s-]+|an[\s-]+)?agents?|for changes|several)\b/i,
  /\bchat(s|ted|ting|bot|bots)?\b/i,
  /\bassistants?\b/i,
  /\brepositor(y|ies)\b/i,
  /\bbranch(es|ed|ing)?\b/i,
  /\bcommit(s|ted|ting)?\b/i,
  /\bmerg(e|es|ed|ing)\b/i,
  /\bconflict(s|ed|ing)?\b/i,
  /\brevert(s|ed|ing)?\b/i,
  /\bdiffs?\b/i,
  /\bgit\b/i,
  /\bversion[\s-]control\b/i,
  /\bpull[\s-]requests?\b/i,
];

// expectNoBannedNotebookWords waits for the notebook screen to settle, then fails with each banned word
// found in the readable text or labels of the page. A scope is a CSS selector for one region, such as a
// notebook job's request review; without one the whole page is checked.
export async function expectNoBannedNotebookWords(page: Page, scope?: string) {
  const area = scope ?? '.notebook-page';
  // The screen has loaded when its main heading is shown and no loading message remains.
  await expect(page.locator(`${area} h1, ${area} h2`).first()).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: /^Loading/ })).toHaveCount(0);
  const readable = await page.evaluate((selector) => {
    const root = selector ? document.querySelector(selector) : document.body;
    if (!root) return `missing scope ${selector}`;
    const parts = [root instanceof HTMLElement ? root.innerText : root.textContent ?? ''];
    for (const element of [root, ...Array.from(root.querySelectorAll('*'))]) {
      for (const name of ['aria-label', 'title', 'placeholder', 'alt']) {
        const value = element.getAttribute(name);
        if (value) parts.push(value);
      }
      // A label or description is read through the text of the elements its ids name.
      for (const name of ['aria-labelledby', 'aria-describedby']) {
        for (const id of (element.getAttribute(name) ?? '').split(/\s+/).filter(Boolean)) {
          parts.push(document.getElementById(id)?.textContent ?? '');
        }
      }
      if (element instanceof HTMLSelectElement) {
        parts.push(...Array.from(element.options).map((option) => option.label));
      }
    }
    return parts.join('\n');
  }, scope ?? '');
  const found = bannedPatterns.flatMap((pattern) => readable.match(new RegExp(pattern.source, 'gi')) ?? []);
  expect(found, 'banned wording on a notebook screen').toEqual([]);
}
