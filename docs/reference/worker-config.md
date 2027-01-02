# Standalone Worker JSON

Use a [separate config](../guides/add-a-computer.md#manual-configuration-instead-of-joining). Duplicate, unknown, server-only and trailing data fail startup. Restart after changes including certificate or secret rotation.

## Required fields

| Field | Constraint |
| --- | --- |
| `controller_base_url`, `shared_secret_file` | [Transport and keys](worker-keys.md); absolute secret path. `server_certificate_file` pins HTTPS leaf instead of system trust |
| `worker_id` | Stable [protocol ID](worker-protocol.md#assignment). Move with state only; never reuse on empty computer |
| `repositories` | Alias to absolute canonical Git worktree root. Alias ≤64 ASCII alphanumeric or `_-`, first alphanumeric |
| `harness_profiles` | [Adapters and repository permissions](agent-adapters.md) |
| `limits.job_timeout` | Positive duration ≤24h |
| `limits.harness_output_bytes` | 1 byte–16 MiB. Task ≤256 KiB |

## Optional settings

| Field | Constraint |
| --- | --- |
| `max_concurrent_jobs` | Integer 1–8, default 1 across all agents. Generic requires 1. Reserve compute, disk and distinct test ports per concurrent build |
| `former_worker_ids` | ≤16 distinct previous IDs, oldest first, excluding current. Use only on rename with state retained. Original Worker takes precedence for 2 minutes after last contact. Shared key holders can assert these identities |
| `host_sandbox` or `sandbox` | [Host](host-sandbox.md) or [Docker](docker-sandbox.md), neither by default |
| `verification_checks`, `auto_checks` | [Project checks](project-checks.md) |
| `provider`, `commit_name`, `commit_email` | [Publishing](publishing.md) |

## Projects folder

| `projects_folder` | Absolute root. **Without confinement agents can edit other projects, including ignored secrets** |
| --- | --- |
| Limits | 50 projects, 5000 files and 200 MiB per project. Native session jobs only; no zip |
| Sync | Every 5s, rescan every 30s. One action at once; unclaimed or delivered actions older than 2 minutes expire |
| Git safety | Reject symlinks, escaping paths and tracked secret-looking files. Hooks, system/global config disabled. Local settings allowlisted; drivers, includes, helpers, hooks or worktree overrides cause `unsafe_git_config` |
| Result | `Factory <factory@localhost>` on `factory/<first eight job ID characters>`. Follow-ups include outstanding earlier changes, not applied or undone work. Unacknowledged result may republish unchanged commit on new branch |
| Apply | Requires `branch_checks` like Undo. Clean project, no overwrite of ignored/untracked files. Non-fast-forward merge unless already included. Detached start, different branch or missing source record requires confirmation of current branch. Never switches branches; **avoid concurrent switches** |
| Undo | Only on recorded branch while change is latest. No history rewrite. Restart loses action status: Apply may reappear. Older workspace without `refs/factory/published` cannot recover last publication |

## Files of finished tickets

| `workspace_retention` | Default 24h after merge/completion; 0 removes delay. Scan at startup and hourly |
| --- | --- |
| Removal | Deletes private checkout, branch and session only with Controller confirmation, no pending delivery, clean files and all commits sent including stash/reflog or equivalent squashed content. **Ignored files do not prevent deletion** |
| Keep | Busy, uncertain, unsent, download-only, nested or bare repo, submodule, linked worktree, shared Git data or mount. Folder projects need result reachable from independent project branch/tag; project itself unchanged |
| Reopen | Reuses retained state. After removal starts from current project, **merge outstanding PR first** if needed |

## Web research

| `web_research` | Native Workers only, outside sandbox. Absent means off; strict, no nulls |
| --- | --- |
| `enabled` | Required. When true require `kind: "searxng"` with JSON enabled, no key |
| `search_url` | HTTP(S) including private hosts, ≤2048 bytes, no credentials, query or fragment. Receives trimmed notebook request (≤1024 bytes) |
| `max_searches`, `max_pages` | 1–5 (5), 1–10 (8). Hand-off makes one search, 60s including pages |
| Result pages | Public HTTP(S) ports 80/443, ≤3 revalidated redirects. HTML/text only, 10s and 2 MiB including decompressed, keep 200 KiB text. Logs host and counts only |
| Claim | Ready folder notebook with `web_research` reported on sync and claim, or [database capability](worker-protocol.md#database-notebook-proposals). Saves before execution; grants no sandbox network |
