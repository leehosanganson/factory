# UI review checklist

Check each item on screenshots of a phone (390px), an iPad upright and sideways, and a desktop (1280px), in light and dark. A "no" is a finding to fix or to justify in the PR. The rules are in [taste](../../../../docs/ux/taste.md) and the [skill](../SKILL.md).

## Focus

1. Can you name the screen's one job in one sentence, and does the first phone screen serve only that job?
2. Does the page bar create with blue words, with at most one solid decision button per view or dialog?
3. Are empty sections, headings and lists hidden?
4. Does every border, divider, box and label carry information?
5. Are rare options behind one named control, at most two levels deep?

## Words

6. Are headings 1-4 words and buttons 1-3 words, in sentence case, starting with a verb?
7. About 40 or fewer interface words on the first phone screen?
8. Is each fact said once?
9. Do errors say what happened and the next step, with no apology?
10. Are product words used consistently, and is "summon" absent?

## Icons, colour, size

11. Does every icon-only control use `IconButton` or `IconLink` with a `label`, and does no control show an icon beside words outside `frontend/e2e/icon-or-words.spec.ts`?
12. Does every status lead with its icon and colour, and do cards stay neutral?
13. Does every colour have the meaning that taste.md gives it, with no status colour for decoration?
14. Do all colours come from tokens, with text at 4.5:1 and needed control edges at 3:1 in both themes, and does every coloured state also have an icon and a text or `aria-label`?
15. Does spacing use `--space-*`, and does the page use `Page` with one of the three widths?
16. Are touch targets 44px on a phone and an iPad, inputs 16px text, counts and times tabular?
17. Do board cards show a title, an optional reason or question and one row with the project on the left and check, time or due date and face on the right? Do faces line up, agents in rounded squares and people in circles? Do decisions stay inside the ticket, even on hover?

## Phone and consistency

18. No horizontal scroll at 390px; wide content scrolls in its own box?
19. Is the main action reachable without scrolling, and is motion off for reduced-motion settings?
20. Does the phone show one title and the bottom bar, with editing, Answer and Send back unobstructed?
21. Beside the Board, a list page and a ticket, does the screen look as if it was always there?
22. Was each flaw fixed in the shared style, or recorded?
23. Do taste.md, the feature docs and code comments describe the screen as it is now?
24. For a screen or feature change, do the [README](../../../../README.md) words, pictures and films still match? Run `npm run media --prefix frontend` from the root and inspect both themes and the share picture. See [requirements](../../../../CONTRIBUTING.md#tests-and-documentation).

## Requirements

25. Was the design written down before the code, and does the result match it, or does the issue or plan say what changed and why?
26. Can a new person get from the start to the result in the steps of the design, with an answer to every press and a way back after a failure?
27. Does every check in this pull request have its picture or film from the running app, and a test that fails when the check is no longer true, or the reason why no test can?
28. Was no test of an earlier requirement weakened or removed without naming the changed requirement?
