---
name: ui-design
description: >-
  Use when designing, changing, or reviewing any Factory dashboard screen
  (frontend/src). Makes pages calm and focused: one job per view, few words,
  meaning carried by icons, colour, size, and space. Not for backend-only work.
version: 1.3.0
author: Anson Lee
license: MIT
---

# Factory UI design

Factory's dashboard should feel like a calm, Linear-like workspace where people assign work to agents and approve the results. The most common failure is too much: too many words, too many sections, too many equal-weight buttons. Each rule below removes something. When in doubt, remove.

[Factory taste](../../../docs/ux/taste.md) says how Factory looks: colours, widths, sizes, buttons and their states, what is never done and what is left out on purpose. This skill says how to work. Where they disagree, taste.md wins, and `frontend/src/styles/base.css` and `buttons.css` win over both; fix the text in the same pull request. Run the [review checklist](references/checklist.md) before you finish a screen change. [Sources](references/sources.md) give the reasoning.

## 1. One job per view

- Name the screen's single job in one short sentence before you design it (for example "approve or send back this result"). Everything on the first phone screen serves that job.
- Use the buttons as taste.md sets them: blue words in the page bar to create, at most one solid blue decision per view or dialog, grey for the rest. Waiting is `aria-busy`.
- De-emphasise rather than emphasise: make secondary text `--muted` or smaller, or remove it. Do not add boxes, borders or bold; take weight from the neighbours.
- Borders, dividers, numbers and labels must carry information.
- Hide what is empty. An empty section, heading or list does not render; an empty main list has one short line and one action.
- At most two levels of disclosure (screen, then one panel or `<details>`). Rare options sit behind one clearly named control.

## 2. Words

These budgets are Factory's own. Exceed one only with a reason in the PR.

| Element | Budget |
|---|---|
| Page or section heading | 1-4 words |
| Button or menu item | 1-3 words, starts with a verb ("Assign", "Send back", "Open PR #12") |
| Helper text under a field | none; if unavoidable one line of 12 words or fewer |
| Status chip | 1-3 words |
| Empty state | one line plus one action |
| Error | what happened, then the next step, one sentence each; no apology |
| Words on the first phone screen (not user content) | about 40 |

- Front-load the key word ("Checks passed"). Say it once: if an icon, chip colour or heading says it, delete the sentence.
- Plain words; "pull request" only where the reader acts on one. Sentence case.
- One name per action through the whole flow. Product words: Assign, Send back, Approve, Ticket, Notes, Goal, User.
- Explanations, promises and safety notes are said once, on the screen where they matter, not on every card.

## 3. Icons

- Use the set in `frontend/src/icons.tsx` (`Icon`, `IconButton`, `IconLink`). New glyphs go there in the same 24-unit viewBox, rounded (about 3 to 4 units on an outer box, 1.5 to 2 on a small part, no sharp angle).
- The owner on 2026-12-21: "icons with words either means the icon is not clear enough or the words is unneccessary". A control shows an icon or words, never both. `frontend/e2e/icon-or-words.spec.ts` checks this and lists each exception with its reason.
- Icon only: close, back, more, refresh, filter, copy, Download beside other actions, expand, edit, and delete of one item that can be undone. `IconButton` takes the `label` for the tooltip and `aria-label`.
- Words only: the decision, actions that cannot be undone, Cancel, Send back, menus, setup, security and sign-in, dialog bodies.
- Every status has an icon, from `frontend/src/ticket-status.ts` (the eight states, their icons and tones). A board card shows a chip only when its state differs from its lane. Check results are one small icon whose accessible name says "All 4 checks passed", "A check failed" or "Not checked"; the review sheet lists them.
- A board card opens the ticket. Keep decision buttons inside the ticket, even on hover. Give the title at most two lines, then show the reason or question if there is one. Below, keep one row: project mark and name left, check, time or due date and face right. Shorten the name with an ellipsis before leaving only the mark. Keep faces aligned when tools appear.
- Review screens show the product (checks and links beside the decision, then pages and previews); without a link, plain file names. Code review is the host's.

## 4. Colour and space

- Colours, sizes, radii and type come from the tokens in base.css; spacing from `--space-1` to `--space-12`: related items 4-8px apart, groups 16-24px, sections 32-48px.
- Use `Page` from `frontend/src/page.tsx` and set only `--page-max`.

## 5. Standard controls

