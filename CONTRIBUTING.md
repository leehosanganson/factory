# Contributing

Keep changes focused so they are easy to understand and review. Branches and pull requests should each cover a coherent, reviewable scope.

## Branch names and freshness

Use `type/short-kebab-case-summary`, with a concise type and a brief description of the work. For example:

- `feature/add-export`
- `docs/add-contributing-guide`

Before opening a pull request, update your branch from its target branch (usually `main`) so it is as current as practical. Fetch the latest target branch, integrate it using the repository's normal merge or rebase workflow, and check for merge conflicts. Resolve any conflicts and rerun relevant checks before requesting review. Repeat this if the target branch advances substantially while the pull request is open.

## Tests and documentation

Include relevant tests for changes in behavior. When a change affects behavior, update the documentation for the affected feature slice, and the code comments that describe it, as part of the same pull request. Keep documentation partitioned by feature: add or update the focused page under [`docs/features/`](docs/features/) and update its [index](docs/features/README.md) when adding a page. Keep current behavior distinct from roadmap or other planned behavior.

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

Take the review pictures with these cases too, not only with a tidy example. For the Board and a ticket they are ready: [`frontend/e2e/awkward-samples.ts`](frontend/e2e/awkward-samples.ts) holds the samples, and `SHOTS=<folder> npm run test:e2e:main -- e2e/awkward-tickets.spec` in `frontend/` draws them for the phone, both iPad ways up and a computer, in light and dark. Add a new mark, label or block to those samples in the same pull request.

The check **Changed browser tests, five times** runs each browser test that a pull request adds or changes five times on a slowed page. Repair a test that fails there, or the code it found. To repeat it: `FACTORY_E2E_SLOWDOWN=4 npm run test:e2e:main -- --repeat-each=5 --retries=0 $(node e2e/changed-tests.mjs origin/main)` in `frontend/`, after `make build`. When `changed-tests.mjs` prints nothing, there is nothing to repeat. The check leaves out the journeys, the tests of accounts and sign-in, and tests that only take pictures. When the same check fails twice for the same reason, repair the cause before other work.

The [user journeys](frontend/journeys) tell in plain language what people do with Factory, and run as tests. When a change alters what a person does, or adds something new that a person can do, change its journey in the same pull request.

For a screen or feature change, check the [README](README.md) words, pictures and films too. Update the examples in [frontend/media](frontend/media/) if needed. Run `npm run media --prefix frontend` from the repository root. It builds Factory and makes both themes and the share picture in [docs/media](docs/media/). Inspect every result, including the films. Fix the script, not the images.

You need Playwright's Chromium (after `npm ci --prefix frontend`, run `npm exec --prefix frontend -- playwright install chromium` or set `PLAYWRIGHT_CHROMIUM_EXECUTABLE` to a compatible browser) and `ffmpeg` on your PATH with the `libwebp` and `libwebp_anim` encoders. `make check` type-checks the script without running the browser.

## Issues

**Design before code.** Do not write or change code of the web app for something people see or do before its design is written down. An issue for a new feature or a changed screen is ready to build when it has user stories, a description of its use and a mock-up. Start it from the [feature template](.github/ISSUE_TEMPLATE/feature.md): on GitHub choose **Feature or screen change**, or run `gh issue create --template "Feature or screen change"`. A tool that sends its own text uses the same headings.

