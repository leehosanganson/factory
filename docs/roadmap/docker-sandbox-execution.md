# Docker sandbox execution

## Status

This is direction, not shipped behavior. The user decided it on 2026-12-14. The first three steps exist: the `internal/sandbox` package, which defines the sandbox interface, the frame format, and the checks on returned results, with an in-process fake for tests; a Docker backend with an in-image helper that runs a test-only harness; and the `internal/gateway` model gateway, with a Docker option that attaches the container to a network where only the gateway is reachable. The first part of step 4 is also built: an agent sandbox image in which the helper runs Claude Code, Codex, OpenCode, or Pi through the gateway, the snapshot that carries the job in, and the checks and apply rules for the result that comes back; see [the agent sandbox](#the-agent-sandbox). No job runs in a sandbox, and nothing starts the gateway, yet. The [REST server](../features/rest-server.md) guide and the [optional host-isolation reference](oci-sandbox-host-contract.md) still describe what ships today: Factory runs jobs as local processes and provides no sandbox.

## Decided direction

- The controller and workers run on a server. No agent runs on a user's machine.
- Each job runs in its own locked-down sandbox. The first version is a fresh container per job. When the server has gVisor installed, Factory uses it for these containers automatically; without it, jobs still run in the locked-down container.
- Model API keys never enter the sandbox. A trusted model gateway outside the sandbox holds them, and the sandbox can reach only the gateway. Public or hosted servers use API keys through the gateway. Claude subscription login stays a self-host-only option and does not go through the gateway.
- Project files and notebooks stay on the server. A job gets a snapshot in and returns a validated result out. Jobs on the same project run one after another.

The artifact rules follow the worker-to-pod protocol in the [Kubernetes execution design](kubernetes-execution-design.md). Docker runs one container per job on the worker's host instead of one Pod per job in a cluster.

## Interface

A `Sandbox` starts runs. Each `Start(ctx, job, snapshot)` creates a new sandbox for one job attempt and returns a `Handle`. The job context is the job ID, the attempt generation, and, for a run with model access, the gateway's URL and an attempt-scoped gateway token. It never carries a provider key. The prompt and the rest of the job travel inside the snapshot; see [the agent sandbox](#the-agent-sandbox). `Start` reads the whole snapshot frame before it returns, and `ctx` bounds only the start.

A `Handle` has three operations:

- `Wait(ctx)` blocks until the run ends and returns the result frame, which is untrusted. If `ctx` ends first, the run is stopped.
- `Cancel()` asks the run to stop. It can be called more than once and from another goroutine. `Wait` then returns `ErrCanceled`.
- `Cleanup()` stops the run if it is still going and removes everything the sandbox created. It can be called more than once, and every handle must be cleaned up.

`sandbox.Run` is the one place that joins these steps. It streams the snapshot frame into `Start`, waits, validates and extracts the result into a new staging directory, and always calls `Cleanup`. A cleanup failure fails the run and removes the extracted result, so a run cannot succeed while its sandbox may still exist. Every backend gets the same validation because it happens in `Run`, not in the backend.

## Frame format

The same frame carries the snapshot in and the result out:

| Field | Size |
| --- | --- |
| Magic `FXSB` | 4 bytes |
| Version, currently 1 | 1 byte |
| Direction: 1 snapshot, 2 result | 1 byte |
| Attempt generation, big endian | 8 bytes |
| Job ID length, 1 to 64 | 1 byte |
| Job ID | as declared |
| Tar stream | up to the raw limit |
| SHA-256 of the tar stream | 32 bytes |

Nothing may follow the digest. The reader rejects a frame with the wrong magic, version, direction, job ID, or generation, so a result from another job or a stale attempt is refused before anything is extracted.

The payload is tar because Factory already uses tar with limits for recovery bundles and the Go standard library reads it one entry at a time. Each tar header declares its content size, so every limit is checked from the header before any content is read or written. The frame is not compressed in this version, so there is no expanded size or ratio to bound. If compression is added later, it needs its own compressed and expanded limits and a ratio cap. The digest shows that the transfer is complete and unchanged. It does not show that the content is safe or correct.

## Bundle rules

The reader treats every frame as untrusted. The writer applies the same rules, so a trusted sender never produces a frame the receiver drops, and a sandbox cannot package a link or special file by mistake.

- Entries are regular files and directories only. Symlinks, hard links, character and block devices, FIFOs, and every other tar type are rejected, wherever they point.
- Paths are clean, relative, and slash-separated. Absolute paths, `..` components, empty or `.` components, backslashes, NUL, and other control characters are rejected.
- A name may appear once. A file cannot also be a directory, and nothing can sit inside a file.
- Setuid, setgid, and sticky bits are rejected. Extracted files get mode 0600, or 0700 when the sender marked them executable. Directories get 0700.
- A result entry's first path element must be an allowed kind, and result files must sit inside their kind's directory.

| Result kind | Directory |
| --- | --- |
| Patch or diff | `patch/` |
| Notebook output | `notebook/` |
| Logs | `logs/` |
| Evidence | `evidence/` |
| Agent state for the next job on the thread | `state/` |

| Limit | Snapshot | Result |
| --- | --- | --- |
| Entries, files and directories | 100,000 | 10,000 |
| One file | 100 MiB | 16 MiB |
| All files | 1 GiB | 64 MiB |
| Path length | 4,096 bytes | 1,024 bytes |

The tar stream itself is also capped: the total file limit plus a fixed allowance per entry for headers, padding, and long names. Oversized archive metadata is therefore rejected as a limit. The snapshot entry count matches the recovery bundle cap. The snapshot total is 1 GiB so that it fits, extracted, in the default 2 GiB scratch space beside the agent's own files. The result limits were raised for the agent sandbox: a result now carries whole changed files and the agent's session state, which for Codex and OpenCode is a few small databases. All are starting values to tune with real projects.

The reader extracts into a new private directory under a parent the caller chooses. It creates each file with exclusive-create and no-follow flags. Files are extracted before the trailing digest is checked, so on any error, including a digest mismatch, it removes that directory and the caller never sees it; a rejected or truncated frame leaves nothing behind. The caller owns the directory and applies or moves its contents.

## What is wired

Nothing in the job path uses `internal/sandbox` yet. Jobs still run through the local and remote worker paths described in [execution modes](execution-modes.md). The fake backend runs a Go function in a goroutine with its own directory, using the same frames a real backend would. It isolates nothing and exists for tests. The Docker backend, the helper and agent sandbox images, the snapshot builder, the result checks and apply rules, and the model gateway are built and tested, but no worker, server setting, or Compose service starts them.

## Steps

1. **Interface and rules (built).** The `Sandbox` interface, the frame format, bundle validation, and the fake backend, with tests for a round trip, each rejection, limits before extraction, cancel and cleanup, and malformed frames.
2. **Docker backend (built).** One fresh container per job from a digest-pinned image. A fixed helper in the image reads the snapshot frame on standard input with the same reader and writes the result frame on standard output with the same writer. The container runs as a non-root user with a read-only root filesystem, all capabilities dropped, no new privileges, CPU, memory, process, and scratch-space limits, and no network. Factory labels each container with its job and attempt, and cleanup removes only containers that carry the expected labels. Tests use a helper-only harness, since there is no model access yet. [The Docker backend](#the-docker-backend) describes what was built.
3. **Model gateway (built, not wired).** A trusted reverse proxy outside the sandbox holds the model API keys and accepts bounded model requests tied to one job attempt through a token. The Docker backend can attach a container to an internal network where the gateway is the only other endpoint and pass it the gateway URL and token. Nothing starts the gateway or issues tokens in the job path yet. [The model gateway](#the-model-gateway) describes what was built.
4. **Wire the job path (first part built).** The agent sandbox image, the helper's agent mode, the snapshot builder, and the result apply rules are built; [the agent sandbox](#the-agent-sandbox) describes them. Still to do: the worker runs native-harness jobs through `sandbox.Run` when the operator turns sandboxes on. If the sandbox cannot start, the job fails rather than falling back to a local process. The worker applies the validated patch or notebook output to its own workspace, runs checks, and publishes as it does today. Jobs on the same project run one after another.
5. **Automatic gVisor.** Factory detects the gVisor runtime and uses it for the containers when the server has it. An operator who requires it can make jobs fail rather than run without it.

## The Docker backend

`sandbox.NewDocker` builds the backend from a small `DockerConfig`: the docker CLI path, the helper image, and the limits and timeouts below. It drives the docker CLI through `os/exec`, so Factory gains no Docker SDK dependency. It refuses an image that is not pinned as `name@sha256:<64 hex digits>`, including a tag-only or bare-ID reference and anything starting with `-`. It also refuses a job ID that is not letters, digits, `.`, `_`, and `-`, because the ID becomes a label and a filter value.

Each `Start` runs `docker run --interactive --rm` with these flags, in this order, and nothing else:

| Flag | Purpose |
| --- | --- |
| `--pull=never` | The image must already be on the host; a run never pulls. |
| `--name=factory-sandbox-<run>` | `<run>` is 16 random hex characters, new for each `Start`. |
| `--label=factory.sandbox=true` | Marks every Factory sandbox container. |
| `--label=factory.sandbox.job=<job ID>` | The job. |
| `--label=factory.sandbox.generation=<n>` | The attempt. |
| `--label=factory.sandbox.run=<run>` | This one run. |
| `--user=65532:65532` | Non-root. |
| `--read-only` | Read-only root filesystem. |
| `--tmpfs=/work:rw,noexec,nosuid,nodev,size=<bytes>,mode=0700,uid=65532,gid=65532` | The only writable path. Default 2 GiB, and it must be smaller than the memory cap. |
| `--cap-drop=ALL` | No capabilities. |
| `--security-opt=no-new-privileges` | No privilege gain through exec. |
| `--network=none` | Loopback only. With a gateway network configured, `--network=<name>` instead; see [the model gateway](#the-model-gateway). |
| `--env=<name>` | Only with a gateway network: exactly `ANTHROPIC_BASE_URL`, `ANTHROPIC_API_KEY`, `OPENAI_BASE_URL`, and `OPENAI_API_KEY`, in that order, by name only. |
| `--ipc=private` | Its own shared-memory namespace, even if the daemon defaults to shareable. |
| `--pids-limit=<n>` | Default 256. |
| `--memory=<bytes>` and `--memory-swap=<same bytes>` | Default 4 GiB, no swap. The tmpfs counts against it, so `NewDocker` refuses a scratch size that is not smaller. |
| `--cpus=<n>` | Default 1. |
| `--log-driver=none` | The result frame is not copied into daemon logs on the host. |

The image follows, then `--job-id=<job ID> --generation=<n>` for the helper. There are no `--volume`, `--mount`, `--device`, or port flags, so the container gets no host files and no Docker socket. Without a gateway network there are no `--env` flags either, so the container gets only the environment the image sets.

`docker run --interactive --rm` was chosen over `docker create`, `docker start --attach`, and `docker rm`. One CLI process carries the snapshot in on standard input and the result out on standard output, and its exit status is the container's. Closing standard input is how the helper sees the end of the frame. With `--rm` the daemon removes a container that exits, even if the worker has died. A container that was created but never started, or a removal that did not finish, is still found by cleanup through its labels.

`Start` copies the whole snapshot frame into the container and closes its standard input before it returns. If the copy fails, `ctx` ends, or a write stalls longer than the idle timeout, `Start` stops the container, removes it, and returns the error. `Wait` reads standard output to its end into memory, up to the largest result frame the result limits allow, then waits for the CLI to exit. It returns the frame only when the exit status is zero and the stream ended cleanly. A non-zero or unclear exit, a stream larger than the cap, a stalled stream, a stop, or a timeout fails the run. The error includes the last 1 KiB of the CLI's standard error, with anything other than printable ASCII replaced, because the helper's messages come from inside the sandbox. `Run` still validates the frame, so a complete exit with a truncated or corrupt frame fails as well.

| Timeout | Default | What it bounds |
| --- | --- | --- |
| Run | 30 minutes | Everything from `Start` to the end of the result stream. When it fires, the run fails with `ErrTimeout`. |
| Stream idle | 2 minutes | Each stalled write of the snapshot, and each stall in the result stream after its first byte. The helper writes the result only after the harness ends, so the wait before the first byte is bounded by the run timeout instead. |

`Cancel`, the end of `Wait`'s context, a timeout, and `Cleanup` all stop a run the same way. They run `docker kill --signal=KILL` on the run's container, repeating every 500 ms in case the stop arrived before the daemon created it, and kill the CLI process only if it has not exited within 10 seconds. Killing only the CLI would leave the container running.

`Cleanup` stops the run, waits for the CLI, and lists containers with `docker ps --all` filtered on all four labels: the fixed label, the job, the attempt, and the run. It removes each listed container with `docker rm --force`. A container that is already gone, or that `--rm` is already removing, is listed again after a short wait. Cleanup succeeds once the listing is empty, so it can be called any number of times, and it fails if the container is still listed after about 5 seconds. It never removes a container that lacks any of the four labels, including one from another run of the same job and attempt.

The helper is `cmd/factory-sandbox-helper`, a separate command rather than a `factory` subcommand, so the image holds only this program, its frame code, and Factory's agent runners, not the CLI and its server, provider, store, and credential code. It reads the snapshot frame with `ReadBundle` and snapshot limits into `/work`, runs a harness on it, and writes the result frame with result limits. It writes nothing else to standard output and exits non-zero on any error. `--harness` selects the harness: `probe`, the default, or `agent`, described in [the agent sandbox](#the-agent-sandbox). The probe harness calls no model: it writes `patch/snapshot.sha256`, a checksum line per snapshot file, and `logs/run.txt`, which reports the job and attempt, the file count, the user ID, whether the root filesystem is read-only, whether an outside address is unreachable, whether a public DNS name resolves, the network interfaces, and each environment variable's name with a SHA-256 of its value. When the gateway variables are set, it also sends one small request to each gateway route with the token and records the status and reply in `logs/gateway-anthropic.txt` and `logs/gateway-openai.txt`.

The `sandbox-helper` Dockerfile target builds the helper from `go.mod`, the helper, and `internal`, and copies it into `gcr.io/distroless/static-debian13:nonroot`, the base the controller image already uses, running as `65532:65532`. The existing images are unchanged. `make sandbox-helper-image` builds it as `factory-sandbox-helper:local`.

Unit tests use the test binary as a fake docker CLI, so `make test` needs no Docker. They check the exact run arguments and labels, the digest-only image rule, the job ID rule, failure on a non-zero exit with a valid frame, a truncated frame, an oversized stream, cancel, the end of `Wait`'s context, the run and idle timeouts, a snapshot that is never read, idempotent cleanup, a container that is already gone, and that cleanup leaves containers with other labels alone. `make test-sandbox-docker` builds the helper and agent sandbox images, pins each by its image ID, and runs integration tests against real containers. They check a round trip through `sandbox.Run` with its result files, that the container ran as user 65532 with a read-only root filesystem, an unreachable network, and only the loopback interface, a non-zero helper exit, cancel, and that no container with the job's label remains. Pinning a locally built image by its image ID works with Docker's containerd image store; with the classic image store a local build has no digest reference, so the test needs an image pushed to a registry and pinned by that digest.

Not built yet: gVisor, image pulling and distribution, operator settings, any wiring into the job path, and a sweep for containers left by a worker that died before it could clean up.

## The model gateway

`internal/gateway` is an `http.Handler` that forwards model API calls. It holds one upstream per provider from its config: the provider's API base URL, which defaults to the official API, and the provider key. A base URL must be `https`; plain `http` is accepted only for a loopback address, which the tests use. A base URL may carry a path prefix for an OpenAI-compatible service. The gateway sends the key only to that upstream and never through a proxy from the environment.

### Tokens

`Issue(grant)` returns a token for one grant: a job ID, an attempt generation, the providers it may call, an expiry, a maximum number of requests, and a maximum total of request body bytes. Every field is required, so a token is never unbounded. The token is `fxgw_`, a 24-hex-digit ID, `_`, and a 64-hex-digit secret from `crypto/rand`. The gateway keeps only the ID and a SHA-256 of the secret, finds the grant by ID, and compares the hash in constant time. `Revoke(token)` removes the grant and stops its in-flight requests; the expiry does the same. Issuing a token also drops expired grants. Grants live in memory, so a gateway restart revokes every token. Token budgets from model usage (input and output tokens) are not counted, because that needs parsing each provider's streamed usage events; request and byte budgets bound an attempt instead.

### Requests

The sandbox sends the token where the provider SDK sends its key: `X-Api-Key`, or `Authorization: Bearer`. Routes are `/anthropic/...` and `/openai/...`. The gateway forwards only these upstream paths, matched exactly, and only `GET` and `POST`:

| Provider | Upstream key header | Paths |
| --- | --- | --- |
| Anthropic | `X-Api-Key` | `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models` |
| OpenAI | `Authorization: Bearer` | `/v1/responses`, `/v1/chat/completions`, `/v1/models` |

Batch, file, and other endpoints whose work outlives a request are not forwarded. The forwarded request goes to the configured upstream host whatever `Host` the sandbox sent, keeps the query string, and carries the upstream path from the allowlist, not the client's encoding of it. The gateway removes `Authorization`, `Proxy-Authorization`, `X-Api-Key`, `Api-Key`, `X-Goog-Api-Key`, `Cookie`, `Forwarded`, `X-Real-Ip`, `OpenAI-Organization`, and `OpenAI-Project`, and Go's `httputil.ReverseProxy` removes hop-by-hop and `X-Forwarded-*` headers, before the real key is set. Protocol upgrades are refused. Responses lose `Set-Cookie`. An upstream `401` or `403` keeps its status, but its body is replaced with a generic message, because providers echo part of a rejected key.

A refused request never reaches the upstream. An unknown, malformed, expired, or revoked token, or one for another provider, gets `401` with one generic message. A spent request or byte budget gets `429`. A path outside the allowlist gets `404`, another method `405`, and a body over the cap `413`. A declared body length is checked before anything is forwarded and reserves exactly that many bytes of the budget, so concurrent requests do not starve each other. A body of unknown length may use what is left, up to the cap, and is cut with `413` or `429` when it passes it; unused bytes are returned to the budget afterwards. Every error body is JSON in the Anthropic error shape.

| Limit | Default |
| --- | --- |
| Request body | 32 MiB |
| Whole request, including a streamed response | 15 minutes |
| Upstream response headers | 10 minutes |
| Upstream connect and TLS handshake | 10 seconds each |
| Client request headers (`Server()`) | 10 seconds, 64 KiB |

Responses stream: the proxy flushes after every write, so server-sent events reach the sandbox as they arrive. The gateway logs one line per request with the job, generation, provider, method, allowlisted path, status, request and response bytes, and duration. It never logs the token, the key, or a path that did not match the allowlist, and no error message contains the key.

### The gateway network

`DockerConfig.Network` is `none` by default, which keeps `--network=none`. Set to a network name, every job must carry gateway access (`Job.Gateway`: the gateway's URL and the token), and a job with gateway access is refused on `none`. Before each run, `Start` checks the network with `docker network inspect` and refuses it unless it is internal (no route out), has IPv6 off, and has `com.docker.network.bridge.inhibit_ipv4=true`, which leaves the host without an address on it. Create it with `docker network create --internal --opt com.docker.network.bridge.inhibit_ipv4=true <name>`, and attach only the gateway to it besides the sandboxes. `host` and `bridge` are refused by name.

The container gets exactly four variables: `ANTHROPIC_BASE_URL=<gateway>/anthropic`, `ANTHROPIC_API_KEY=<token>`, `OPENAI_BASE_URL=<gateway>/openai/v1`, and `OPENAI_API_KEY=<token>`. They are passed as `--env=<name>` with the value in the docker CLI's own environment, so the token is not on the command line. The CLI's environment is the worker's with those four names replaced, so a key the worker holds under the same name can never be copied in.

### Which harnesses can use it

| Harness | Key from | Base URL from | Through the gateway |
| --- | --- | --- | --- |
| Claude Code | `ANTHROPIC_API_KEY` | `ANTHROPIC_BASE_URL` | Yes, with the four variables as they are. |
| OpenCode | `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` | `OPENCODE_CONFIG_CONTENT` with the provider's `baseURL` | Yes: the helper sets the config from the base URL, adding `/v1` for Anthropic. |
| Codex | `CODEX_API_KEY` | A Codex model provider of Factory's own | Yes: the helper passes the token as `CODEX_API_KEY` and sets the runner's `HTTPOnly`, which defines a `factory` provider for the base URL with `wire_api="responses"` and `supports_websockets=false`. Codex's built-in OpenAI provider opens a websocket first and does not fall back, and the gateway refuses upgrades. It calls `/v1/responses`. |
| Pi | Pi's own `models.json` | Pi's own `models.json` | Yes: the helper writes `models.json` with the provider's `baseUrl` and the token, and `settings.json` with server-sent events, telemetry off, and project trust off, in Pi's agent directory under the sandbox's HOME. |
| Gemini CLI | `GEMINI_API_KEY` | `GOOGLE_GEMINI_BASE_URL` | No: the gateway has no Gemini provider. A Gemini job fails closed: the job file is refused before the sandbox starts. |

Claude subscription login (`CLAUDE_CODE_OAUTH_TOKEN` or a credentials file) is not part of the gateway and stays a self-host option outside the sandbox.

### Tests

Unit tests use `httptest` for the client and the upstream. They cover the real key replacing the token and the client's credentials and hop-by-hop headers being dropped, the OpenAI bearer key and base path, unknown, tampered, expired, revoked, and wrong-provider tokens, paths, methods, and upgrades outside the allowlist, request and byte budgets with declared and unknown lengths, the body cap, a hung upstream and a long stream cut by the timeout, events flushed one at a time, revoke stopping an in-flight stream, the token and key absent from logs and responses even when the upstream echoes the key, and 60 concurrent requests sharing one budget under `-race`. Docker unit tests check the network and the four name-only `--env` flags, the values the docker CLI sees, that a worker key under the same name does not reach it, `--network=none` without a network, and refusals for a mismatch, a non-internal, IPv6, host-addressed, or missing network, and bad gateway URLs and tokens.

`make test-sandbox-docker` also runs a real-Docker test. It creates a uniquely named internal network with `inhibit_ipv4`, checks that the host bridge has no address, and runs the gateway on it from `internal/sandbox/testdata/gateway-fixture`, a test-only program built by the test and run from the helper image with a read-only mount, so no other image is needed. The fixture puts a fake provider on its own loopback and holds a random fake key; no real provider is called. A sandbox run on the network then reaches both gateway routes with its token and gets the fake provider's reply that it saw the real key and not the token. The run also shows the outside address unreachable, a public name unresolvable, the environment limited to the image's own variables and the four gateway variables, the key variables equal to the token, and the real key in no variable and no result file. The gateway's log has both requests with the job and attempt, and neither the key nor the token. The test removes the containers and the network it created.

## The agent sandbox

This is the first part of step 4. It runs a real agent in the Docker backend's container, through the gateway, and brings its work back. Nothing in the job path uses it yet.

### The snapshot

`sandbox.BuildSnapshot(ctx, project, spec, stateDir, scratch)` builds the list of files to send. It sends the project as a plain tree with no `.git`: exactly the files `git ls-files -z --cached --others --exclude-standard` lists, so ignored files such as `.env` stay behind. It skips and lists symlinks, submodules and nested repositories, files that are not regular, unsafe names, and any path with a `.git` component in any letter case. A project that already has a `.factory-job` path is refused. The job folder `.factory-job/` then carries `job.json` and, under `state/`, the thread's agent state from earlier jobs.

`job.json` is a `JobSpec`, decoded strictly: version 1, the mode (`agent`, or `validate` to check that the agent can reach its model), the adapter and provider, the model, the prompt (up to 1 MiB), whether to resume the thread's conversation, the reply limit, and the checks. Each check has a name, an argument list, an advisory flag, and a timeout of up to an hour; a job has up to 32 checks, all advisory or all configured. The adapter and provider must be one of Claude Code with Anthropic, Codex with OpenAI, or OpenCode or Pi with either; Gemini is refused. The prompt is no longer a field of `sandbox.Job`.

### Agent mode

The `sandbox-agent` image runs the helper with `--harness=agent`. The helper moves the job folder out of the snapshot, so the agent never sees it, and moves the project to `/work/project`, a fixed path because agents key their sessions by directory. It makes `/work/home` and `/work/tmp`, writes a Git identity in HOME, and turns the project into a Git work tree whose repository lives outside it (`git init --separate-git-dir`) with one baseline commit, without hooks or the file-system monitor. It then records each file's SHA-256 and executable bit and runs the agent through Factory's own runner for the adapter, with the token in place of a key:

| Adapter | What the helper sets |
| --- | --- |
| Claude Code | `CLAUDE_CONFIG_DIR` in the job's state, and the token as the runner's API key. The base URL comes from `ANTHROPIC_BASE_URL`. |
| Codex | The token as `CODEX_API_KEY`, `OPENAI_BASE_URL` as the base URL, and `HTTPOnly`. The runner keeps `CODEX_HOME` in the job's state. |
| OpenCode | The provider, the token as the provider's key, and the base URL in `OPENCODE_CONFIG_CONTENT`. The runner keeps OpenCode's HOME in the job's state. |
| Pi | `models.json` and `settings.json` in `/work/home/.pi/agent`, mode 0600, and `PI_CODING_AGENT_DIR` pointing there. Pi's sessions go to the job's state. |

When the job resumes and the agent reports that the saved conversation is gone, the helper starts a new one, as the worker does today. When the agent finishes, the helper compares the project with the recorded state, whatever the agent did with Git, using the same `git ls-files` rule as the snapshot. Checks then run in the project, each in its own process group with only `PATH`, `HOME`, `TMPDIR`, and `PWD` in its environment, so the token is not passed to them. That does not keep it from them: a check runs as the same user as the helper and could read the helper's environment through `/proc`, so the token's limits (one attempt, a budget, the gateway only) are what bound a check that finds it. Configured checks run before the changes are taken, so their changes come back, and the first failure stops the rest; advisory checks run after the changed files are read, so theirs do not. A check whose program is not in the image ends `not_completed` with `missing_tool`, one that cannot start `cannot_run`, one that runs too long `timeout`, and one after a failed configured check `not_run`.

The helper makes itself the parent of whatever the agent and the checks leave running (`PR_SET_CHILD_SUBREAPER`), and after the agent and after each group of checks it kills every such process and waits for it. It holds the result in memory and writes the result folder only at the end, after removing whatever is already there, so nothing the agent started can add to the result or change a file after it was read. It reads each returned file through `os.Root` with `O_NOFOLLOW` and checks the open file, so a file or folder swapped for a link is refused, never followed; a refused patch file fails the helper.

### The result

An agent that fails is not a helper failure: the helper still exits 0 and returns its status, logs, and state, with no patch and no reply. A result holds:

| Path | Content |
| --- | --- |
| `patch/files/<path>` | Each changed or added project file, whole, with its executable bit. |
| `patch/deleted.txt` | Deleted project paths, one per line. |
| `evidence/status.json` | `succeeded`, or `failed` with a fixed reason (`agent_failed`, `result_too_large`, `token_in_changes`, or the validation reasons), what was skipped (up to 1,000 paths and 256 KiB of them), whether the reply was cut, whether the state was dropped, and how many state files were withheld for holding the token. |
| `evidence/reply.txt` | The agent's reply, on success only, within the reply limit. |
| `evidence/checks.json` | Each check's name and outcome, using the job evidence values `passed`, `failed`, and `not_completed`. |
| `logs/agent.txt`, `logs/checks.txt` | The agent's standard error and the checks' output, up to 1 MiB each. |
| `state/...` | The agent's state for the next job on the thread: regular files only, since agents remake their links on each run. |

The helper removes the token from the reply and logs, and scans every returned file and name for it. When a changed file, its name, or a skipped path holds the token, the run fails with `token_in_changes` and returns no patch, no reply, and no skipped paths, but keeps its logs, checks, and state. A state file that holds the token is withheld and counted in `state_withheld`; the rest of the state comes back. When the changes, including the deleted list, do not fit the result limits, the run fails with `result_too_large` and returns no patch. State that does not fit or cannot be read is dropped as a whole and reported with `state_dropped`.

What the real agents keep in state was measured by running each one in the image against the gateway fixture, with no real model: the fixture's fake provider does not answer in a model protocol, so every turn ended `agent_failed`, and a completed turn may write more. Claude Code wrote `.claude.json`, a backup of it, a plugin store entry, and its session transcript under `claude-config/`, plus `claude-session-id`. Codex wrote about 80 files under `codex-home/`: SQLite databases with their write-ahead logs (state, logs, goals, memories, queue, thread history), its session rollout, its bundled system skills, lock files, and an installation ID. OpenCode, with either provider, wrote its database, its log, a snapshot Git folder per project, and lock files under `opencode-home/`. Pi wrote its thread file. No returned file, in state or elsewhere, held the token, its last 20 characters, or the real key, before or after the scan was added, so `state_withheld` was 0 for every agent.

The result frame is at most 108,074,095 bytes (about 103 MiB) with tar headers, long-name records, and padding. The Docker backend streams it into an unlinked temporary file in the worker's temporary folder, not memory, and `ReadBundle` extracts it as a stream, so the worker's memory does not grow with the result. The helper holds the patch and the state in memory, up to the 64 MiB total, before it writes them. `sandbox.ReadResult` validates the evidence: every value is bounded and from a fixed set, and a reply is allowed only on success. `sandbox.ApplyPatch` applies the patch to a project. It checks every path first and refuses any path in `.git` or `.factory-job`, in any letter case, and any path both written and deleted. That first check covers path syntax only: what is on disk is checked file by file as the patch is applied, so a link, a file where a folder should be, or a nested repository stops it part way, and the caller then discards the target. It never writes or deletes through a link, into a nested repository, or over anything that is not a regular file, and it writes each file through a temporary file and a rename, as 0644 or 0755. Nothing else may write to the target meanwhile, so the wiring applies into a fresh worktree. `sandbox.ReplaceState` swaps the thread's state folder for the returned one and keeps the old one if that fails. The returned state was written inside the sandbox, so it must only ever feed sandboxed runs.

### The image

The `sandbox-agent` Dockerfile target is `node:24-alpine` with Git, ripgrep, fd, and tini, the agents at the agent worker's versions (Claude Code 2.1.337, Codex 0.175.0, OpenCode 1.19.6, Pi 1.3.0; not Gemini CLI), and the helper. It runs as 65532:65532 with HOME at `/work/home`, and `/tmp` is a link to `/work/tmp`, because the root file system is read-only and Codex and OpenCode get no `TMPDIR`. tini is the first process; the helper itself stops the processes agents leave behind. The agent versions are Dockerfile build arguments shared with the agent worker image. It is 2.87 GB, against 3.01 GB for the agent worker image. `make sandbox-agent-image` builds it as `factory-sandbox-agent:local`. The image has no compilers or language toolchains beyond Node, so most project checks end `missing_tool` in it.

All four agents start, reach the gateway with the token, and keep their state under the backend's flags, including the `noexec` scratch space: they run from the read-only image, and Codex's helper links in `CODEX_HOME` point back into it. `noexec` does stop a project's own programs. In the image, `./run.sh` and `node_modules/.bin/<tool>` fail with `Permission denied`, and so would a test binary that `go test` builds in scratch space, while `sh run.sh` and `node` scripts run. Because the agent can already run any code through an interpreter, `noexec` does not contain it; it only breaks builds and checks. The proposal is to drop `noexec` from the scratch tmpfs and keep `nosuid` and `nodev`, decided with the wiring step.

### Tests

Unit tests need no Docker. They cover the snapshot's file rule and what it skips, the job file's validation, the result evidence's validation, every apply rule, the state swap, and, in the helper, each adapter's environment and arguments with a fake agent per adapter (including Pi's `models.json`, with no real key written), changes against the baseline after the agent commits, a new conversation when the saved one is gone, an agent failure, a result too large, state too large to return, a `.factory-job` folder the agent made, checks of each outcome, the token absent from what checks are given and from the result, a run failed with `token_in_changes`, a state file withheld for the token, processes the agent left running being stopped, and a changed file or a folder on its path swapped for a link not being followed. The state swap's restore of the old state when the swap fails is tested by failing the rename. `make test-sandbox-docker` builds both images and runs real containers: for each of the four agents, with a fake agent in their place that calls the gateway fixture, two jobs on one thread through `sandbox.Run`, with the reply coming back from the fake provider through the gateway, a changed, an added, and a deleted file applied, the agent's link skipped and listed, a check that passes and one whose tool is missing, and the state returned by the first job resumed by the second. Another test cancels a run while the agent is working and checks that the container is gone. A CI job runs `make test-sandbox-docker` on Linux after switching Docker to its containerd image store, which the tests need to pin each image by its ID.

## What later steps need from the Docker backend

- Step 3 delivered the gateway network option and the token hand-off, and the first part of step 4 the model-backed harness and the prompt inside the snapshot.
- Step 4, wiring: a process that runs the gateway with the provider keys from the Controller's saved AI model keys or its environment, on the gateway network and a network with a route to the providers, and not inside the worker that controls Docker; creating the gateway network; issuing a token per attempt with a budget and an expiry no later than the run timeout, and revoking it when the attempt ends, whatever the outcome; building the snapshot from the job's worktree and the thread's state, and the job file from the job's harness choice and checks; server settings for the image, limits, and timeouts; pulling the pinned image before a run, since runs use `--pull=never`; the worker's access to a Docker daemon without giving that access to the sandbox; failing the job when the sandbox cannot start; applying the validated result to a fresh worktree, since a patch may replace an ignored file the worker keeps there; keeping the sandbox's returned state apart from any state a native harness reads; and a sweep at worker start for containers labelled `factory.sandbox=true` that a previous worker process left behind.
- Both: deciding the `noexec` proposal in [the image](#the-image), and keeping the memory cap larger than the scratch size because tmpfs pages count against it.

## Open decisions

- Sandboxes that share a gateway network can reach each other as well as the gateway. Disabling inter-container traffic on the bridge would also cut them off from the gateway, so isolating concurrent attempts needs a network per attempt, with the gateway attached and detached around each run, or a gateway per attempt.
- Model-token budgets. Counting input and output tokens means parsing each provider's usage, including streamed events, and a request can overrun a budget before its usage is known.
- Gemini through the gateway; see [which harnesses can use it](#which-harnesses-can-use-it).
- Dropping `noexec` from the scratch space; see [the image](#the-image).
- Which toolchains the agent sandbox image carries, or how a project chooses an image, so that its checks can run there.
- The website check is not part of `job.json` yet.
- Whether the gateway should accept an outbound proxy for operators who need one. It ignores proxy environment variables today.
- Seccomp and AppArmor: the backend relies on the daemon's default profiles and does not check them, so a daemon set to `unconfined` would weaken the sandbox. The wiring step should refuse to run sandboxes when `docker info` shows them off, unless gVisor is in use.
- A `--ulimit nofile` cap. The agent image runs tini as its first process, and the helper stops the processes agents and checks leave behind.
- A `Cancel` after a run already finished successfully does not change the result `Wait` returns.
- Whether to reject names that differ only by letter case, which matters for macOS workers.
- Whether staging files are synced to disk before the result is applied.
