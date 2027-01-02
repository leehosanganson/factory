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

Editable OpenPencil design (fixed revision, for new or substantially changed screens):

<!-- A rough draft made in the app itself, on a branch that is never merged, with sample data. docs/development/design-tools.md, "Write a journey down", has the command that makes everything below. Say in one line why this form was picked. Show the phone and the computer, and the iPad when its layout differs. Start from the newest main. Show the way in, one picture for each check of the user stories, and the state that is hardest to get right: empty, crowded, waiting or failed. Show `journey.png` here in the issue, and `film.webp` when something moves: people understand the change by looking at them.
A small change needs one picture only. No screen? Show the command and its output, the message, or the request and its answer in a code block, and remove the rest of this part. -->

| Computer | Phone |
| --- | --- |
| | |

Agreed journey: <!-- link to the folder on the mock-ups branch by its commit, and the commit of main that the draft started from -->

Design check: <!-- link to the comment that says "Design check: ready", by someone who did not draw it: .agents/skills/ui-design/references/design-check.md -->

**What changes from today**

<!-- The lines that `pnpm run journey "<scenario>" --out <draft> --against <today>` prints. Mark each part that the app does not have yet with "New". Keep only the lines that belong to this change. -->

```diff
```

## Not included

<!-- What this issue leaves out, and what comes later. -->

## Edge Cases

<!-- What should happen in each case that applies. The list is in CONTRIBUTING.md, "Tests and documentation". -->

| Case | What should happen |
| --- | --- |
| | |

## Done when

<!-- Before building: map each check to a journey or example, technical slice, owner and test. See CONTRIBUTING.md, Making a feature. -->

- [ ] Every check above is true in the running app.
- [ ] Each check has an automated test that stays: a user journey marked with this issue's number, or a browser test. This issue says why when a check cannot have one.
- [ ] For a screen, the pull request compares each agreed state with the running app under **Design compared**, and every difference is repaired or agreed here.
- [ ] The documentation says what works now.