- **User stories** say who wants what and why, with checks that a person can see to be true. They describe the outcome, not the code.
- **How it feels to use** follows one person from the start to the result: where they begin, each step, what they see right after a press, how they get back when something fails, and how they know it is done. Count the steps and remove those that are not needed. Think of a phone, a keyboard and a slow connection too.
- **The mock-up** shows what Factory looks like when the issue is done: pictures of each state with sample data, in the [style of Factory](docs/ux/taste.md), and a film of under ten seconds when something moves, opens or changes after a press. It may be rough, but it must settle where things are and what happens when someone uses them.
- **The app comes first.** Its code is the source for every part that exists. A drawing starts from today's running screen and the parts of [Factory UI](#start-a-mock-up-with-factory-ui), never from the mock-up of another issue, and it keeps everything the real screen shows. Under **What changes from today** the issue lists what is new, changed and removed. Colours and text sizes are named values of `frontend/src/styles/base.css`; any other value is new, or the app uses it without a name and it gets one. [This check](https://github.com/leehosanganson/dotfiles/blob/main/ai/.config/ai/skills/design-mockup/references/openpencil.md#check-the-drawing-and-read-its-values) finds text sizes and plain colours without a name. It cannot look inside a part that is a picture and does not read mixed colours (`color-mix`): compare those with the running app.
- **How to draw it:** copy the real screen into an open design tool, change it into the new screen, make one frame for each state, and export the pictures. [OpenPencil](https://github.com/open-pencil/open-pencil) (MIT licence) does this from the command line or by hand, and opens Figma's `.fig` files; any tool that saves `.fig` is fine. [These notes](https://github.com/leehosanganson/dotfiles/blob/main/ai/.config/ai/skills/design-mockup/references/openpencil.md) have the commands and a script that makes the film from the frames. [#1082](https://github.com/leehosanganson/factory/issues/1082) shows the result: a film, one picture for each state, and the design file.
- **Sizes are part of the drawing.** Under the pictures, a table gives each new or changed part its size at every window size that is drawn: height, inner space, space to the next part, corner and text size, in pixels with the name from `base.css`. Spaces are steps of `--space-1` to `--space-12`. Width is a number only when it is fixed; otherwise say the rule, such as "fills the column" or "at most 320". The words decide the width of a text. A shared part that does not change needs no row. The same check prints the table from the design file with `--sizes`.
- **Without a screen:** a code block with the command and its output, or the request and its answer, is the whole mock-up. It needs no design file or film.
- **A small change** inside an existing screen, such as a label or a gap, needs one picture of the new look and one check that a person can see to be true. A plan in the ticket or in the pull request is enough; it needs no separate issue, design file or film. The rules below that name the issue then mean this plan.
- **Where the files go:** on GitHub, drop the pictures and the film into the text. Add the design file, and from a command line the pictures and the film too, to the `mock-ups` branch in a folder named after the issue number and link it by its commit (`https://raw.githubusercontent.com/leehosanganson/factory/<commit>/<issue number>/<name>.png`), so that the picture in the issue never changes by itself. Make a film an animated WebP or GIF there, because a linked video does not play in an issue. [#1104](https://github.com/leehosanganson/factory/issues/1104) shows the result. That branch is never merged.

A fault, a question or work that nobody sees needs neither: say what happens, what should happen, and how to repeat it. When its repair changes what people see or do, design before code applies too, mostly as a small change.

### Start a mock-up with Factory UI

The current parts are in one place: [`library/factory-ui.fig`](https://github.com/leehosanganson/factory/tree/mock-ups/library) on the `mock-ups` branch. Take a copy of that file. After a change to a shared part, make it again with the commands below and replace the file there, together with its two pictures.

From `frontend/`, install the app dependencies with `npm ci` and Chromium with `npx playwright install chromium`. Install OpenPencil separately. These commands make a local file, not a page in Factory:

```sh
npm install --prefix /tmp/pencil --ignore-scripts @open-pencil/cli@0.19.0
OPENPENCIL_DIR=/tmp/pencil npm run library -- /tmp/factory-ui.fig
```

Open a copy of `factory-ui.fig` in OpenPencil. On **Screens**, duplicate the frame you want to change and put the copy beside the original. Choose **Ticket page**, **Ticket pop-up**, **Board**, **Inbox**, **Project** or **New ticket**. Each has a desktop (1440 × 900) and phone (390 × 844) version in light and dark. On longer pages, show the hidden **Window ends** layer to find the bottom of the first view. To build just two screens in all four versions, append `--screens "Board,Inbox"` to the command.

Edit words in the screen copy. A paragraph is one text with the app's line breaks; words with another style are texts of their own. The copy differs from the app in a few details, so do not draw these as changes: letters can be a pixel or two wider, the thin ring around some faces is missing, empty checkboxes look lighter in dark mode, and icons are pictures. Use **Parts** for new controls in the matching theme. The sample buttons have editable labels; other gallery samples are pictures. Screens use instances with separate editable content and list unmatched controls as named groups in the command output. Export just your changed frame. Name new, changed and removed parts under **What changes from today** in the issue.

Run from a clean checkout of the main commit you want to draw. The command builds the app in memory, uses sample answers instead of a Factory server, and prints the checked-out commit. It replaces the file only after a successful export. It does not publish the file or refresh other drawings. Run `node --test library.test.mjs` with Chromium installed to check part keys. Set `OPENPENCIL_DIR` as above to test the saved screens too.

## Making a feature

1. **Show the value.** Say who needs what outcome and why. Show alternative mock-ups, agree on one, and put it in the [issue](#issues) with the user stories and how it feels to use, before building it.
2. **Build the screens and write the journeys.** Turn each user story of the issue into steps and a visible outcome in [executable scenarios](frontend/journeys). Use sample data to try the screens and list what each needs from the server.
3. **Build the server.** Implement that contract, including permissions and failure cases. Update the [API description](docs/openapi/rest-api-v1.json) and connect the screens.
4. **Prove it with the journeys.** Run `make build` at the root, then `npm run test:journeys` in `frontend/`. Check that each scenario reaches the promised outcome against the real app.

### Every requirement keeps a test

A picture proves that a requirement was met once. A test keeps it true after later changes.

- **Each check of a user story has an automated test** that does what the person does and looks for what the check promises. Use a [journey](frontend/journeys) for the story. Use a browser test in `frontend/e2e/` for details such as layout, focus and awkward cases.
- **Mark a journey with its issue**, when there is one. Put `@issue-<number>` above the scenario, or above the feature when all its scenarios belong to one issue. From `frontend/`, `npx bddgen -c playwright.journeys.config.ts && npx playwright test -c playwright.journeys.config.ts --grep "@issue-1140(?![0-9])"` runs the journeys of one issue.
- **Do not weaken or remove such a test to make a change pass.** If the requirement itself changed, say so in the issue first, then change the test in the same pull request and name both there.
- **If a test cannot check it**, such as whether a colour looks calm, say why in the pull request. The picture is then the proof.

## Dashboard design

Follow the [style direction](docs/ux/taste.md) and the [UI design skill](.agents/skills/ui-design/SKILL.md) for any dashboard screen change, and run its [checklist](.agents/skills/ui-design/references/checklist.md) on 390px and 1280px screenshots in light and dark before review.

Git does not keep the built dashboard. `make build` and `make test` build it into `internal/web/assets/` when it is missing or older than its source, which needs Node.js 24. Plain `go build ./...` and `go test ./...` work without it: that `factory` shows a message instead of the dashboard, and the tests of the built files are skipped.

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

Prove every requirement of the issue in **End-to-end test evidence**. Use one row for each user story check and each line of "Done when": the requirement, how you tried it in the running app, what you saw, and the test that [keeps it true](#every-requirement-keeps-a-test). A line about documentation or tests needs only a link, no picture and no test of its own. Copy the requirement word for word, so that a reviewer can compare it with the issue.

- Something you can see: add a screenshot of the finished result. Show phone and desktop when the layout differs.
- Something that happens in steps or moves: add a short video of the whole step, about 5 to 20 seconds, that ends with the result.
- Nothing to see, such as an API or a command: add the command and its output.

Take pictures and videos from the running app with the final commit, not from a mock-up. Put each one beside its requirement with a one-line caption. Use test data only, because this repository is public. Do not commit these files to the branch; upload them in the description or link to them. When the issue has a mock-up of a screen, make one picture for each state with the mock-up on the left and the running app on the right. Both show the same sample data, window size and theme. Below it, list each difference: why it stays, or "none". When the issue has a table of sizes, a browser test measures each row in the running app with `expectSizes` and `expectGap` from `frontend/e2e/sizes.ts`; one pixel is rounding. A size that differs is repaired, or the table is corrected with the reason. Say openly which requirement is not done, not tried, or has no picture or test yet. If there is nothing to see at all, add the line `No picture: <reason>`; the format check needs a picture, a video or this line.

A reviewer opens the issue beside the pull request and compares each row with its picture and its test. They send the work back when a proof is missing or does not show the requirement, or when the result differs from the mock-up and nobody says why. A pull request that is only part of an issue lists what is left under **GitHub Issue**.

Keep each pull request scoped and reviewable; split unrelated work into separate pull requests where practical.

The **Pull request format** check tests this title and these section headings (at any Markdown heading level) on every pull request. It fails until the title ends with the number, and runs again when the title or description is edited. Both **Pull request format** and **CI result** are required checks for merging into `main`. Dependabot pull requests need only a `type(slice): description` title.

A pull request runs the tests its files can affect and publishes nothing:

| Changed files | Checks |
| --- | --- |
| Documents only | None of the tests. A few documents are read by tests, such as the OpenAPI file; those run the tests that read them. |
| Server only (`internal/`, `cmd/`) | Build, Go, PostgreSQL and sandbox tests, user journeys, the end-to-end suite, and the browser tests that read answers of the real server. |
| Web app only (`frontend/src/` and its tests) | Build, all browser tests, user journeys and the end-to-end suite. |
| Both, or anything else | Everything. |

[`classify-ci-changes.sh`](.github/workflows/classify-ci-changes.sh) holds the list, and its test fails when a test names a file outside its own part, by a path that starts with `../`, and that file would not run it. After a merge, `main` runs every check again and then builds and publishes the `dev` images. You do not need to wait for `main` before the next merge.

## Static analysis

Run `make test-changed` locally. It names the tests that passed, shows the output of each failed one once, and lists the failed ones at the end. Without `frontend/node_modules`, the unit tests of the web app are left to GitHub. GitHub runs the full applicable suites on every pull request, including drafts, following the path rules above. `make check` runs the separate formatting, borders, vet, lint and frontend checks.

`make test-changed` uses the Worker’s NUL-separated file list in `FACTORY_CHANGED_FILES` when supplied, without reading Git. Otherwise it compares the working tree, including new files, with the merge base of `origin/main` and `HEAD`. If the history is missing, fetch it first. The command fails rather than guessing a starting point. An empty list or a change without a matching local test prints `No tests were run` and the reason. The selector exits with code 77. Outside a Worker, Make reports this as a recipe error (exit 2); inside a Worker, the check is marked skipped.

The target uses the same Bash path classifier as GitHub. Ordinary documentation needs no local tests. The OpenAPI contract, live editing fixtures, Docker Compose and Kubernetes guides and the two frontend files read by Go tests select their Go consumers. Frontend changes also run the Node unit tests. The target does not install dependencies: have the Go modules cached and run `npm ci --prefix frontend` once before working on the web app.

Go changes run short tests in the changed packages and their direct importers. Test files and test data affect only their own package. Changes to `go.mod` or `go.sum` select every Go package. In `internal/api`, `internal/jobs`, `internal/server/runtime`, `internal/web` and `cmd/factory`, the target runs tests from changed or matching test files only. If none match, it still builds the package and its tests. SQL migrations also select tests about migrations and tests that mention the file. For excluded `dashboard` and `e2efake` files the target runs `go vet` with the tag when the required files are present. It reports missing dashboard assets and other excluded variants as GitHub-only checks. GitHub runs the full applicable suites.

To work on one rule at a time:

- **A rule of the web app**, such as what is shown, in which order, or when something counts as late: put it in a plain function without React and test it in `frontend/unit/`. `make test-frontend-unit` runs these tests in a few seconds, without a browser. Write this test before the screen that uses the rule.
- **A rule of the server:** `go test ./internal/<package> -run <test>`. On Linux, `make test-changed` uses memory for temporary databases when space allows.
- **What only a browser can show**, such as layout, focus, touch, and one path through the screen: a test in `frontend/e2e/`. Run the files of the screen you changed. A part that many screens share, such as a ticket's discussion, needs every file that opens it.

Then open the pull request as a draft: CI checks drafts too, and keeps the report of a failed browser test on the run's page. Mark the pull request ready when the checks pass.

`make lint` runs [staticcheck](https://staticcheck.dev/) at the version pinned by `STATICCHECK_VERSION` in the Makefile, with no module dependency. [`staticcheck.conf`](staticcheck.conf) lists the checks turned off for this repository and why; turn a check off there with a one-line reason rather than scattering `//lint:ignore` comments, and keep `//lint:ignore <check> <reason>` for a single deliberate exception, such as a test that passes a nil context on purpose. CI runs the same target in **Linux build, lint, and vet**, which **CI result** requires.

## Borders between the parts

Two checks keep one part of Factory from reaching into another. [`internal/borders`](internal/borders/borders_test.go) lists what each Go package may import and runs with `make test`. [`frontend/import-rules.mjs`](frontend/import-rules.mjs) keeps import loops and screens out of the web app's shared parts, and runs with `make frontend-check`. Both also list the links that should go one day; do not add to those. If a change really needs a new link between parts, add it in the same pull request and say why.

## Dependency vulnerabilities

Run `make vulncheck` before changing dependencies or the Go version. It runs [govulncheck](https://go.dev/doc/security/vuln/) (vulnerabilities your Go code can reach) and `npm audit --audit-level=high` for `frontend/` and `e2e/`. CI runs the same target in **Dependency vulnerabilities**, and **CI result** must pass before a pull request can merge into `main`. Dependabot proposes weekly minor and patch updates for Go modules, npm packages, GitHub Actions and Docker base images. Major versions, the Go image (which follows `go.mod`) and `@playwright/test` (which must match the pinned Playwright image) are upgraded by hand in a deliberate pull request.

## Commit attribution

Commit authorship and co-authorship must identify human contributors only. Do not set a tool or agent as the commit author/committer or add an agent `Co-authored-by` trailer, including `Factory Agent`. Contributors remain responsible for their commits; review or tool assistance does not constitute authorship. Pull-request CI rejects Factory Agent attribution in commit author/committer metadata or commit-message trailers.
