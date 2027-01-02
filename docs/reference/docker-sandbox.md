# Docker sandbox

A [standalone HTTP Worker](worker.md) runs each attempt in a new container that reaches only the [model gateway](model-gateway.md). If the sandbox fails, the job fails: no agent runs on the host instead.

| The container | Detail |
| --- | --- |
| Does not get | Internet, your LAN, host folders, the Docker socket, provider keys, the GitHub token, or the project's Git history |
| Does get | The project files, **also a tracked `.env`**, the ticket's texts and files, and a gateway token for this attempt with a budget |
| Can still do | Send all it can read to the model provider, and spend the attempt's budget. With an [operator login](../guides/sandbox-login.md), job code can also read that login |
| Depends on | The Linux kernel, or gVisor when present, and the Docker daemon. **Whoever can use the daemon controls its host**: use a separate Linux machine for a public service |

## Worker settings

`make up` sets this up for a [checkout stack](../guides/checkout-sandbox.md). For your own Worker, start the gateway and add:

```json
"sandbox": {
  "enabled": true,
  "image": "ghcr.io/leehosanganson/factory-sandbox-agent@sha256:<digest>",
  "gateway": {
    "admin_url": "http://127.0.0.1:8090",
    "admin_secret_file": "/etc/factory/secrets/gateway-admin",
    "url": "http://factory-gateway:8080",
    "container": "factory-gateway"
  }
}
```

| `sandbox` field | Constraint or default |
| --- | --- |
| `enabled` | Off unless true. Not together with the host sandbox |
| `image` | `name@sha256:<digest>` or `sha256:<image ID>`. A missing registry image is pulled at start-up only. `make sandbox-agent-image` builds `factory-sandbox-agent:local`; pin it by its ID |
| `docker_binary` | Absolute path, default `docker` on PATH. `DOCKER_HOST` selects the daemon |
| `runtime` | `auto` prefers `runsc` (gVisor), otherwise the daemon default. Or `runsc`, `runc`. `require_gvisor: true` refuses to start without gVisor |
| `limits.memory_bytes`, `scratch_bytes` | 4 GiB and 2 GiB. No swap. Scratch space counts as memory and must be smaller |
| `limits.cpus`, `pids` | 1 core, 256 processes |
| `limits.run_timeout` | Default and maximum: the job timeout. Stay one minute below 24h, because the gateway refuses a longer grant |
| `gateway.admin_url` | HTTPS, or HTTP on loopback. `allow_insecure_http` permits other HTTP; only on a private network |
| `gateway.url` | Address on the attempt network. Its host must be the name in `gateway.container` |
| `gateway.max_requests`, `max_bytes` | Budget of one attempt. 0 or absent: gateway defaults |
| `logins` | [Operator logins](../guides/sandbox-login.md). Job code can read them |

## Preflight and sweep

- **Use a different `worker_id` for each Worker of one Docker daemon.** At start-up a Worker removes all containers and networks with its own ID, also running ones of a second Worker with the same ID. A failed removal stops the start.
- The start needs Linux Docker with seccomp, the verified image, a healthy gateway and a working network test. Missing gVisor, or missing AppArmor and SELinux, gives only a warning.
- Each attempt has its own internal network with the gateway and no host address. This needs Docker to turn off IPv6 on the interface: tested with Docker 29, **not checked at start-up**.
- The Worker warns when fewer than about eight networks are free. Add `default-address-pools` to the daemon.
- It checks Docker and the gateway again every 20 seconds, with a limit of 5 seconds, when it claims or sends a heartbeat. While one fails, it gets no new work. A model check takes at most 3 minutes.

## Which harnesses can use it

| Adapter | Providers |
| --- | --- |
| `claude` | Anthropic. A subscription on the host is ignored, except as an operator login |
| `codex` | OpenAI Responses API over HTTP, no WebSocket |
| `opencode`, `pi` | Anthropic or OpenAI. Pi uses OpenCode's model list |
| `gemini` | Google Gemini API key. No Vertex or Google sign-in |

Generic and A2A profiles are refused. With `require_harness_credentials: true` agents use the provider keys saved in Factory. Without it, no saved key is sent: put static keys in the gateway.

## Execution

- The project copy holds tracked files and untracked files that Git does not ignore. Links, submodules and nested repositories stay out. A project with a `.factory-job` path is refused. [Size limits](../development/sandbox.md#bundle-rules).
- [Command checks](project-checks.md) are planned before the agent starts and run only in the image. Checks that the agent adds wait for the next run. Only the website link check runs on the host.
- The [checking agent](ticket-build-check.md) gets the built files, and Git shows what the build changed. Only its report comes back. The commit in its copy is Factory's own, with another ID. Its prompt names links and other files that stay out.
- A command check runs as the same user as the agent's helper and can read the gateway token through `/proc`.
- Changes made by a required check are kept, those of an advisory check are not. A change to an existing file that was not sent, such as an ignored `.env`, fails the job.

## Failures

| Message or reason | Meaning and cure |
| --- | --- |
| `The sandbox or model gateway on the Worker failed, not the agent.` | Docker, the gateway or the transfer failed. Read the Worker log and `sandbox-logs-*` in the attempt's output |
| `The check's program is not in the sandbox image` (`missing_tool`) | The image has Node, Git and little else. Build an image from `factory-sandbox-agent` with the tool. Until then a required check blocks delivery |
| `the sandbox image is too old for an independent check` in the Worker log | The image lacks the label `factory.ticket-steps=1`, so the Worker takes no [build and check](ticket-build-check.md). Use the image of this Factory version and restart the Worker |
| `result_too_large` | The changes exceed 64 MiB in total or 16 MiB in a file. No changes come back |
| `token_in_changes` | A changed file holds the gateway token. No changes come back |

State that is too large or unreadable is dropped, and the next run starts a new conversation.

## A stopped run

| Event | What stays |
| --- | --- |
| A person stops the ticket, or its time is over | The agent gets up to 15 seconds to hand back its work, which the next run continues. Nothing is published. Late or invalid work is lost, and the ticket says so |
| The agent fails | Valid changes stay for the next run |
| Worker shutdown, lost lease, or a stopped notebook job | **Nothing from this run** |

If the Worker itself dies while it writes the changes, part of them can remain.

## A steer note during a run

[A steer note](live-steer.md) replaces the container, its network and its grant, and keeps the plan of the checks. If the work so far cannot be kept, the agent starts again from the last kept copy with the task and all notes. The new grant gets the remaining budget, at least one request and one byte. If the gateway does not report the rest, the last budget applies again in full.
