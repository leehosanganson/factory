# UI review checklist

Check each item on screenshots at 390px and 1280px, in light and dark. A "no" is a finding to fix or to justify in the PR.

## Focus

1. Can you name the screen's one job in one sentence, and does the first phone screen serve only that job?
2. Is there exactly one primary action in view: the tinted text button in the page's bar, or one filled button in a sheet, form or ticket?
3. Are empty sections, headings, and lists hidden?
4. Does every border, divider, box, and label carry information?
5. Are rare options behind one named control, with at most two levels of disclosure?

## Words

6. Are headings 1–4 words and buttons 1–3 words, in sentence case, starting with a verb?
7. Are there about 40 or fewer interface words on the first phone screen, not counting user content?
8. Is each fact said once, and not repeated by text next to an icon, chip, or heading that already says it?
9. Do errors say what happened and the next step, with no apology?
10. Are product words used consistently (Assign, Send back, Approve), and is "summon" absent?

## Icons, colour, size

11. Does every icon-only control use `IconButton` or `IconLink` with a clear `label`, and is it a secondary action (not the one primary action or one that cannot be undone)? Does no button, link, menu item or option show an icon beside its words, apart from the exceptions in `frontend/e2e/icon-or-words.spec.ts`?
12. Does every status (lane, chip, card) lead with its status icon and colour, and do all cards stay neutral, with status colour only in the chip and icon?
13. Is blue used only for the primary action, links, focus, selection, and live work, and are agents shown as avatars with a live ring when working?
14. Are green, amber, and red used only for status?
15. Do all colours come from the tokens in `frontend/src/styles/base.css`, does every coloured state also have an icon and a text or `aria-label`, and is text contrast at least 4.5:1 in both themes?
16. Does spacing use the `--space-*` scale, with more space between groups than within them, and does the page use the shared `Page` with one of the three widths (720px note, 960px list, full Board or Calendar), so its title and content start where the other pages' do?
17. Are touch targets at least 44px on phone, inputs 16px text, and counts and times in tabular numbers?

## Pattern

18. Are cards compact: a title, then one row of chips and avatars, with no sentence on the card?
19. Are agents shown as rounded squares and people as circles with initials, never a bare letter in a box?
20. Are file counts plain words beside the result links, with no code or line counts?

## Phone

21. Is there no horizontal page scroll at 390px, and does wide content scroll in its own box with a cue?
22. On long screens, is the main action reachable without scrolling (sticky bar inside the safe area)?
23. Does motion respect reduced-motion settings?
24. Does the phone show one title and a safe-area bottom bar with Inbox, Board, New ticket, Assets and More? Are editing, Answer and Send back unobstructed?

## Consistency

25. Beside screenshots of the Board, a list page and a ticket, does the screen look as if it was always there: same bar, rows, marks, faces, dates and resting place for an empty page?
26. Was each flaw you found fixed in the shared style, or recorded, instead of worked around on one page?
27. Do the style direction, feature docs and code comments describe the screen as it is now?
