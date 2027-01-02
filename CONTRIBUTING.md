# Contributing

Keep changes focused so they are easy to understand and review. Branches and pull requests should each cover a coherent, reviewable scope.

## Branch names and freshness

Use `type/short-kebab-case-summary`, with a concise type and a brief description of the work. For example:

- `feature/add-export`
- `docs/add-contributing-guide`

Before opening a pull request, update your branch from its target branch (usually `main`) so it is as current as practical. Fetch the latest target branch, integrate it using the repository's normal merge or rebase workflow, and check for merge conflicts. Resolve any conflicts and rerun relevant checks before requesting review. Repeat this if the target branch advances substantially while the pull request is open.

## Tests and documentation

Include relevant tests for changes in behavior. When a change affects behavior, update the documentation for the affected feature slice, and the code comments that describe it, as part of the same pull request. Follow [Writing documentation](#writing-documentation).

Before you write the code of a visible change, write down its edge cases, what should happen in each, and the test that proves it. Put this table in the pull request under **How to verify**. Go through this list and keep the cases that apply:

- nothing there yet
- everything at once: every mark, label and long name on one item, and many items
- very long words, addresses and file names
- a failure, and a second try after it
- a long history, with the thing that needs a decision far back in it
- someone who may only read
- no connection, or an answer that comes late
- two people changing the same thing
- phone and iPad, upright and sideways

Take the review pictures with these cases too, not only with a tidy example. For the Board and a ticket they are ready: [`frontend/e2e/awkward-samples.ts`](frontend/e2e/awkward-samples.ts) holds the samples, and `SHOTS=<folder> pnpm run test:e2e:main e2e/awkward-tickets.spec` in `frontend/` draws them for the phone, both iPad ways up and a computer, in light and dark. Add a new mark, label or block to those samples in the same pull request.

The check **Changed browser tests, five times** runs each browser test that a pull request adds or changes five times on a slowed page, and stops at the first failure. Repair a test that fails there, or the code it found. To repeat it: `FACTORY_E2E_SLOWDOWN=4 pnpm run test:e2e:main --repeat-each=5 --retries=0 $(node e2e/changed-tests.mjs origin/main)` in `frontend/`, after `make build`. When `changed-tests.mjs` prints nothing, there is nothing to repeat. The check leaves out the journeys, the tests of accounts and sign-in, and tests that only take pictures. When the same check fails twice for the same reason, repair the cause before other work.

The [user journeys](frontend/journeys) tell in plain language what people do with Factory, and run as tests. When a change alters what a person does, or adds something new that a person can do, change its journey in the same pull request.

For a screen or feature change, check the [README](README.md) words, pictures and films too. Update the examples in [frontend/media](frontend/media/) if needed. Run `pnpm run media` in `frontend/`. It builds Factory and makes both themes and the share picture in [docs/media](docs/media/). Inspect every result, including the films. Fix the script, not the images.

You need Playwright's Chromium (in `frontend/`, run `pnpm install --frozen-lockfile` and `pnpm exec playwright install chromium`, or set `PLAYWRIGHT_CHROMIUM_EXECUTABLE` to a compatible browser) and `ffmpeg` on your PATH with the `libwebp` and `libwebp_anim` encoders. `make check` type-checks the script without running the browser.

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
- Lead with the fact. Leave out history, motivation, internals and what the screen shows.
- Put settings, limits and errors in tables, commands in code blocks and sequences in numbered lists. Keep paragraphs to three sentences.
- Keep every security boundary, risk of data loss, permission, default, limit, upgrade step and known gap.
- Check each fact against the code. Leave a two-line stub for a moved page that the app links to.

[`internal/docscheck`](internal/docscheck/docs_test.go) checks links and length.

## Issues

**Design before code.** Do not write or change code of the web app for something people see or do before its design is written down. An issue for a new feature or a changed screen is ready to build when it has user stories, a description of its use and a mock-up. Start it from the [feature template](.github/ISSUE_TEMPLATE/feature.md): on GitHub choose **Feature or screen change**, or run `gh issue create --template "Feature or screen change"`. A tool that sends its own text uses the same headings.

- **User stories** say who wants what and why, with checks that a person can see to be true. They describe the outcome, not the code.
- **How it feels to use** follows one person from the start to the result: where they begin, each step, what they see right after a press, how they get back when something fails, and how they know it is done. Count the steps and remove those that are not needed. Think of a phone, a keyboard and a slow connection too.
- **Design, then try it.** For a new or substantially changed screen, copy [Factory UI](#factory-ui-as-a-design-file) in OpenPencil. Link the agreed editable `.fig` by revision. Then try the interaction in the app: on a branch that is never merged, change the screens roughly (this draft is the one exception to design before code), with the parts, colours and sizes the app has and with sample data in the [style of Factory](docs/ux/taste.md). Then [write its journey down](#write-a-journey-down) with one command. The draft may skip the server and tidy code, but it must settle where things are and what happens when someone uses them.
- **What goes into the issue:** always the rendered screens, and the film when something moves, opens or changes after a press. They stand in the text of the issue itself, not behind a link, so that a person understands the change by looking. Below them, under **What changes from today**, stand the text differences that the command prints, with each part that is new to the app marked **New**. Agents read those, because they are short and exact. The text never replaces the pictures.
- **If the draft differs from the design**, explain the difference, settle it before production work and update the agreed files together. A picture alone does not prove an interaction.
- **Design check:** someone who did not draw it answers the [design check](.agents/skills/ui-design/references/design-check.md) in a comment. Start to build only after **Design check: ready**. Check again when main changed the screen since then.
- **Without a screen:** a code block with the command and its output, or the request and its answer, is the whole mock-up. It needs no draft or film.
- **A small change** inside an existing screen, such as a label or a gap, needs one picture of the new look and one check that a person can see to be true. A plan in the ticket or in the pull request is enough; it needs no separate issue, draft or film. Its design check is a comment in the ticket or in the pull request, and a picture uploaded to GitHub beside the built one is the whole comparison. The rules below that name the issue then mean this plan.
- **Where the files go:** with publication permission, put the editable design and the folder that the command wrote on the `mock-ups` branch, in a folder named after the issue number, and link its files by their commit (`https://raw.githubusercontent.com/leehosanganson/factory/<commit>/<issue number>/<size>/journey.png`), so that nothing in the issue changes by itself. That branch is never merged.

A fault, a question or work that nobody sees needs neither: say what happens, what should happen, and how to repeat it. When its repair changes what people see or do, design before code applies too, mostly as a small change.

### Write a journey down

Every scenario in [`frontend/journeys`](frontend/journeys) can be written down from the running app. Run `make build` at the root, then in `frontend/`:

```sh
pnpm run journey "Approve after the fix" --out /tmp/today
```

The words are a part of a scenario's name, or its tag. For each window size of the scenario, the folder then holds:

- `screens.md`, for agents and for comparing: each step, what is pressed, and every part on the screen with its name in the code, its size, its distance to the part before it, and its text and colours. A whole journey takes about as much room as a few pictures.
- `journey.png`, for people: all screens in order.
- `film.webp`, for people: the same walk with its animations and a dot at each press. Waits are cut. It is an animated picture, because a linked video does not play in an issue. It needs `ffmpeg`.

To compare, add an earlier folder. The command prints only the lines that differ, draws `compare.png` with the earlier and the new screen side by side, and ends with exit code 1 when something differs:

```sh
pnpm run journey "Approve after the fix" --out /tmp/now --against /tmp/agreed
```

Something that runs by itself, such as an agent at work, can be one moment further in the next run. Run the command again before you call such a line a difference.

### Factory UI as a design file

The current parts are in one place: [`library/factory-ui.fig`](https://github.com/leehosanganson/factory/tree/mock-ups/library) on the `mock-ups` branch. Take a copy of that file. After a change to a shared part, make it again with the commands below and replace the file there, together with its two pictures.

From `frontend/`, install the app dependencies with `pnpm install --frozen-lockfile` and Chromium with `pnpm exec playwright install chromium`. Install OpenPencil separately, with the npm that comes with Node.js. These commands make a local file, not a page in Factory:

```sh
npm install --prefix /tmp/pencil --ignore-scripts @open-pencil/cli@0.19.0
OPENPENCIL_DIR=/tmp/pencil pnpm run library /tmp/factory-ui.fig
```

Open a copy of `factory-ui.fig` in OpenPencil. On **Screens**, duplicate the frame you want to change and put the copy beside the original. Choose **Ticket page**, **Ticket pop-up**, **Board**, **Inbox**, **Project** or **New ticket**. Each has a desktop (1440 × 900) and phone (390 × 844) version in light and dark. On longer pages, show the hidden **Window ends** layer to find the bottom of the first view. To build just two screens in all four versions, append `--screens "Board,Inbox"` to the command.

Edit words in the screen copy. A paragraph is one text with the app's line breaks; words with another style are texts of their own. The copy differs from the app in a few details, so do not draw these as changes: letters can be a pixel or two wider, the thin ring around some faces is missing, empty checkboxes look lighter in dark mode, and icons are pictures. Use **Parts** for new controls in the matching theme. The sample buttons have editable labels; other gallery samples are pictures. Screens use instances with separate editable content and list unmatched controls as named groups in the command output. Export just your changed frame. Name new, changed and removed parts under **What changes from today** in the issue.

Run from a clean checkout of the main commit you want to draw. The command builds the app in memory, uses sample answers instead of a Factory server, and prints the checked-out commit. It replaces the file only after a successful export. It does not publish the file or refresh other drawings. Run `node --test library.test.mjs` with Chromium installed to check part keys. Set `OPENPENCIL_DIR` as above to test the saved screens too.

## Making a feature

Keep one row per requirement in the issue or local plan, then carry it into the [pull request](#pull-requests): `ID and outcome | journey or example | agreed design | owner | test and result | proof and revision`. Mark missing proof as unverified. On handoff, read the actual artifacts and resume at the first missing or stale step. Do not repeat a side effect to find out if it happened.

1. **Show the value.** Read permitted project decisions and cite the ones that affect this ticket. Say who needs what outcome and why. Show alternative mock-ups, agree on one, and put it in the [issue](#issues) with the user stories and how it feels to use, before building it.
2. **Design the screens and write the journeys.** Turn each user story of the issue into steps and a visible outcome in [executable scenarios](frontend/journeys). Use sample data to try the screens and list what each needs from the server.
3. **Plan the change.** Trace the current path. Agree on example requests, responses, permissions, failure states, storage and any migration or rollback. Map each requirement to a test and an ordered slice of work. Name dependencies and file owners before delegating.
4. **Build and integrate.** Start with a failing test for new behaviour where feasible. Give independent contributors the agreed examples, boundaries and checks in separate worktrees. Keep coupled work together. The lead integrates, updates the [API description](docs/openapi/rest-api-v1.json) when needed and replaces sample answers with the real server.
5. **Test locally.** Run `make test-changed` for relevant unit tests and `make build`, then run the [issue's tagged journeys](#every-requirement-keeps-a-test) and affected browser specs (for example, `make e2e-spec SPEC=e2e/theme.spec.ts` for theme work). Exercise success and failure against the real app. Capture the final comparison and actual output. A skipped test is not a pass.
6. **Deliver only when authorised.** Keep commits atomic: one coherent change with its tests and documentation. Push to the same pull request. Check that [GitHub](#pull-requests) actually ran the applicable full suites, including end-to-end and behaviour-driven journeys, for the current head. Investigate unexpected skips. A draft for CI is not review-ready.
7. **Review and follow through.** Give an independent reviewer the complete diff, criteria, actual test logs and safe contents of any relevant files they cannot read. Check the PR for conflicts, comments and blocking threads. Correct, retest and re-review the new head. Stop on cancellation, missing authority or a bounded wait, and report what remains. Review-ready is not permission to merge. After an authorised merge, verify the result and propose any reusable decision with its source and scope; never save secrets or a raw transcript.

### Every requirement keeps a test

A picture proves that a requirement was met once. A test keeps it true after later changes.

- **Each check of a user story has an automated test** that does what the person does and looks for what the check promises. Use a [journey](frontend/journeys) for the story. Use a browser test in `frontend/e2e/` for details such as layout, focus and awkward cases.
- **Mark a journey with its issue**, when there is one. Put `@issue-<number>` above the scenario, or above the feature when all its scenarios belong to one issue. From `frontend/`, `pnpm exec bddgen -c playwright.journeys.config.ts && pnpm exec playwright test -c playwright.journeys.config.ts --grep "@issue-1140(?![0-9])"` runs the journeys of one issue.
- **Prefer one journey over many small screen tests.** For a new feature, test the person's whole path in a journey and the rules in quick unit tests. Add a browser test only for what neither can see. Tests for access, lost data and accessibility always stay.
- **Do not weaken or remove such a test to make a change pass.** If the requirement itself changed, say so in the issue first, then change the test in the same pull request and name both there.
- **If a test cannot check it**, such as whether a colour looks calm, say why in the pull request. The picture is then the proof.

## Dashboard design

Follow the [style direction](docs/ux/taste.md) and the [UI design skill](.agents/skills/ui-design/SKILL.md) for any dashboard screen change, and run its [checklist](.agents/skills/ui-design/references/checklist.md) on 390px and 1280px screenshots in light and dark before review.

Git does not keep the built dashboard. `make build` and `make test` build it into `internal/web/assets/` when it is missing or older than its source, which needs Node.js 24 and [pnpm](#packages-of-the-web-app). Plain `go build ./...` and `go test ./...` work without it: that `factory` shows a message instead of the dashboard, and the tests of the built files are skipped.

The Make targets divide the Go tests over your processor cores and leave one core free for your other work. In CI they use all cores. `FACTORY_TEST_PROCESSES=2 make test` keeps it smaller.

## Pull requests

Use this title format:

`type(slice): description #PRNUM`

For example: `feat(rest-client): support job cancellation #123`. Use one of these Conventional Commit types: `feat`, `fix`, `docs`, `refactor`, `perf`, `build`, `ci`, `chore`, `style` or `revert` (not `test`, because tests should be an integral part of every PR), optionally followed by `!` for a breaking change. Name the affected feature slice in lower case in parentheses, write a concise description, and end with this pull request's own number. GitHub gives the number only when the pull request opens, so edit the title to add it right after opening.

Describe the pull request with these sections:

- **What changed** — summarize the implementation or documentation changes.
- **Why** — explain the problem or need and the intended outcome.
- **GitHub Issue** — use one line per issue: write `Closes #123` if the change meets every requirement, or write `Part of #123` and say what is left if it meets only some. If there is no issue, say why.
- **How to verify** — list the commands or steps a reviewer can use to verify the change, with results where available.
- **End-to-end test evidence** — record relevant end-to-end tests performed and their results. If none apply or could be run, say so and explain briefly; do not claim tests that were not run.

Prove every requirement of the issue in **End-to-end test evidence**. Use one row for each user story check and each line of "Done when": the requirement, how you tried it in the running app, what you saw, and the test that [keeps it true](#every-requirement-keeps-a-test). Copy the requirement word for word, so that a reviewer can compare it with the issue. If the issue has no written requirements, say so and check the promises in **What changed** instead. Without an issue, explain why under **GitHub Issue** and list the promises under **What changed**; the table is then optional.

Use the [template](.github/PULL_REQUEST_TEMPLATE.md). For **Done**, fill every cell. Give a real observation, not “works” or “tests pass”. For documentation or tests, link the change and explain why it needs no test of its own. Otherwise use **Not done**, **Not checked** or **Not in this pull request** and name the gap. Do not use `Closes #123` until every row is Done. For example, with `Part of #123`:

| Requirement | How it was tried | What was seen | Result | Test that keeps it true |
| --- | --- | --- | --- | --- |
| The Worker’s page names its limit | Opened at 390 and 1440 pixels | [Screenshots](https://example.org/limit.png): “Up to 3 at once” | Done | limit.spec.ts |
| The limit survives a restart | Restarted the test server | `limit: 3` after restart | Done | TestRestart |
| Reasons why nothing starts | – | Part 3 | Not in this pull request | – |

Escape a pipe with `\|` and use `<br>` for a line break. The check reads the current description, not comments, ignores issue numbers and closing words inside code, and checks the format, not the truth of the observation. Update older open descriptions too.

- Something you can see: add a screenshot of the finished result. Show phone and desktop when the layout differs.
- Something that happens in steps or moves: add a short video of the whole step, about 5 to 20 seconds, that ends with the result.
- Nothing to see, such as an API or a command: add the command and its output.

Take pictures and videos from the running app with the final commit, not from a mock-up. Put each one beside its requirement with a one-line caption. Use test data only, because this repository is public. Do not commit these files to the branch; upload them in the description or link to them. For a size that the issue promises, add a browser test with `expectSizes` or `expectGap` from `frontend/e2e/sizes.ts`. Say openly which requirement is not done, not tried, or has no picture or test yet. If there is nothing to see at all, add the line `No picture: <reason>`; the format check needs a picture, a video or this line.

**Design compared** is a section of its own when a `feat`, `fix` or `style` change touches `frontend/src/**/*.tsx` or `.css`. The format check refuses the pull request without it. Run the issue's journey with `--against` the agreed folder, then add one row for each agreed state, phone and computer, with the same data:

| Screen and state | Agreed | Built | What differs and why |
| --- | --- | --- | --- |
| Phone, needs an answer | picture linked by its commit | picture of the final commit | Answer is grey: agreed in #7 |

Write "none" when nothing differs. A reason names a decision in the issue, not only what was built. Add `Design check: <link to the comment>` below the table. Without an agreed design, for example for a repair that restores the old look, write `No design: <reason>` instead.

A reviewer opens the issue beside the pull request and compares each row with its picture and its test. They also open the design check: it says ready, names the same pictures and comes from someone who did not draw them. They send the work back when a proof is missing or does not show the requirement, or when the result differs from the mock-up and nobody says why. A pull request that is only part of an issue lists what is left under **GitHub Issue**.

Keep each pull request scoped and reviewable; split unrelated work into separate pull requests where practical.

The **Pull request format** check tests this title and these section headings (at any Markdown heading level) on every pull request. It fails until the title ends with the number, and runs again when the title or description is edited. Both **Pull request format** and **CI result** are required checks for merging into `main`. Dependabot pull requests need only a `type(slice): description` title.

**Quick answer** comes first, about two minutes after a push when GitHub has a free computer: format, vet, the web app's rules and dashboard build, and at most one minute of `make test-changed`. A review can start then; only **CI result** allows the merge.

A pull request runs the tests its files can affect and publishes nothing:

| Changed files | Checks |
| --- | --- |
| Documents only | Ordinary `.md` files anywhere skip the build and test suites. PR format and CI result checks still run. Documents read by tests or embedded in the app (such as workflow prompts and notebook templates) still trigger the relevant checks. |
| A page in `workers/` | Build. A changed `worker.json` runs the server checks too, which compare it with the real images. |
| Server only (`internal/`, `cmd/`) | Build, Go, PostgreSQL and sandbox tests, user journeys, the end-to-end suite, and the browser tests that read answers of the real server. |
| Web app only (`frontend/src/` and its tests) | Build, all browser tests, user journeys and the end-to-end suite. |
| Both, or anything else | Everything. |

[`classify-ci-changes.sh`](.github/workflows/classify-ci-changes.sh) holds the list, and its test fails when a test names a file outside its own part, by a path that starts with `../`, and that file would not run it. After a merge, `main` runs every check again and then builds and publishes the `dev` images. One run of `main` goes at a time, and of those that wait only the newest stays. You do not need to wait for `main` before the next merge.

## Static analysis

Run `make test-changed` locally. It names the tests that passed, shows the output of each failed one once, and lists the failed ones at the end. Without `frontend/node_modules`, the unit tests of the web app are left to GitHub. GitHub runs the full applicable suites on every pull request, including drafts, following the path rules above. `make check` runs the separate formatting, borders, documentation, vet, lint and frontend checks.

`make test-changed` uses the Worker’s NUL-separated file list in `FACTORY_CHANGED_FILES` when supplied, without reading Git. Otherwise it compares the working tree, including new files, with the merge base of `origin/main` and `HEAD`. If the history is missing, fetch it first. The command fails rather than guessing a starting point. An empty list or a change without a matching local test prints `No tests were run` and the reason. The selector exits with code 77. Outside a Worker, Make reports this as a recipe error (exit 2); inside a Worker, the check is marked skipped.

The target uses the same Bash path classifier as GitHub. Ordinary documentation needs no local tests. The OpenAPI contract, live editing fixtures, README, the start page, the Docker Compose and Kubernetes guides and the two frontend files read by Go tests select their Go consumers. Frontend changes also run the Node unit tests. The target does not install dependencies: have the Go modules cached and run `pnpm install --frozen-lockfile` in `frontend/` once before working on the web app.

Go changes run short tests in the changed packages and their direct importers. Test files and test data affect only their own package. Changes to `go.mod` or `go.sum` select every Go package. In `internal/api`, `internal/jobs`, `internal/server/runtime`, `internal/web`, `internal/worker/runtime` and `cmd/factory`, the target runs tests from changed or matching test files only. If none match, it still builds the package and its tests. SQL migrations also select tests about migrations and tests that mention the file. For excluded `dashboard` and `e2efake` files the target runs `go vet` with the tag when the required files are present. It reports missing dashboard assets and other excluded variants as GitHub-only checks. GitHub runs the full applicable suites.

To work on one rule at a time:

- **A rule of the web app**, such as what is shown, in which order, or when something counts as late: put it in a plain function without React and test it in `frontend/unit/`. `make test-frontend-unit` runs these tests in a few seconds, without a browser. Write this test before the screen that uses the rule.
- **A rule of the server:** `go test ./internal/<package> -run <test>`. On Linux, `make test-changed` uses memory for temporary databases when space allows.
- **What only a browser can show**, such as layout, focus, touch, and one path through the screen: a test in `frontend/e2e/`. Run the files of the screen you changed. A part that many screens share, such as a ticket's discussion, needs every file that opens it.

When authorised, open the pull request as a draft: CI checks drafts too, and keeps the report of a failed browser test on the run's page. For features, finish [review and follow-through](#making-a-feature) before marking it ready.

`make lint` runs [staticcheck](https://staticcheck.dev/) at the version pinned by `STATICCHECK_VERSION` in the Makefile, with no module dependency. [`staticcheck.conf`](staticcheck.conf) lists the checks turned off for this repository and why; turn a check off there with a one-line reason rather than scattering `//lint:ignore` comments, and keep `//lint:ignore <check> <reason>` for a single deliberate exception, such as a test that passes a nil context on purpose. CI runs the same target in **Linux build, lint, and vet**, which **CI result** requires.

## Borders between the parts

To see what uses a function before you change it, run `make code-map` once (about a minute, needs Nix), then `make code-users NAME=followupStep`. When several places have that name, it lists them; give one as `NAME='internal/jobs/thread_jobs.go::.AdmitThreadJobAs()'`. The map is made by [graphify](https://github.com/Graphify-Labs/graphify) on your computer, without an AI service, and stays in `bin/code-map`, which Git ignores. Make it again after larger changes. It is a help, not proof: it misses calls through a Go interface and many tests, so search the text too before you remove something. Do not run `graphify install`: it changes the agents' instruction files and adds hooks.

Two checks keep one part of Factory from reaching into another. [`internal/borders`](internal/borders/borders_test.go) lists what each Go package may import and runs with `make test`. [`frontend/import-rules.mjs`](frontend/import-rules.mjs) keeps import loops and screens out of the web app's shared parts, and runs with `make frontend-check`. Both also list the links that should go one day; do not add to those. If a change really needs a new link between parts, add it in the same pull request and say why.

Spaces, text sizes, corners, shadows, window widths and colours have names in `frontend/src/styles/base.css`; [taste.md](docs/ux/taste.md) says when to use which. [`frontend/typed-values.mjs`](frontend/typed-values.mjs) runs with `make frontend-check` and names each new value that is typed by hand in a style file. The values that are still there stand in `frontend/typed-values.json`. After you remove or move some, run `pnpm run typed-values` in `frontend/`: the list can only get shorter.

## Packages of the web app

`frontend/`, `e2e/` and `agent-tools/` are three separate projects, and [pnpm](https://pnpm.io) installs the packages of each. Each `package.json` names the same pnpm version, and a unit test compares them. Corepack, a part of Node.js 24, reads that version and gets it. It needs no root:

```sh
mkdir -p ~/.local/bin
corepack enable --install-directory ~/.local/bin pnpm
```

Put `~/.local/bin` on your `PATH`. The program that corepack gets does not run on NixOS: install the package `pnpm` there instead. Run pnpm inside the folder of the project, because corepack looks for the version there. `pnpm run` gives everything after the name of a script to that script, so leave out the `--` that npm needs.

To change a package, edit `package.json` and run `pnpm install`, or run `pnpm update <name>`. The lock file belongs in the same commit: `make` and CI stop when it does not fit. A package's install script runs only when `allowBuilds` in `pnpm-workspace.yaml` names it, and the install stops at a package that is not listed there. Read the script before you allow it.

## Dependency vulnerabilities

Run `make vulncheck` before changing dependencies or the Go version. It runs [govulncheck](https://go.dev/doc/security/vuln/) (vulnerabilities your Go code can reach) and `pnpm audit --audit-level=high` for `frontend/` and `e2e/`. CI runs the same target in **Dependency vulnerabilities**, and **CI result** must pass before a pull request can merge into `main`. Dependabot proposes weekly minor and patch updates for Go modules, npm packages, GitHub Actions and Docker base images. When an update changes an agent version in `agent-tools/` or what is in a Worker image, change the `worker.json` files and pages in [`workers/`](workers/README.md) in the same pull request and run `make workers-table`. CI names each difference and the files to change. The Nix packages hold a hash of these downloads, so a change to `go.mod` or `go.sum` also needs a new `vendorHash` in [`nix/package.nix`](nix/package.nix), and a change to `frontend/pnpm-lock.yaml` a new `hash` in [`nix/dashboard.nix`](nix/dashboard.nix): set it to `lib.fakeHash`, run `nix build .#factory`, and copy the hash from the error. The **Nix** check fails until then, also for a pull request by Dependabot. Major versions, the Alpine version in the name of the Node.js image (`node:24-alpine3.25`), the Go image (which follows `go.mod`) and `@playwright/test` (which must match the pinned Playwright image) are upgraded by hand in a deliberate pull request.

## Commit attribution

Commit authorship and co-authorship must identify human contributors only. Do not set a tool or agent as the commit author/committer or add an agent `Co-authored-by` trailer, including `Factory Agent`. Contributors remain responsible for their commits; review or tool assistance does not constitute authorship. Pull-request CI rejects Factory Agent attribution in commit author/committer metadata or commit-message trailers.
