# Server configuration

The JSON file of `factory server --config <absolute path>`, for an operator who runs the binary without an installer. [Docker Compose](../features/docker-compose.md), [Kubernetes](../features/kubernetes.md) and [NixOS](../guides/nixos-server.md) write this file for you.

## Example

```json
{
  "mode": "local_process",
  "listen_address": "127.0.0.1:8080",
  "repositories": {"widget": "/srv/factory/checkouts/widget"},
  "harness": {
    "executable": "/usr/local/bin/pi",
    "args": ["-p", "--no-session", "--append-system-prompt", "{system_prompt}", "{task}"]
  },
  "api_key_file": "/var/lib/factory/secrets/api-key",
  "principals": [
    {"id": "alice", "role": "submitter", "token_file": "/var/lib/factory/secrets/alice-verifier.json", "enabled": true},
    {"id": "factory-operator", "role": "operator", "token_file": "/var/lib/factory/secrets/operator-verifier.json", "enabled": true}
  ],
  "persistence": {"backend": "sqlite", "path": "/var/lib/factory/state/server/jobs.db"}
}
```

The file is strict JSON of at most 1 MiB. Unknown or duplicate fields, `null` and trailing text stop the start. Changes need a restart. `factory server doctor --config <path>` [checks the file](server-health.md#server-doctor) without starting a server.

## Main settings

| Setting | Default | Rule |
| --- | --- | --- |
| `mode` | required | Only `local_process`. |
| `listen_address` | `127.0.0.1:8080` | Use TLS and network controls before you listen beyond loopback: this port has no TLS. |
| `repositories` | required | Alias to absolute path. See [Repositories](#repositories). |
| `harness.executable`, `harness.args` | required | The agent program. `{task}` and `{system_prompt}` must each appear exactly once, with no other braces. |
| `api_key_file` | required | The shared operator key, principal `legacy-shared`. It stays valid next to named principals. |
| `principals` | required | At least one enabled operator. See [Principals](#principals). |
| `execution.mode` | `local` | `kubernetes` is refused. |
| `work_copy_days` | 7 | 1 to 365. Days after a ticket is completed until the server deletes its copy of the code changes. `FACTORY_WORK_COPY_DAYS` overrides it. |
| `workers_enabled` | `true` | `false` serves the API without running agents here. |
| `worker_id` | `factory-<pid>` | 1 to 128 letters, digits, `.`, `_`, `:` or `-`. Starts with a letter or digit. |
| `auto_checks` | `true` | `false` turns off the checks that Factory detects in a project. |
| `verification_checks` | none | Command arrays run after the agent. At most 16 commands, 32 elements each, 16 KiB in total each. Without them, the check choice saved for the project applies. |
| `parallel_subtasks.enabled` | `false` | Lets one job run parts side by side. |
| `parallel_subtasks.max_concurrency` | 4 | 1 to 8 for each job, apart from `limits.workers`. |
| `web_research` | off | Accepted and checked, but has no effect on the server. |

Other blocks have their own pages:

| Block | Page |
| --- | --- |
| `persistence`, `file_store` | [Server storage](server-storage.md) |
| `web_ui` | [Server sign-in configuration](server-sign-in-config.md) |
| `provider`, `github_webhook` | [Server publishing configuration](server-publishing-config.md) |
| `worker_listener`, `worker_controller` | [Worker listener](worker-listener.md) |
| `remote_worker_api` | [Workers](../features/rest-worker.md) |

## Repositories

An alias has 1 to 64 letters, digits, `_` or `-`, and starts with a letter or digit. The path must be the canonical root of a Git working tree. A linked worktree works. A subdirectory, a bare repository or a path through a symbolic link is refused.

A server that runs agents itself checks every repository before it opens the port. With `workers_enabled: false` it does not. Callers choose an alias and never a path.

## Principals

| Field | Rule |
| --- | --- |
| `id` | At most 128 characters, same set as an alias. `legacy-shared` is reserved. |
| `role` | `submitter` or `operator`. |
| `token_file` | The verifier file below. |
| `enabled` | Required. `false` refuses the token. |
| `display_name` | Optional, 1 to 80 characters. |

An operator sees and controls all jobs and tickets. A submitter works within the limits in [Ticket API](ticket-api.md#permissions) and [Job API](job-api.md#permissions). The shared key has operator rights, so give people and programs their own principal.

The verifier file holds a digest and never the token:

```json
{"version": 1, "principals": [{"id": "alice", "token_sha256": "<64 lowercase hex digits>"}]}
```

[Run a server from the binary](../guides/rest-server.md) has the commands that make a token and its verifier.

## Limits

| `limits` setting | Default | Maximum |
| --- | --- | --- |
| `request_body_bytes` | 512 KiB | 2 MiB |
| `task_bytes` | 256 KiB | 256 KiB, and not above `request_body_bytes` |
| `queue_capacity` | 32 | 1,024 |
| `workers` | 2 | 64 |
| `job_timeout` | 30m | 24h |
| `harness_output_bytes` | 1 MiB | 16 MiB |
| `max_events_per_job` | 200 | 200 |
| `max_records` (memory only) | 1,000 | 1,000. The oldest finished jobs are dropped to make room. |
| `registry_bytes` (memory only) | 256 MiB | 256 MiB |

With memory storage, `queue_capacity` and `workers` cannot exceed `max_records`. Processes that share one PostgreSQL need the same `limits.workers`.

## Secret files

Every path to a secret is absolute, and the file is one of:

| Owner | Mode | Symbolic link |
| --- | --- | --- |
| The server's user | No access for group or others, `0600` or less | Refused |
| root | Not writable by group or others | Allowed, as in a Kubernetes Secret volume |

For a Kubernetes Secret volume, set `defaultMode` to `0400`, or `0440` with `fsGroup`: the default `0644` lets every process in the container read them. Use files and not environment variables, which show up in process lists and crash dumps.

The webhook secret and the Worker secret need 32 to 4,096 bytes.

## Security

Agents run with the authority of the server's account. A process, a worktree, a Nix shell and a container are not a sandbox. Run only repositories and agent programs that you trust with that account.
