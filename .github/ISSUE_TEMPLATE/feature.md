---
name: Feature or screen change
about: Something new or different that people can do, with user stories and a mock-up
title: ''
labels: enhancement
assignees: ''
---

<!-- Title: what a person can do afterwards, such as "Fold the left bar". This repository is public: no names, addresses, keys or real data, also not in pictures. -->

## Why

<!-- Who has the problem, what they do today, and what is better afterwards. Two or three sentences. Say what a person asked for, what you saw yourself, and what you only assume. -->

## User stories

<!-- One per kind of person: someone who works alone, a team member, an admin, an agent. Each story has checks that somebody can see to be true. -->

**As a** …, **I want to** …, **so that** ….

- [ ] Given …, when …, then ….

## How it feels to use

<!-- Follow one person from the start to the result, before any code. Remove every step that is not needed. A small change needs one line. No screen? Describe the same for the person who runs the command or reads the answer. -->

1. **Starts:** <!-- where they are, and how they find it without help -->
2. **Does:** <!-- each step, in order -->
3. **Sees at once:** <!-- what changes right after the press, before the server answers -->
4. **If it fails:** <!-- what it says, what is kept, and how to try again -->
5. **Ends:** <!-- how they know it is done, and what they most likely do next -->

## Mock-up

<!-- What Factory looks like when this issue is done, with believable sample data. Draw it in an open design tool on a copy of the real screen; CONTRIBUTING.md, "Issues", says how. Show the phone and the computer, and the iPad when its layout differs. Show light and dark when colour matters. Add the state that is hardest to get right: empty, crowded, waiting or failed. Say in one line why this form was picked.
A small change needs one picture only. No screen? Show the command and its output, the message, or the request and its answer in a code block, and remove the rest of this part. -->

<!-- When something moves, opens or changes after a press: a film of under ten seconds that plays here. A linked film must be an animated WebP or GIF. -->

| Computer | Phone |
| --- | --- |
| | |

Design file: <!-- link to the .fig file on the mock-ups branch; name the commit of main that its screens were copied from -->

**Sizes**

<!-- One row for each new or changed part, in pixels with the name from base.css. Width: a number only when it is fixed, otherwise the rule. A small change or an unchanged part needs no row. CONTRIBUTING.md, "Issues", has the command that prints this from the design file. -->

| Part | Window | Width x height | Inside | Corner | Text | Space to the next part |
| --- | --- | --- | --- | --- | --- | --- |
| | | | | | | |

**What changes from today**

- New: <!-- parts, colours and sizes the app does not have yet, or "none" -->
- Changed: <!-- parts that look or work differently, or "none" -->
- Removed: <!-- things the real screen shows and the drawing does not, or "none" -->

## Not included

<!-- What this issue leaves out, and what comes later. -->

## Edge Cases

<!-- What should happen in each case that applies. The list is in CONTRIBUTING.md, "Tests and documentation". -->

| Case | What should happen |
| --- | --- |
| | |

## Done when

- [ ] Every check above is true in the running app.
- [ ] Each check has an automated test that stays: a user journey marked with this issue's number, or a browser test. This issue says why when a check cannot have one.
- [ ] For a screen, mock-up and running app are shown side by side with the same sample data, size and theme, and every difference is repaired or explained.
- [ ] A browser test measures each row of **Sizes** in the running app.
- [ ] The documentation says what works now.