Use `Select` (`frontend/src/select.tsx`, with `listboxLabel`), native dates and checkboxes, `Tooltip` through `IconButton` and `IconLink`, `Kbd` with `frontend/src/shortcuts.tsx` for key hints, the command menu in `AppShell` and `AccountMenu` in `frontend/src/app-shell.tsx`. A `role="switch"` is only for a setting that saves at once. Keep the visible label and matching field ID.

## 6. Phone first

- Design at 390px wide first, then widen. No horizontal page scroll; wide content (tables, code) scrolls in its own box with a visible cue.
- The first screen shows the job and its main action. On long review screens the main and secondary action sit in a sticky bottom bar inside `env(safe-area-inset-bottom)`.
- Collapse filters, metadata and history behind one control.
- Loading rows are static and delayed by 300 ms. Under `prefers-reduced-motion: reduce` nothing travels, and a drag still follows the pointer. Move things through `frontend/src/motion.ts`, by the Motion rule in `docs/ux/taste.md`.

## 7. Process

**Stop first.** Do not change `frontend/src` for something people see or do until its design is written down: an [issue](../../../CONTRIBUTING.md#issues) that is ready to build, or for a small change one picture and one check in the plan. If it is missing, write it before the code. If the build shows that the design does not work, change the issue or plan first.

For a feature, first show the value to the user with alternative mock-ups and agree on one. Its issue holds the user stories, how it feels to use, and the picked mock-up (pictures, a film when something moves, and the design file). Next build the screens with sample data and write the [user journeys](../../../frontend/journeys) as executable scenarios. Specify the data and actions each screen needs. Then build the server and connect the screens. Finally [run the journeys](../../../CONTRIBUTING.md#making-a-feature) against the real app to prove the user can reach the intended outcome.

1. Write the screen's one job and what the user must see to do it. Everything else is a candidate to cut, hide or move. Then walk the way there: how the person finds the screen, each press, what answers at once, the way back after a failure, and the likely next step. Cut a step before you style it.
2. Check the four layouts and both themes (taste.md), including a short Safari window (1133x665) and a turn with the keyboard open. For a visual direction change, show mockups first and let the owner choose.
3. If the issue has a design file, open it, not only its pictures, and read its values with [the check for drawings](https://github.com/leehosanganson/dotfiles/blob/main/ai/.config/ai/skills/design-mockup/references/openpencil.md#check-the-drawing-and-read-its-values). Build with existing tokens, components and icons; do not paste a size or colour from the drawing. A part that is new for the app becomes a shared component, with a sample in `frontend/library.tsx` in the same pull request.
4. Show the state, sample data, window size and theme of the mock-up in the running app, and put both side by side. Repair each difference or write down why it stays. Then measure: pictures hide a few pixels, so a browser test checks each row of the issue's **Sizes** with `expectSizes` and `expectGap` (`frontend/e2e/sizes.ts`). Run the checklist on screenshots, count the words on the first phone screen, and fix before review. Keep the final pictures and a short video of each step that moves: the pull request needs them as [evidence for each requirement](../../../CONTRIBUTING.md#pull-requests).
5. Give each check of the issue or plan a test that stays, or the reason why no test can, by [Every requirement keeps a test](../../../CONTRIBUTING.md#every-requirement-keeps-a-test), and see a new test fail without the change.
6. Search `docs/`, this skill and nearby comments for words that describe the old look or behaviour, and update them in the same pull request. Keep Playwright expectations in step; prefer role and label selectors so icon swaps do not break tests.

## 8. Announcements

Screen readers hear the dashboard through one announcer, `frontend/src/announcer.tsx`: a polite and an assertive region mounted once at the app root, outside every layer. While a native dialog is open they move into the one on top, because it hides everything else from screen readers. Screens never add `aria-live`, `role="status"` or `role="alert"`; `make frontend-check` fails if they do. Call `announce(text, tone)` when something happens, or `useAnnounce` for a message held in state.

- The result of the person's own action: success is polite; failure is assertive and says the reason and the next step. Words said twice are read twice.
- Background changes are polite, one message per change, never for timers or polling ticks. The first load is not news.
- Inline errors and status text stay visible, marked `data-message="error"` or `data-message="note"`. A message that takes focus is not announced again.
- A field error is tied to its field with `aria-describedby` and `aria-invalid`, and announced once.
- Loading is announced only when it lasts about a second, and when it fails.
