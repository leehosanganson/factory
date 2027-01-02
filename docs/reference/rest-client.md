# REST client

`factory rest` sends jobs to a Factory server and follows them from a terminal. For jobs on your own computer without a server, see [Detached jobs](jobs.md).

## Configuration

The file is `$XDG_CONFIG_HOME/factory/rest-client.json`, or `~/.config/factory/rest-client.json`. Put `--config <path>` right after the command to use another one.

```json
{"base_url": "https://factory.example.com", "token_file": "factory-token"}
```

| Setting | Rule |
| --- | --- |
| `base_url` | HTTPS. HTTP works only for loopback. |
| `token_file` | The raw token of your [principal](server-config.md#principals). Absolute, or relative to this file. |

Both files must be regular files that only you can read (`chmod 600`), not symbolic links. Never put the token in the URL, an argument or an environment variable.

## Commands

Flags come before the other arguments. A submitter reaches [their own jobs](job-api.md#permissions) and an operator all.

| Command | Does |
| --- | --- |
| `submit --repository <alias> [--idempotency-key <key>] <task>` | Queues a job. It may not be done when the command returns. |
| `issue --repository <alias> --issue-repository <owner/repo> <number>` | Queues a job from a [GitHub issue](#jobs-from-github-issues). |
| `get <job-id>`, `history <job-id>` | Shows a job or its events. |
| `watch [--poll-interval <duration>] <job-id>` | Follows a job until it ends. Ctrl-C stops the watching, not the job. |
| `cancel <job-id>` | Asks a job to stop. The agent may run on for a while. |
| `list --mine [--limit <1..100>] [--cursor <cursor>]` | Lists the jobs of a submitter. |
| `list [--limit <1..100>] [--after <n> --snapshot <n>]` | Lists all jobs. Operator. |
| `operations` | Shows [job counts](server-health.md#operations). Operator. |
| `issue-provenance <job-id>` | Shows the GitHub issue of a job. |
| `provider-recovery <job-id>`, `reconcile <job-id>` | [Checks an interrupted publication](../guides/interrupted-work.md). Operator. |
| `disposition --confirm <failed\|canceled> <job-id>` | Closes an interrupted job. Operator. |

Every command takes `--json`: output with `"schema_version": 1`, without task text, paths or credentials. Only the preview of `issue` contains the task.

If `submit` breaks off before you see a job ID, repeat it with the same `--idempotency-key` so that the work is not done twice. For this, choose a key yourself from the start.

## Jobs from GitHub issues

`issue` reads the issue with `gh`, so you must be signed in there.

1. Run the command. It shows the issue and its version, and sends nothing.
2. Read the text: it becomes the agent's task.
3. Run it again with `--confirm-version <sha256>`.

The client reads the issue again and refuses a changed or closed issue and a pull request. It makes its own idempotency key and refuses `--idempotency-key`. The task has at most 256 KiB and the title 4 KiB.

The result is a job without a ticket. The server stores the link to the issue as the client gives it and does not check it on GitHub.

| Answer | Cause |
| --- | --- |
| 409 `issue_provenance_conflict` | This issue already has a ticket or a job. |
| 400 `invalid_request` | The server does not show you this source. |
