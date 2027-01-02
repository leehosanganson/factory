# Docker sandbox

[Standalone HTTP Workers](worker.md) run agents in fresh containers, never falling back to the host. A sandbox limits access; it does not make arbitrary code safe. **Docker daemon access controls the host**; use a separate Linux machine for a public service.

## Worker settings

| `sandbox` field | Constraint or default |
| --- | --- |
| `enabled` | Off unless true. Cannot combine with host sandbox |
| `image` | Pin `name@sha256:<digest>` or `sha256:<image ID>`, 64 hex digits. Preflight pulls missing registry image only. Rebuild missing local image |
| `docker_binary` | Absolute path, default docker on PATH. `DOCKER_HOST` selects daemon |
| `runtime` | `auto` prefers runsc (gVisor), otherwise daemon default. Explicit runsc or runc. `require_gvisor` excludes runc and fails without gVisor |
| `limits.memory_bytes`, `scratch_bytes` | 4 GiB and 2 GiB. No swap. Scratch counts toward memory and must be smaller |
| `limits.cpus`, `pids` | 1 core, 256 processes |
| `limits.run_timeout` | Positive duration, defaults to job timeout and cannot exceed it. **Leave one minute below 24h**: Worker adds 60s to grant lifetime, gateway refuses over 24h |
| `gateway.admin_url` | HTTPS origin or HTTP on loopback or with `allow_insecure_http` on trusted network only. Absolute `admin_secret_file` for [gateway administration](model-gateway.md) |
| `gateway.url` | Attempt network origin, host must match `gateway.container` name |
| `gateway.max_requests`, `gateway.max_bytes` | Nonnegative shared attempt budget. Zero or absent uses gateway defaults |
| `logins` | Optional [operator credentials](../guides/sandbox-login.md). Exposes login to job code |

## Preflight and sweep

- **Unique Worker IDs per daemon**: startup removes containers and networks carrying that Worker's labels, including running work of duplicate IDs. Sweep failure blocks startup.
- Requires Linux Docker with seccomp active, verified image, gateway health and successful network probe. Without gVisor, missing AppArmor and SELinux warn only. Increase daemon default-address-pools on exhaustion; warning below about eight free pools.
- Each internal bridge connects only attempt and gateway, no host IPv4. Depends on Docker disabling IPv6 per interface (tested on Docker 29; preflight does not verify). No host mounts, Docker socket or published ports.
- Claims and heartbeats refresh daemon and gateway checks after 20s, timeout 5s. Failed health stops new assignments. Model validation runs inside image, up to 3 minutes.

## Which harnesses can use it

| Adapter | Providers |
| --- | --- |
| `claude` | Anthropic. Host subscription ignored unless opted in |
| `codex` | OpenAI Responses API over HTTP, no WebSocket |
| `opencode`, `pi` | Anthropic or OpenAI. Pi uses OpenCode's model list |
| `gemini` | Google Gemini API key only, no Vertex or Google sign-in |

No generic or A2A profiles. With `require_harness_credentials` use saved provider keys, otherwise configure static gateway keys. Operator login overrides either. Ordinary runs receive grant tokens, not provider or GitHub credentials. Same-user checks may read helper environment through /proc.

## Execution

- Snapshot includes tracked files **even tracked .env**, and nonignored untracked files. No project Git history, links, submodules or nested repositories. Reserved .factory-job path rejects project. [Transfer limits](../development/sandbox.md#bundle-rules).
- [Command checks](project-checks.md) planned before execution run only in image. New commands wait until next run. Website links checked on host. Stock image lacks most toolchains beyond Node; missing required programs block delivery.
- Required check edits can return; advisory edits excluded. Reject patches touching existing unsent paths. Oversized patch fails. Unreadable or oversized state may be dropped; missing conversations restart. Returned state is **only for sandbox runs**.
- Infrastructure failures (Docker, gateway, malformed result, installation) fail job without invalidating model. Agent failures and timeouts can trigger retest. Inspect Worker logs and `sandbox-logs-*`.

## A stopped run

| Event | Recovery |
| --- | --- |
| Person stops retained ticket or attempt deadline expires | Up to 15s for valid changes and state, then kill. Require lease confirmation (5s). Roll back installation errors; Worker crash during write may leave partial changes. No publication. Older helpers may lose work |
| Agent failure | Valid work can return for next run. Check evidence can survive interruption |
| Shutdown, lease loss, container killed or disposable notebook stopped | No reliable recovery. Malformed or late hand-back leaves previous files |

## A steer note during a run

[Steering](live-steer.md) replaces container, network and grant, keeping check plan. If work is lost restart from last kept copy with original task and all notes. Request remaining budget, minimum one request and one byte when exhausted. Without remaining balances (older gateway), previous budget can repeat.
