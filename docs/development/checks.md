# Tests and checks

## On your computer

| Command | Does |
| --- | --- |
| `make test-changed` | Short unit tests that your changes can affect |
| `make check` | Format, borders, documentation, vet, lint and frontend checks |
| `make test-frontend-unit` | Rules of the web app in `frontend/unit/`, without a browser |
| `go test ./internal/<package> -run <test>` | One rule of the server |
| `make e2e-spec SPEC=e2e/theme.spec.ts` | One browser test file, after `make build` |

Put a rule of the web app in a plain function without React and test it in `frontend/unit/`. Use `frontend/e2e/` for what only a browser shows. A part that many screens share needs every file that opens it.

Run the journeys of one issue in `frontend/`:

```sh
pnpm exec bddgen -c playwright.journeys.config.ts
pnpm exec playwright test -c playwright.journeys.config.ts --grep "@issue-1140(?![0-9])"
```

Make divides Go tests over your cores and leaves one free; `FACTORY_TEST_PROCESSES=2` lowers that. `make build` and `make test` build the web app into `internal/web/assets/` when it is missing or old, which needs Node.js 24 and [pnpm](packages.md). Plain `go build ./...` works without it, but that `factory` shows a message instead of the web app.

### How test-changed chooses

It compares the working tree with the merge base of `origin/main` and `HEAD`, or reads NUL-separated paths from the file that `FACTORY_CHANGED_FILES` names. It fails when the history is missing: fetch first. It installs nothing.

| Changed | Runs |
| --- | --- |
| Go file | Short tests of the package and its direct importers |
| Go test or test data | Its package only |
| `go.mod`, `go.sum` | All Go packages |
| Go file in `internal/api`, `internal/jobs`, `internal/server/runtime`, `internal/web`, `internal/worker/runtime`, `cmd/factory` | Changed and matching test files only; without a match, it builds the package and its tests |
| SQL migration | Also the tests about migrations or that file |
| Files with the tags `dashboard` or `e2efake` | `go vet` with the tag; without the built web app, some are checked only on GitHub |
| `frontend/` | Node unit tests, if `frontend/node_modules` exists |
| Ordinary documents | Nothing |

With nothing to run, it prints `No tests were run` and the reason. The selector exits with 77, which Make reports as 2; a Worker marks the check as skipped.

## On GitHub

**Quick answer** comes first, about two minutes after a push when GitHub has a free computer: format, vet, the web app's rules and build, and at most one minute of `make test-changed`. A review can start then; only **CI result** allows the merge.

A pull request, also a draft, runs the tests its files can affect and publishes nothing:

| Changed files | Checks |
| --- | --- |
| Ordinary `.md` files only | The checks that always run: format, authors, known vulnerabilities, documentation, **CI result**. Documents that tests read or the app embeds run more |
| A page in `workers/` | Build. A changed `worker.json` runs the server checks too |
| Server only (`internal/`, `cmd/`) | Build, Go, PostgreSQL, sandbox, journeys, end-to-end, and the browser tests that read real answers |
| Web app only (`frontend/src/` and its tests) | Build, all browser tests, journeys, end-to-end |
| Both, or anything else | Everything |

[`classify-ci-changes.sh`](../../.github/workflows/classify-ci-changes.sh) holds the list. `main` runs everything after a merge, then publishes the `dev` images. One run goes at a time; of those that wait, only the newest stays. You do not need to wait for it.

**Changed browser tests, five times** runs each browser test you add or change five times on a slowed page and stops at the first failure. It leaves out journeys, sign-in tests and picture tests. To repeat it in `frontend/` after `make build`:

```sh
node e2e/changed-tests.mjs origin/main
FACTORY_E2E_SLOWDOWN=4 pnpm run test:e2e:main --repeat-each=5 --retries=0 <the printed tests>
```

Stop when the first command prints nothing: without names, the second runs every browser test. When a check fails twice for the same reason, repair the cause before other work.

## Awkward samples

[`awkward-samples.ts`](../../frontend/e2e/awkward-samples.ts) holds crowded examples of the Board and a ticket. Add each new mark, label or block to them. Draw them for phone, iPad and computer, light and dark, in `frontend/`:

```sh
SHOTS=<folder> pnpm run test:e2e:main e2e/awkward-tickets.spec
```

## Lint

`make lint` runs [staticcheck](https://staticcheck.dev/) at `STATICCHECK_VERSION`. Turn a check off in [`staticcheck.conf`](../../staticcheck.conf) with a reason. Use `//lint:ignore <check> <reason>` only for a single deliberate exception.

## Borders between the parts

| File | Rule | Runs with |
| --- | --- | --- |
| [`internal/borders`](../../internal/borders/borders_test.go) | What each Go package may import | `make test` |
| [`import-rules.mjs`](../../frontend/import-rules.mjs) | No import loops; no screens in shared parts | `make frontend-check` |
| [`typed-values.mjs`](../../frontend/typed-values.mjs) | Sizes and colours use the names in `frontend/src/styles/base.css`; see [taste](../ux/taste.md) | `make frontend-check` |

Each lists old exceptions; do not add to them. If a change needs a new link between parts, add it in the same pull request and say why. After you remove typed values, run `pnpm run typed-values` in `frontend/`.

## Who uses a function

```sh
make code-map
make code-users NAME=followupStep
```

The map takes about a minute and needs Nix. It is made by [graphify](https://github.com/Graphify-Labs/graphify) on your computer, without an AI service, and stays in `bin/code-map`. For a name in several places, give one of the printed results: `NAME='internal/jobs/thread_jobs.go::.AdmitThreadJobAs()'`. It misses calls through a Go interface and many tests, so search the text too before you remove something. Do not run `graphify install`: it changes the agents' instruction files and adds hooks.
