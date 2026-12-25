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

**House style: icons and colour.** Read [Factory taste](../../../docs/ux/taste.md) first for the chosen compact density, type, indigo palette, hairlines and radii. On 2026-12-18 the product owner compared three styles side by side (quiet words, icons and colour, big and bold) and chose icons and colour as "the obvious choice". Meaning is carried by icons, status colour, and avatars first; words label only what a picture cannot. On 2026-12-21 the owner added: "icons with words either means the icon is not clear enough or the words is unneccessary". We apply it as: a control shows an icon or words, never both. Section 3a describes the pattern.

Use [the review checklist](references/checklist.md) before you finish any screen change. Sources and the reasoning behind each rule are in [sources](references/sources.md).

## 1. One job per view

- Name the single job of the screen in one short sentence before you design it (for example "approve or send back this result"). Everything on the first phone screen must serve that job.
- One primary action per view. It is the only filled `--action` button. Every other action is secondary (outline or quiet) or lives behind More (`more` icon) or Filter.
- De-emphasise rather than emphasise. Make secondary text `--muted`, smaller, or remove it. Do not add boxes, borders, or bold to make something stand out; take weight away from its neighbours instead. Status colour lives in the chip and icon, never in a tinted card.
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

- Use the shared set in `frontend/src/icons.tsx` (`Icon`, `IconButton`, `IconLink`). Add new glyphs there in the same 24-unit viewBox, 1.6 stroke style at 16px. No emoji, no second icon library.
- Reach for an icon first. If a familiar glyph can say it, show the glyph and drop the word; keep the word in the `label` (tooltip and `aria-label`).
- Icon only: secondary actions (close, back, more, refresh, filter, copy, download, expand, edit, delete of one item in a list that can be undone or confirmed, Send back in a sticky bar next to a labelled primary; add a glyph such as search to the set before using it). `IconButton` gives the `aria-label` and tooltip from `label`; the label is the text the button would otherwise show.
- Never an icon beside words in a button, link, menu item, option or `<summary>`. If the words are needed, the icon adds nothing: drop it. If the icon is clear, drop the words. `frontend/e2e/icon-or-words.spec.ts` checks this and lists each exception with its reason: disclosure and select chevrons, the tick on a chosen option, the search glyph in a search field, the page icons in the sidebar (the owner's own request), faces beside names, and status marks (chips, lane and group headings).
- Words only: primary actions, actions that cannot be undone, menus, page navigation (sidebar, drawer and phone bar), setup, security, and sign-in screens, and dialog bodies.
- Every status has an icon. Lane headings and status chips lead with their status icon, so a person can scan by shape before reading.

## 3a. The icons-and-colour pattern

Use the shared glyphs in `frontend/src/icons.tsx` for these states and actions. Check that file before adding a glyph.

| State | Icon | Colour | Example |
|---|---|---|---|
| Todo | empty circle (`todo`) | `--muted` on `--sunk` | Lane heading icon |
| Needs you (agent asked, needs approval) | speech bubble (`bubble`) | `--warn` on `--warn-tint` in the chip; the card stays neutral | Neutral card with an amber chip and an Answer action |
| Working | partial ring (`progress`) | `--accent` on `--accent-tint` | Lane heading icon; the agent avatar gets a live ring |
| Queued | clock (`clock`) | `--muted` on `--sunk` | Card chip while the request waits for a helper |
| Ready to review | eye (`eye`) | `--accent` on `--accent-tint` | Lane heading icon |
| Done | check in circle (`checkCircle`) | `--ok` on `--ok-tint` | Lane heading icon and card chip |
| Stopped | square (`stop`) | `--ink-soft` on `--hover` | Stopped group heading or chip while stopping |
| Run failed | cross in circle (`failed`) | `--bad` on `--bad-tint` | Run failed group heading |

These eight request states are the only status words. `frontend/src/status.tsx` holds them (`statuses`, `requestStatus`, `jobStatus`, `StatusChip`); every screen that shows a request or run status uses it, and a board card shows a chip only when its state differs from its lane or row group. Lists without lanes keep the chip. Check results are not a status: a card shows them as one small icon (check in circle, cross in circle, or clock) whose accessible name says "All 4 checks passed", "A check failed" or "Not checked"; the review sheet lists the checks.

- **Cards are compact.** Title (one or two lines, weight 500), then one row of chips and avatars. No sentence on a card. The project name and owner are small and muted, the project as plain words and the owner as a face, or hidden on phone.
- **Agents are avatars.** Show agents as rounded squares; a coloured ring shows an agent is working. People are circles with initials. Never a bare letter in a box.
- **Counts are chips.** Numbers (checks, files, +lines −lines) are short chips; an icon may stand beside a bare number, not beside words: green for additions and passes, red for removals and failures, in tabular numbers.
- **Review screens are a short stack of plain rows:** checks, files changed, where it ran ("Sandboxed on your server"). One line each; tap a row for detail.
- **Phone has a bottom bar:** Inbox, Board, New request, Assets and More (drawer), as icons with accessible names. Show one title and a clear current page. Let the last card scroll above the bar. Keep the bar out of the way of editing and review. Show the unread count on Inbox, not a loaded count on the Board. The review actions include a labelled Send back button.

## 4. Colour

- One accent: `--accent` / `--action` indigo for the primary action, links, focus, selection, and live work.
- Status colour is the main way the board speaks: amber for "needs you", green for passed and done, red for failed or destructive, muted grey (clock icon) for waiting or unchecked. Use the tint (`--warn-tint`, `--ok-tint`, `--bad-tint`, `--accent-tint`) as a chip background and the strong colour for its icon and text.
- Status colours mean status only. Never use them for decoration, branding, or emphasis that is not a status.
- Every card stays on neutral `--panel`, including the one that needs the person; its amber chip, icon and lane make it stand out. A selected card gets a 1px indigo border, not a tint.
- Neutral chrome: backgrounds `--paper`, `--panel`, `--sunk`; lines `--line`. No gradients; no shadows beyond `--shadow` for raised surfaces.
- Every colour comes from the tokens at the top of `frontend/src/styles/base.css` (`light-dark()` pairs), so light and dark stay matched. Never rely on colour alone: each coloured state also has its icon and a label in text or `aria-label`. Text contrast at least 4.5:1 in both themes, including text on tints.

## 5. Size and space

- Spacing uses the scale `--space-1` … `--space-12` (4, 8, 12, 16, 24, 32, 48px). Related items 4–8px apart, groups 16–24px, sections 32–48px. More space between groups than within them.
- Size shows importance: one clear title, then body. Use the existing h1–h3 sizes; do not invent new font sizes. Use weight 500 for titles and buttons, 600 for document headings and regular for body text. Keep text at least 14px.
- Reading text stays within about 70 characters per line (`--page-width` 960px for pages, narrower for forms). Boards may use the full width.
- Touch targets at least 44px on phone; on desktop aim for 30px buttons, 32px navigation and 36px list rows. Inputs use 16px text on phone.
- Use tabular numbers for counts and times.

## 5a. Standard controls

- Use `Select` from `frontend/src/select.tsx` with `listboxLabel` for a choice with plain text options. Keep the visible label and matching field ID. The shared control handles arrow keys, typeahead, the selected tick, the phone sheet and native form submission.
- Keep native dates and checkboxes. Use a native checkbox with `role="switch"` only for a setting that saves immediately, not a filter, a selection, or a change that needs Save.
- Use the shared `Tooltip` in `IconButton` and `IconLink`. Keep the accessible name. Show the tip after 400ms on hover, immediately on keyboard focus, and hide it on Escape. Use `Kbd` and the shared shortcut lists in `frontend/src/shortcuts.tsx` for key hints and keyboard help.
- Keep the command menu in `AppShell` aligned with the signed-in user's pages and actions. Ctrl/Command+K works in text fields, but ordinary shortcuts such as ? do not. Respect editor bindings and modal layers.
- Keep personal actions in `AccountMenu` in `frontend/src/app-shell.tsx`. Use the existing non-modal layer inside the sidebar or phone drawer, with native radio segments for Theme. Do not add separate sidebar settings.

## 6. Phone first

- Design at 390px wide first, then widen. No horizontal page scroll; wide content (tables, code) scrolls inside its own box with a visible cue.
- The first screen shows the job and its primary action. On long review screens, keep the primary and secondary action in a sticky bottom bar that respects `env(safe-area-inset-bottom)`.
- Collapse filters, metadata, and history behind one control on phone.
- Disable motion and transitions under `prefers-reduced-motion: reduce`. Fade menus and the toast in over 140 ms and slide sheets and the drawer in over 180 ms. Keep loading rows static and delayed by 300 ms.

## 7. Process

1. Write the screen's one job and list what the user must see to do it. Everything else is a candidate to cut, hide, or move.
2. Sketch or screenshot at 390px and 1280px in light and dark before changing much code. For a visual direction change, show the user mockups first and let them choose.
3. Build with existing tokens, components, and icons. Do not add a new pattern when one exists.
4. Run the [checklist](references/checklist.md) on screenshots, count words on the first phone screen, and fix before review.
5. Keep docs and Playwright expectations in step with changed wording; prefer role- and label-based selectors so icon swaps do not break tests.

## 8. Announcements

Screen readers hear the dashboard through one announcer, `frontend/src/announcer.tsx`: a polite and an assertive region mounted once at the app root, outside every layer. Screens never add `aria-live`, `role="status"` or `role="alert"`; `make frontend-check` fails if they do. Call `announce(text, tone)` at the moment something happens, or `useAnnounce` for a message held in state.

- The result of the person's own action: success is polite; failure is assertive and says the reason and the next step. Words said twice are read twice.
- Background changes are polite, one message per change, and never for timers or polling ticks. The first load is not news.
- Inline errors and status text stay plain visible text, marked `data-message="error"` or `data-message="note"` for styling and tests. A message that takes focus is read from there and is not announced again.
- A field error is tied to its field with `aria-describedby` and `aria-invalid`, and announced once.
- Loading is announced only when it lasts about a second, and when it fails.
