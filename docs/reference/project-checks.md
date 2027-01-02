# Project checks

Commands that a Worker runs after the agent, such as tests. **They run code that the agent may have changed.** Without a sandbox that code can do everything the account of the Worker can. Put no secrets in commands.

## Selection

| Priority after successful execution | Behavior |
| --- | --- |
| Notebook | No checks, even required ones |
| `verification_checks` | Your commands, each a list of 1–32 arguments and at most 16 KiB; at most 16 commands. They run in order until one fails. **A failure or timeout stops the publication and fails the job** |
| `checks_preset` of the project | `automatic` (default), `website` or `none`. Counts only without `verification_checks` |
| `auto_checks` | On unless `false`. Finds the checks of the next table. **They are only information: a failed one does not stop the publication** |
| Time | 15 minutes for each command, and for all together 40% of the time the job has left |

| Automatic detection | Up to four, ordered tests, lint, vet |
| --- | --- |
| Makefile | Wins per ID. Prefer test-changed over test, lint over check. With test-changed skip package scripts and complex lint recipes |
| go.mod | Go on PATH: go test and vet ./... |
| package.json | Installed node_modules and lockfile runner on PATH (pnpm, yarn or npm). Test and lint scripts excluding default stub |
| Website | Automatic only without detected commands, or explicit. Advisory local links in .html/.htm; ≤100 pages, 512 KiB each, 5000 lookups. Symlinks leave incomplete. Detail can expose paths |

## When an answer needs no checks

Automatic checks are left out when Git shows that the run changed nothing and no earlier change waits. Your `verification_checks` always run.

## What a check gets

| Variable or folder | Meaning |
| --- | --- |
| `FACTORY_CHANGED_FILES` | A file with the changed paths, separated by NUL. An empty file: nothing changed. An empty or missing variable: not known, so run everything |
| Changed since | The common commit with the default branch. In the Docker sandbox: the start of this run |
| `FACTORY_CHECK_SKIPPED` | To say that a check had nothing to do, create a folder at this path and exit with 0. It counts as `not_completed`, and a person must confirm it at approval |
| `verification_checks` | PATH of the Worker. HOME is the worktree, in Docker a separate folder |
| Automatic checks | Temporary HOME, and a cache for Go, npm and XDG that stays. New files they make are deleted; **changes to existing files can end up in the result** |
| `FACTORY_CHECK_CACHE_BYTES` | Set on the Worker: size of that cache. Default 10% of the disk, at most 8 GiB. The Worker keeps 5% of the disk free, at most 2 GiB, and runs no check without that space |

## What a check printed

| Evidence | Limit or audience |
| --- | --- |
| Names | Ordered `check-01` through `check-16` or unique tests, lint, vet, build; never mix. Outcomes passed, failed, canceled, not_completed |
| Combined stdout/stderr tail | Passed 1 KiB/15 lines; otherwise 4 KiB/60 lines. Whole lines except >64 KiB. Strip controls, invisible formatting and known secrets. Website: timing only |
| Who sees it | People who may see the changed lines of the run. Not in lists, events, logs or the pull request. **The commands themselves do appear in the pull request** |
| Hidden in the output | The Worker's own secret and its provider token. **Not hidden**: secrets of your project, TLS keys, values under 8 characters, and encoded or split values |
| No output | A change held for a secret, an older Controller, or a lost Worker |

When Factory warns that a tool is missing on a computer, install it there. The warning goes after a check that uses the tool passes. A restart does not clear it.
