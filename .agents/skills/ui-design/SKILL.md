---
name: ui-design
description: >-
  Use when designing, changing, or reviewing any Factory dashboard screen
  (frontend/src). Makes pages calm and focused: one job per view, few words,
  meaning carried by icons, colour, size, and space. Not for backend-only work.
version: 1.0.0
author: Anson Lee
license: MIT
---

# Factory UI design

Factory's dashboard should feel like a calm, Linear-like workspace where people assign work to agents and approve the results. The most common failure is too much: too many words, too many sections, too many equal-weight buttons. Each rule below removes something. When in doubt, remove.

Use [the review checklist](references/checklist.md) before you finish any screen change. Sources and the reasoning behind each rule are in [sources](references/sources.md).

## 1. One job per view

- Name the single job of the screen in one short sentence before you design it (for example "approve or send back this result"). Everything on the first phone screen must serve that job.
- One primary action per view. It is the only filled `--action` button. Every other action is secondary (outline or quiet) or lives behind More (`more` icon) or Filter.
- De-emphasise rather than emphasise. Make secondary text `--muted`, smaller, or remove it. Do not add boxes, borders, or bold to make something stand out; take weight away from its neighbours instead.
- Borders, dividers, numbers, and labels must carry information. If removing one loses nothing, remove it.
- Hide what is empty. An empty section, heading, or list does not render; show one empty state only for the screen's main list.
- At most two levels of disclosure (screen, then one panel or `<details>`). Put rare options behind one clearly named link, not scattered toggles.

## 2. Words

These budgets are Factory's own rules, not industry numbers. Exceed one only with a reason in the PR.

| Element | Budget |
|---|---|
| Page or section heading | 1–4 words |
| Button or menu item | 1–3 words, starts with a verb ("Assign", "Send back", "Open PR #12") |
| Helper text under a field | one line, 12 words or fewer; prefer none |
| Status chip | 1–3 words |
| Empty state | one line plus one action |
| Error | what happened and the next step, one sentence each; no apology |
| Words visible on the first phone screen (excluding user content such as titles and the agent's question) | about 40 |

- Front-load: the key word comes first ("Checks passed", not "All of the checks have passed").
- Say it once. If the icon, chip colour, or heading already says it, delete the sentence.
- Plain words. No jargon a non-developer would not know; write "pull request" only where the reader acts on one.
- Keep one name per action through the whole flow. Product words: Assign, Send back, Approve, Request, Notebook, Goal, Teammate. Never "summon".
- Explanations, promises, and safety notes are said once, on the screen where they matter (setup, sign-in, review), not repeated on every card.
- Use sentence case for headings and buttons.

## 3. Icons

- Use the shared set in `frontend/src/icons.tsx` (`Icon`, `IconButton`, `IconLink`). Add new glyphs there in the same 24-unit viewBox, 1.7 stroke style. No emoji, no second icon library.
- Icon only: universal secondary actions (close, back, more, refresh, filter, copy, download, expand, edit, delete in a list; add a glyph such as search to the set before using it). `IconButton` gives the `aria-label` and tooltip from `label`; the label is the text the button would otherwise show.
- Icon plus word: consequential actions (Assign, Send back, Approve, Stop, Save, Discard) and anything a new user could misread.
- Words only: setup, security, and sign-in screens, and dialog bodies.
- An icon replaces a word; it does not decorate one. Do not put an icon next to a heading unless it is the page's navigation icon.

## 4. Colour

- One accent: `--accent` / `--action` blue. Use it for the primary action, links, focus, the selected item, and live "working" state. Nothing else is blue.
- Status colours mean status only: `--ok` done or passed, `--warn` waiting on a person or a risk, `--bad` failed or destructive. Never use them for decoration or emphasis.
- Let colour carry meaning words would otherwise carry: a red dot plus "Check failed" beats a sentence about the check.
- Neutral chrome: backgrounds `--paper`, `--panel`, `--sunk`; lines `--line`. No gradients, tints, or shadows beyond `--shadow` for raised surfaces.
- Every colour comes from the tokens at the top of `frontend/src/style.css` (`light-dark()` pairs), so light and dark stay matched. Text contrast at least 4.5:1 in both themes; never grey text on a tinted background.

## 5. Size and space

- Spacing uses the scale `--space-1` … `--space-12` (4, 8, 12, 16, 24, 32, 48px). Related items 4–8px apart, groups 16–24px, sections 32–48px. More space between groups than within them.
- Size shows importance: one clear title, then body. Use the existing h1–h3 sizes; do not invent new font sizes. Use weight 600 for headings and the item title, regular for the rest.
- Reading text stays within about 70 characters per line (`--page-width` 960px for pages, narrower for forms). Boards may use the full width.
- Touch targets at least 44px on phone; at least 24px on desktop, 44px for primary controls everywhere. Inputs use 16px text on phone.
- Use tabular numbers for counts and times.

## 6. Phone first

- Design at 390px wide first, then widen. No horizontal page scroll; wide content (tables, code) scrolls inside its own box with a visible cue.
- The first screen shows the job and its primary action. On long review screens, keep the primary and secondary action in a sticky bottom bar that respects `env(safe-area-inset-bottom)`.
- Collapse filters, metadata, and history behind one control on phone.
- Respect `prefers-reduced-motion`; animate only in response to a user action or a live state change, using `--dur` and `--ease`.

## 7. Process

1. Write the screen's one job and list what the user must see to do it. Everything else is a candidate to cut, hide, or move.
2. Sketch or screenshot at 390px and 1280px in light and dark before changing much code. For a visual direction change, show the user mockups first and let them choose.
3. Build with existing tokens, components, and icons. Do not add a new pattern when one exists.
4. Run the [checklist](references/checklist.md) on screenshots, count words on the first phone screen, and fix before review.
5. Keep docs and Playwright expectations in step with changed wording; prefer role- and label-based selectors so icon swaps do not break tests.
