# Standalone Worker JSON

Settings of `factory worker remote`. [Example](../guides/add-a-computer.md#manual-configuration-instead-of-joining). An unknown or repeated field stops the start. Restart the Worker after each change, also of a certificate or secret file.

## Required fields

| Field | Constraint |
| --- | --- |
| `controller_base_url`, `shared_secret_file` | [Transport and keys](worker-keys.md); absolute secret path. `server_certificate_file` pins HTTPS leaf instead of system trust |
| `worker_id` | [1–128 characters](worker-protocol.md#assignment), different for each Worker. It belongs to the state folder with the files of open tickets: move both together, and never give the ID to a computer without that folder |
| `repositories` | Alias to absolute canonical Git worktree root. Alias ≤64 ASCII alphanumeric or `_-`, first alphanumeric |
| `harness_profiles` | [Adapters and repository permissions](agent-adapters.md) |
| `limits.job_timeout` | More than 0, at most 24h. Join and install write 5m |
| `limits.harness_output_bytes` | 1 byte to 16 MiB. A task has at most 256 KiB |

## Optional settings

| Field | Constraint |
| --- | --- |
| `max_concurrent_jobs` | Integer 1–8, default 1 across all agents. Generic requires 1. Reserve compute, disk and distinct test ports per concurrent build |
| `former_worker_ids` | At most 16 earlier IDs, oldest first, without the current one. Only after a rename with the same state folder. **Never an ID that another Worker uses**: this Worker would get its tickets without their files. A Worker that still uses the ID goes first until 2 minutes after its last contact |
| `host_sandbox` or `sandbox` | [Host](host-sandbox.md) or [Docker](docker-sandbox.md), neither by default |
| `verification_checks`, `auto_checks` | [Project checks](project-checks.md) |
| `provider`, `commit_name`, `commit_email` | [Publishing](publishing.md) |

## Projects folder

`projects_folder` is an absolute path. Each folder in it is a project that people can open in Factory.

**Without the host or Docker sandbox, an agent can read and change all projects in the folder, also ignored files such as `.env`.** Factory does not commit or publish files that look like secrets, but that does not hide them from the agent.

| Subject | Rule |
| --- | --- |
| Limits | 50 projects; 5000 files and 200 MiB each. A change is not offered as a ZIP |
| Sync | Every 5 seconds, with a full scan every 30. One action at a time. An action that waits 2 minutes expires and never runs |
| Refused projects | Tracked files that look like secrets, links that leave the project, and Git settings that can start programs (`unsafe_git_config`): filters, drivers, includes, hooks, credential helpers. Remove them to use the project |
| Result | A commit by `Factory <factory@localhost>` on the branch `factory/<first 8 characters of the job ID>`. A follow-up builds on the earlier change of the ticket |
| Apply | Merges that branch with a merge commit. Refused when the project has uncommitted changes, or the merge would overwrite an untracked or ignored file. If the open branch is not the one the work started from, you must confirm it. **Do not switch branches during Apply**: Factory cannot prevent a merge into the wrong one |
| Undo | Only on the same branch, while the change is the latest commit. It adds a commit and keeps the history |
| After a restart of the Controller | A change can be offered for Apply again. Applying it twice changes nothing |

## Files of finished tickets

The Worker deletes its copy of a merged or completed ticket, with the branch and the agent's session, after `workspace_retention`: default `24h`, `0` for at once. It looks at the start and every hour.

| Case | Result |
| --- | --- |
| Everything was sent: no changed file, no commit left, also not in a stash or the reflog | Deleted. **Files that Git ignores are deleted too** |
| Unsent changes, a result that is only a download, or a delivery that waits | Kept. The Worker log names the ticket and the reason |
| The copy has a submodule, another repository, a linked worktree or a mount | Kept |
| Folder project | Only the copy is deleted, once a branch or tag in your project holds the result. Your project stays as it is |
| The ticket is opened again | Goes on in the copy if it is still there. Otherwise it starts from the project, without work in an open pull request: **merge that first** |

## Web research

The Worker itself searches the web before a notebook agent starts, when the person asked for it. It gives the sandbox no network access. Off by default.

| `web_research` | Constraint |
| --- | --- |
| `enabled`, `kind` | `true` and `searxng`. Turn on the JSON output of SearXNG. It must need no key |
| `search_url` | HTTP(S) including private hosts, ≤2048 bytes, no credentials, query or fragment. **It gets the first 1024 bytes of the request** |
| `max_searches`, `max_pages` | 1–5, default 5, and 1–10, default 8. A hand-off makes one search and has 60 seconds for all pages |
| Pages | Public addresses on ports 80 and 443 only, also after each of at most 3 redirects. HTML or text, 10 seconds and 2 MiB each, of which 200 KiB of text stay. The log holds the host and counts |
