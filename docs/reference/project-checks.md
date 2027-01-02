# Project checks

Checks execute project code, not just trusted commands. A reduced environment is not isolation. Run under a restricted account and never put secrets in commands or output.

## Selection

| Priority after successful execution | Behavior |
| --- | --- |
| Notebook | No checks, even required ones |
| `verification_checks` | Operator argv arrays, ≤16 commands, 1–32 nonempty elements and ≤16 KiB per command. Sequential, stop on failure. Required failure or timeout blocks publication and normally fails job; questions retain result without publication |
| Project `checks_preset` | Operator choice: `none`, `website` or default `automatic`. Requires `checks_presets: true`; older peers use automatic. Upgrade Controller first |
| `auto_checks` | Enabled unless false. Disabling removes automatic website fallback too. Detection advisory: even failure or timeout permits publication |
| Deadlines | 15 minutes per command, 40% of remaining time for all checks. Docker uses earlier job/container deadline. Update Controller first, then Worker and helper together: older helpers lack aggregate limit or reject skip instruction |

| Automatic detection | Up to four, ordered tests, lint, vet |
| --- | --- |
| Makefile | Wins per ID. Prefer test-changed over test, lint over check. With test-changed skip package scripts and complex lint recipes |
| go.mod | Go on PATH: go test and vet ./... |
| package.json | Installed node_modules and lockfile runner on PATH (pnpm, yarn or npm). Test and lint scripts excluding default stub |
| Website | Automatic only without detected commands, or explicit. Advisory local links in .html/.htm; ≤100 pages, 512 KiB each, 5000 lookups. Symlinks leave incomplete. Detail can expose paths |

## When an answer needs no checks

Skip advisory checks only with no previous draft to deliver, unchanged HEAD, clean index and clean status including untracked files without warnings. Hand-ins alone don't count. Uncertainty, empty commits and staged changes run checks. Docker needs both helper and host confirmation. Required checks still run.

| Environment | Meaning |
| --- | --- |
| `FACTORY_CHANGED_FILES` | Fresh external NUL-separated relative paths including additions/deletions beyond display cap. Empty file: no changes. Empty variable: unavailable; older Workers may omit |
| Baseline | Host: merge base with default branch, fallback publication/download start. Docker: this input snapshot. Clean Update: fetched project commit on both. Host sandbox hides .git |
| `FACTORY_CHECK_SKIPPED` | Create named directory **and exit successfully** to skip. Exit code alone insufficient. Records not_completed, continues, approval needs confirmation |
| Required | Worker PATH, project PWD, worktree HOME on host or separate Docker home |
| Advisory | Disposable HOME/TMPDIR/GOPATH, persistent 0700 shared check-cache for Go, XDG and npm. Cleanup removes created paths only; edits and cleanup failures may enter results |
| `FACTORY_CHECK_CACHE_BYTES` | Positive override after restart. Default 10% disk capped at 8 GiB. Reserve 5% up to 2 GiB free. Evicts least recently used, whole modules, never while busy. Temporary overruns possible; insufficient space can prevent checks |

## What a check printed

| Evidence | Limit or audience |
| --- | --- |
| Names | Ordered `check-01` through `check-16` or unique tests, lint, vet, build; never mix. Outcomes passed, failed, canceled, not_completed |
| Combined stdout/stderr tail | Passed 1 KiB/15 lines; otherwise 4 KiB/60 lines. Whole lines except >64 KiB. Strip controls, invisible formatting and known secrets. Website: timing only |
| Exposure | Only changed-line readers on run detail. Not lists, events, logs, notifications or PR. Duration (ms) follows result. Command description ≤200 bytes only in dashboard operator's own job/thread views; **PR publishes commands** |
| Redaction gaps | Worker Controller secret and provider token covered; built-in/legacy include configured API, provider, webhook, sign-in, Worker API, model encryption secrets and DSN password. Do not rely on masking <8 characters, TLS keys, project secrets, encoded or split values |
| Loss | Secret hold removes output. Capacity or older Controller (400/413) may drop details. Stop keeps prior results and timeout reasons; active check canceled or unfinished. Lost lease prevents submission even for completed checks |

For setup warnings fix the named environment and directly run a passing check using that tool. Make success alone need not prove use. Go must meet the highest reported minimum. Restart or rename does not clear warnings.
