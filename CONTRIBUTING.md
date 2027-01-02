# Contributing

One pull request, one reviewable change. Work on a branch named `type/short-summary`, for example `feature/add-export`, never on `main`.

| Task | Page |
| --- | --- |
| Run the right tests, read what GitHub checks | [Tests and checks](docs/development/checks.md) |
| Record a journey, draw in the design file | [Design tools](docs/development/design-tools.md) |
| Install pnpm, change a package or version | [Packages](docs/development/packages.md) |

## Making a feature

Keep one row per requirement in the issue or plan and carry it into the pull request: `ID and outcome | journey or example | agreed design | owner | test and result | proof and revision`. Mark missing proof as unverified. On handoff, read the real artifacts and resume at the first missing or stale step. Do not repeat a side effect to find out if it happened.

1. **Show the value.** Read the project decisions you may see and cite those that apply. Say who needs what and why. Compare mock-ups, agree on one and put it in the [issue](#issues).
2. **Write the journeys.** Turn each user story into an [executable scenario](frontend/journeys). List what each screen needs from the server.
3. **Plan.** Agree on example requests, responses, permissions, failures, storage, migration and rollback. Map each requirement to a test and a slice of work. With Nix, run `make code-users` for each shared function you will change, and plan for its users. Name dependencies and file owners before delegating.
4. **Build.** Start with a failing test where feasible. Contributors work in separate worktrees with the agreed examples and checks; keep coupled work together. The lead joins the changes, replaces sample answers with the real server and updates the [API description](docs/openapi/rest-api-v1.json).
5. **Test locally.** With Nix, run `make code-impact` and test each user that can now behave differently. Run `make test-changed`, `make build`, the issue's journeys and the affected browser tests. Try success and failure in the real app. A skipped test is not a pass.
6. **Deliver when authorised.** One coherent change per commit, with its tests and documentation. Check that GitHub ran the applicable suites for the current head; investigate unexpected skips. A draft for CI is not ready for review.
7. **Review.** Give an independent reviewer the whole diff, the criteria, the real test logs and the output of `make code-impact`. Check the pull request for conflicts, comments and open threads. Correct, retest and review the new head before you mark it ready. Stop on cancellation, missing authority or a bounded wait, and report what remains. Ready for review is not permission to merge. After an authorised merge, verify the result and propose reusable decisions with their source and scope; never save secrets or a raw transcript.

## Issues

**Design before code:** do not change what people see or do in the web app before its design is written down. Use the [feature template](.github/ISSUE_TEMPLATE/feature.md), or `gh issue create --template "Feature or screen change"`. An issue is ready to build when it has:

- **User stories** with checks a person can see to be true. Describe the outcome, not the code.
- **How it feels to use:** one person from start to result, each step, what shows after a press, and the way back from a failure. Remove steps that are not needed. Include a phone, a keyboard and a slow connection.
- **Rendered screens in the text of the issue**, plus a film when something moves. Below them, **What changes from today** lists the text differences with new parts marked **New**.
- **Sizes** of each drawn part, as a table beside the picture. The pull request tests each row.
- **Design check: ready**, a comment by someone who did not draw it, after the [design check](.agents/skills/ui-design/references/design-check.md). Check again when `main` changed the screen since.

| Change | Design it needs |
| --- | --- |
| New or substantially changed screen | A frame in the [design file](docs/development/design-tools.md#design-file), linked by revision; then a rough draft in the app, on a branch that is never merged, [recorded as a journey](docs/development/design-tools.md#write-a-journey-down). Settle differences between the two before building |
| Small change in an existing screen (a label, a gap) | One picture and one visible check, in the ticket or the pull request. No issue, draft or film. The design check is a comment there |
| No screen | The command and its output, or the request and its answer |
| A fault, a question, work nobody sees | No design. Say what happens, what should happen and how to repeat it. A repair that changes what people see or do follows the row of its size |

Draw with the parts, colours and sizes of the app, sample data and the [style of Factory](docs/ux/taste.md). With permission to publish, put the files on the `mock-ups` branch in a folder named after the issue, and link them by commit: `https://raw.githubusercontent.com/leehosanganson/factory/<commit>/<issue>/<size>/journey.png`. That branch is never merged.

**One issue per piece of work.** Add the label `in progress` while someone works on it, and remove it when the work stops. This repository is public: keep private hosts, passwords, tokens and security weaknesses out of issues and pull requests.

## Tests and documentation

Change the tests, the documentation and the code comments in the same pull request as the behaviour.

Before you code a visible change, list its edge cases under **How to verify**: the case, what should happen, the test. Use those that apply:

- nothing there yet
- every mark, label and long name on one item, and many items
- very long words, addresses and file names
- a failure, and a second try after it
- a long history with the needed decision far back
- someone who may only read
- no connection, or a late answer
- two people changing the same thing
- phone and iPad, upright and sideways

When a change renames or moves a link or button, read every test in `frontend/e2e/` and `e2e/` that opens that screen, top to bottom, before you push. After you add a form field, run the whole journey file of that area, not only the new journey.

Take the review pictures with these cases too: see [awkward samples](docs/development/checks.md#awkward-samples). Follow the [style direction](docs/ux/taste.md) and the [UI design skill](.agents/skills/ui-design/SKILL.md), and run its [checklist](.agents/skills/ui-design/references/checklist.md) on 390 and 1280 pixel screenshots in light and dark.

When a screen in the [README](README.md) changes, [make its pictures and films again](docs/development/design-tools.md#pictures-of-the-readme).

### Every requirement keeps a test

- **Each check of a user story has an automated test** that does what the person does and checks the promised result.
- **Prefer one [journey](frontend/journeys) over many small screen tests.** Put rules in quick unit tests. Add a browser test in `frontend/e2e/` only for what neither can see, such as layout and focus. Tests for access, lost data and accessibility always stay.
- **Mark a journey with its issue:** `@issue-<number>` above the scenario or feature. Change the journey when a change alters what people do.
- **Do not weaken or remove a test to make a change pass.** If the requirement changed, say so in the issue first, and name both in the pull request.
- **If no test can check it**, say why in the pull request. The picture is then the proof.

### Writing documentation

Write for a technical reader in a hurry. The [index](docs/README.md) lists every page:

| Folder | Holds | Words |
| --- | --- | --- |
| `docs/guides` | Prerequisites, steps, how to check, what to do if it fails | 800 |
| `docs/features` | What works: two sentences, then tables or short lists | 600 |
| `docs/reference` | Exact values. Link to the OpenAPI file, never retell it | 1,500 |
| `docs/development` | Source map, setup, tests | 800 |
| `docs/roadmap` | Plans only | – |

- **Replace or shorten; do not append.** Keep each fact once, in the page that owns it.
- **The README is for people who may try Factory.** Lead with what Factory does for the reader, then the shortest way to try it. Contributor and agent rules stay out; link to them.
- Lead with the fact. Leave out history, motivation, internals and what the screen shows.
- Write **compute** (no plural) for a machine that runs Workers, never **computer**. The Worker is the program.
- Put settings, limits and errors in tables, commands in code blocks and sequences in numbered lists. Keep paragraphs to three sentences.
- Keep every security boundary, risk of data loss, permission, default, limit, upgrade step and known gap.
- Check each fact against the code. Leave a two-line stub for a moved page that the app links to.

[`internal/docscheck`](internal/docscheck/docs_test.go) checks links and length.

## Pull requests

Before you open a pull request, update the branch from its target, resolve conflicts and run the affected checks again. Repeat when the target moves a lot. Start as a draft if you want CI first.

**Title:** `type(slice): description #PRNUM`, for example `feat(rest-client): support job cancellation #123`. Types: `feat`, `fix`, `docs`, `refactor`, `perf`, `build`, `ci`, `chore`, `style`, `revert`; not `test`. Add `!` for a breaking change. The slice is in lower case. The number is the pull request's own, so add it right after opening. Dependabot needs no number.

**Description:** use the [template](.github/PULL_REQUEST_TEMPLATE.md).

| Section | Holds |
| --- | --- |
| What changed | The behaviour or documentation this pull request promises |
| Why | The need and the intended outcome |
| GitHub Issue | `Closes #123` when every requirement is met; otherwise `Part of #123` and what is left. Without an issue, say why |
| How to verify | Commands or steps, with results |
| End-to-end test evidence | One row per requirement, below |
| Design compared | Only for changed screens, below |

**End-to-end test evidence** has one row for each user story check and each "Done when" line, copied word for word. For a small change, use its plan. If neither has checks, use the promises in **What changed**. The table is optional only without an issue and a plan.

| Requirement | How it was tried | What was seen | Result | Test that keeps it true |
| --- | --- | --- | --- | --- |
| The Worker’s page names its limit | Opened at 390 and 1440 pixels | [Screenshots](https://example.org/limit.png): “Up to 3 at once” | Done | limit.spec.ts |
| The limit survives a restart | Restarted the test server | `limit: 3` after restart | Done | TestRestart |
| Reasons why nothing starts | – | Part 3 | Not in this pull request | – |

- Results are **Done**, **Not done**, **Not checked** or **Not in this pull request**. `Closes` needs every row **Done**.
- **Done** needs every cell and a real observation, not “works” or “tests pass”. Never claim a test that did not run. For documentation or tests, link the change and say why it needs no test of its own.
- Proof is a screenshot (phone and desktop when the layout differs), a film of 5 to 20 seconds that shows steps or motion up to the result, or the command and its output. Without anything to see, write `No picture: <reason>` below the table.
- Take proof from the running app at the final commit, with test data only: this repository is public. Upload or link it; do not commit it to the branch.
- For a promised size, add a browser test with `expectSizes` or `expectGap` from `frontend/e2e/sizes.ts`.
- Escape a pipe with `\|`; use `<br>` for a line break.

**Design compared** is required when a `feat`, `fix` or `style` change touches `frontend/src/**/*.tsx` or `.css`. Run the issue's journey with `--against` the agreed folder. Add one row per agreed state, phone and desktop, with the same data:

| Screen and state | Agreed | Built | What differs and why |
| --- | --- | --- | --- |
| Phone, needs an answer | picture linked by its commit | picture of the final commit | Answer is grey: agreed in #7 |

Write "none" when nothing differs. A reason names a decision in the issue, not only what was built. Add `Design check: <link to the comment>` below the table. Without an agreed design, for example for a repair that restores the old look, write `No design: <reason>` instead. For a small change, a picture uploaded to GitHub beside the built one is enough.

**Reviewers** compare each row with the issue, its picture and its test, and open the design check: it says ready, names the same pictures and comes from someone who did not draw them. They send the work back when proof is missing or the result differs from the mock-up without a reason.

**Pull request format** and **CI result** must pass before a merge into `main`. The format check reads the form, not the truth.

## Commit attribution

Authors and co-authors are people only. Never set a tool or agent as author or committer, and never add an agent `Co-authored-by` trailer, including `Factory Agent`. You stay responsible for your commits. CI rejects Factory Agent attribution.
