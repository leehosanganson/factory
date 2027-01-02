# Detached jobs

`factory implement`, `factory tidy` and `factory monitor` run in the background on your computer, without a server. `factory job` shows and stops them. Their files are in `${XDG_STATE_HOME:-~/.local/state}/factory/detached-jobs`.

## Commands

| Command | Does |
| --- | --- |
| `factory job start <implementation\|tidy\|monitor> "<text>"` | Starts a job. |
| `factory job list` | Lists jobs. |
| `factory job get <id>` | Shows one job. |
| `factory job logs <id> [--follow]` | Prints its log. |
| `factory job attach <id>` | Follows its output. Ctrl-C leaves the job running. |
| `factory job watch <id>...` | Shows the state of one or more jobs until they end. |
| `factory job stop <id>` | Asks it to stop. It may run on for a while. |

| Option of `list` | Effect |
| --- | --- |
| `--status <status>`, `--type <type>`, `--limit <n>` | Shows fewer jobs. |
| `--scan-limit <n>` | Reads only `n` job folders, in the order of the file system. Newer jobs can be missing. |
| `--json [--details]` | See [JSON](#json). |

## States

| Status | Meaning |
| --- | --- |
| `queued`, `running` | Starting or at work. |
| `complete` | The agent ended without an error. This does not prove that the change is right. |
| `closed` | A monitor ended because its pull request was closed. |
| `failed` | It ended with an error. |
| `stopped`, `cancelled` | Someone stopped it. |
| `interrupted` | Its process is gone. |
| `recoverable_failure` | A monitor could not reach GitHub. |

A job counts as interrupted after 30 seconds without a sign of its process. Factory never starts it again: check its worktree first, then start a new job.

## Settings

These are in `~/.config/factory/config.json`.

| Setting | Default | Rule |
| --- | --- | --- |
| `detached_job_max_concurrency` | no limit | 1 to 64 running jobs of all types. Above it, a new job is refused and not queued. |
| `worktree_parent` | `../{repo}.worktrees` | Where worktrees go. Must be outside the checkout. |

## JSON

`list --json` prints `{"schema_version": 1, "jobs": [...]}` and `get --json` prints `{"schema_version": 1, "job": {...}}`.

| Field | Meaning |
| --- | --- |
| `id`, `type`, `status` | `type` is `implementation`, `tidy` or `monitor`. |
| `created_at`, `updated_at`, `started_at`, `ended_at` | Times. Missing when not known. |
| `publication_status` | `published`, `unpublished` or `no-op`. Only for an implementation. |
| `details` | With `--details`: `sessions`, `status_calls`, `active_pi_subprocesses`. |
| `scan` | With `--scan-limit`: `scanned`, and `has_more` when folders were left out. |

The output has no task text or paths. New fields can appear within version 1.

## Clean up

Factory keeps the job records. It removes the worktree of an implementation only after it published the result. **Look at any other worktree before you delete it: it can hold the only copy of the work.**

```sh
git -C <worktree> status
git -C <worktree> log --oneline -5
git worktree remove <worktree>
git branch -d <branch>
```

Do not use `--force` or `-D` unless you want to lose the work. Then delete the folder of that one job in `detached-jobs`, only when it is not running.

## See also

[Implementation](implementation.md), [tidy](tidy.md), which never commits or pushes, and [monitor](monitor.md) describe each kind of job.
