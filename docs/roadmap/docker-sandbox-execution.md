# Docker sandbox execution

## Status

This is direction, not shipped behavior. The user decided it on 2026-12-14. The first three steps exist: the `internal/sandbox` package, which defines the sandbox interface, the frame format, and the checks on returned results, with an in-process fake for tests; a Docker backend with an in-image helper that runs a test-only harness; and the `internal/gateway` model gateway. Part of the fourth step exists too: `factory gateway`, which runs the gateway as a service with an admin API for per-attempt grants; a network of its own for each attempt, where the gateway is the only other container; gVisor selection; a host preflight; a sweep for leftovers; the worker's `sandbox` settings; and an agent sandbox image in which the helper runs Claude Code, Codex, OpenCode, Pi, or Gemini CLI through the gateway, with the snapshot that carries the job in and the checks and apply rules for the result that comes back (see [the agent sandbox](#the-agent-sandbox)). The remote worker now runs its agent jobs in the sandbox when its config turns the sandbox on; see [the sandboxed worker](#the-sandboxed-worker). The sandbox is off unless configured, so the [REST server](../features/rest-server.md) guide and the [optional host-isolation reference](oci-sandbox-host-contract.md) still describe the default: Factory runs jobs as local processes and provides no sandbox.

## Decided direction

- The controller and workers run on a server. No agent runs on a user's machine.
- Each job runs in its own locked-down sandbox. The first version is a fresh container per job. When the server has gVisor installed, Factory uses it for these containers automatically; without it, jobs still run in the locked-down container.
- Model API keys never enter the sandbox. A trusted model gateway outside the sandbox holds them, and the sandbox can reach only the gateway. Public or hosted servers use API keys through the gateway. The one exception is opt-in: an [operator login](#operator-login) puts the operator's own harness login in the sandbox, for repositories the operator trusts.
- Project files and notebooks stay on the server. A job gets a snapshot in and returns a validated result out. Jobs on the same project run one after another.

The artifact rules follow the worker-to-pod protocol in the [Kubernetes execution design](kubernetes-execution-design.md). Docker runs one container per job on the worker's host instead of one Pod per job in a cluster.

## Interface

A `Sandbox` starts runs. Each `Start(ctx, job, snapshot)` creates a new sandbox for one job attempt and returns a `Handle`. The job context is the job ID, the attempt generation, and, for a run with model access, the attempt's own network, the gateway's URL on it, and an attempt-scoped gateway token. It never carries a provider key. The prompt and the rest of the job travel inside the snapshot; see [the agent sandbox](#the-agent-sandbox). `Start` reads the whole snapshot frame before it returns, and `ctx` bounds only the start.

A `Handle` has four operations:

- `Wait(ctx)` blocks until the run ends and returns the result frame, which is untrusted. If `ctx` ends first, the run is stopped.
- `Stop()` asks the agent to end early and the run to hand back what it has, which `Wait` then returns. It does not wait and promises nothing, so the caller sets a limit and then calls `Cancel`.
- `Cancel()` ends the run at once, without a result. It can be called more than once and from another goroutine. `Wait` then returns `ErrCanceled`.
- `Cleanup()` stops the run if it is still going and removes everything the sandbox created. It can be called more than once, and every handle must be cleaned up.

`sandbox.Run` is the one place that joins these steps. It streams the snapshot frame into `Start`, waits, validates and extracts the result into a new staging directory, and always calls `Cleanup`. A cleanup failure fails the run and removes the extracted result, so a run cannot succeed while its sandbox may still exist. Every backend gets the same validation because it happens in `Run`, not in the backend. `sandbox.RunStoppable` is the same for a run a person can stop: the stop calls `Stop`, the run has a fixed time to hand back its result, and then it is killed. What comes back passes the same validation; when nothing valid comes back, the error is `ErrWorkLost`.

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

A remote worker (`factory worker`) whose config has a `sandbox` block with `enabled` set runs every agent job in the Docker sandbox, through the model gateway; [the sandboxed worker](#the-sandboxed-worker) describes it. Without that block the worker is unchanged, and jobs run as local processes through the local and remote worker paths described in [execution modes](execution-modes.md). The local CLI paths never use the sandbox. The fake backend runs a Go function in a goroutine with its own directory, using the same frames a real backend would. It isolates nothing and exists for tests. No Compose service starts the gateway yet, and the sandbox is not the default.

## Steps

1. **Interface and rules (built).** The `Sandbox` interface, the frame format, bundle validation, and the fake backend, with tests for a round trip, each rejection, limits before extraction, cancel and cleanup, and malformed frames.
2. **Docker backend (built).** One fresh container per job from a digest-pinned image. A fixed helper in the image reads the snapshot frame on standard input with the same reader and writes the result frame on standard output with the same writer. The container runs as a non-root user with a read-only root filesystem, all capabilities dropped, no new privileges, CPU, memory, process, and scratch-space limits, and no network. Factory labels each container with its job and attempt, and cleanup removes only containers that carry the expected labels. Tests use a helper-only harness, since there is no model access yet. [The Docker backend](#the-docker-backend) describes what was built.
3. **Model gateway (built).** A trusted reverse proxy outside the sandbox holds the model API keys and accepts bounded model requests tied to one job attempt through a token. The Docker backend can attach a container to an internal network where the gateway is the only other endpoint and pass it the gateway URL and token. A sandboxed worker issues a token for each attempt; the operator runs the gateway as its own service. [The model gateway](#the-model-gateway) describes what was built.
4. **Wire the job path (built for the remote worker, and the default for a new `make up` stack).** The sandbox is the worker's normal way to run native-harness jobs. If the sandbox cannot start, the job fails rather than falling back to a local process. The worker applies the validated patch or notebook output to its own workspace, runs checks, and publishes as it does today. Jobs on the same project run one after another. The gateway service, attempt networks, the preflight, the sweep, and the worker settings are built ([the gateway service](#the-gateway-service), [attempt networks](#attempt-networks), [preflight and sweep](#preflight-and-sweep)), and so are the agent sandbox image, the helper's agent mode, the snapshot builder, and the result apply rules ([the agent sandbox](#the-agent-sandbox)), and so is the wiring into the remote worker ([the sandboxed worker](#the-sandboxed-worker)). The worker does not force jobs on the same project to run one after another. The Compose stack runs the gateway as a service, and `make up` turns the sandbox on for a new stack; the desktop launcher's stack does not use it yet.
5. **Automatic gVisor (built).** The preflight uses the gVisor runtime (`runsc`) when the daemon has it, and an operator who requires it can make the worker refuse to start without it. See [preflight and sweep](#preflight-and-sweep).

## The Docker backend

`sandbox.NewDocker` builds the backend from a small `DockerConfig`: the docker CLI path, the helper image, the limits and timeouts below, the OCI runtime, the worker's ID, and the gateway container's name. It drives the docker CLI through `os/exec`, so Factory gains no Docker SDK dependency. It refuses an image that is not pinned as `name@sha256:<64 hex digits>` or by its image ID, `sha256:<64 hex digits>`, including a tag-only reference, a short ID and anything starting with `-`. An image ID is a hash of the image's content: of its config, which lists every layer's hash, in Docker's classic image store, and of its manifest in the containerd store. It pins a local image as firmly as a registry digest. Docker resolves `sha256:<64 hex digits>` only as an image ID and never as a tag: Docker 29.10 refuses `docker tag` to a repository named `sha256` in both stores, and although the containerd store lets `docker build`, `docker commit` and `docker import` create such a tag, `docker image inspect` and `docker run` still resolve the ID, and say there is no such image once it is gone. It is the only pin a locally built image has in the classic store, which gives such an image no repository digest. It also refuses a job ID that is not letters, digits, `.`, `_`, and `-`, because the ID becomes a label and a filter value, and a memory cap that is not larger than the scratch space, because the tmpfs counts against it.

Each `Start` runs `docker run --interactive --rm` with these flags, in this order, and nothing else:

| Flag | Purpose |
| --- | --- |
| `--pull=never` | The image must already be on the host; a run never pulls. |
| `--runtime=<runtime>` | Only when a runtime is set, such as `runsc` for gVisor. Otherwise the daemon's default. |
| `--name=factory-sandbox-<run>` | `<run>` is 16 random hex characters, new for each `Start`. |
| `--label=factory.sandbox=true` | Marks every Factory sandbox container. |
| `--label=factory.sandbox.worker=<worker ID>` | Only when the worker ID is set: the worker that started it, for the sweep. |
| `--label=factory.sandbox.job=<job ID>` | The job. |
| `--label=factory.sandbox.generation=<n>` | The attempt. |
| `--label=factory.sandbox.run=<run>` | This one run. |
| `--user=65532:65532` | Non-root. |
| `--read-only` | Read-only root filesystem. |
| `--tmpfs=/work:rw,nosuid,nodev,size=<bytes>,mode=0700,uid=65532,gid=65532` | The only writable path. Default 2 GiB, and it must be smaller than the memory cap. Not `noexec`; see [the image](#the-image). |
| `--cap-drop=ALL` | No capabilities. |
| `--security-opt=no-new-privileges` | No privilege gain through exec. |
| `--network=none` | Loopback only. A run with gateway access gets `--network=<its attempt network>` instead; see [attempt networks](#attempt-networks). |
| `--env=<name>` | Only with gateway access: exactly `ANTHROPIC_BASE_URL`, `ANTHROPIC_API_KEY`, `OPENAI_BASE_URL`, and `OPENAI_API_KEY`, in that order, by name only. |
| `--sysctl=net.ipv6.conf.all.disable_ipv6=1` | IPv6 off in the container's network namespace, whatever the network's own setting. |
| `--ipc=private` | Its own shared-memory namespace, even if the daemon defaults to shareable. |
| `--pids-limit=<n>` | Default 256. |
| `--memory=<bytes>` and `--memory-swap=<same bytes>` | Default 4 GiB, no swap. The tmpfs counts against it, so `NewDocker` refuses a scratch size that is not smaller. |
| `--cpus=<n>` | Default 1. |
| `--log-driver=none` | The result frame is not copied into daemon logs on the host. |

The image follows, then `--job-id=<job ID> --generation=<n>` for the helper. There are no `--volume`, `--mount`, `--device`, or port flags, so the container gets no host files and no Docker socket. Without gateway access there are no `--env` flags either, so the container gets only the environment the image sets.

`docker run --interactive --rm` was chosen over `docker create`, `docker start --attach`, and `docker rm`. One CLI process carries the snapshot in on standard input and the result out on standard output, and its exit status is the container's. Closing standard input is how the helper sees the end of the frame. With `--rm` the daemon removes a container that exits, even if the worker has died. A container that was created but never started, or a removal that did not finish, is still found by cleanup through its labels.

`Start` copies the whole snapshot frame into the container and closes its standard input before it returns. If the copy fails, `ctx` ends, or a write stalls longer than the idle timeout, `Start` stops the container, removes it, and returns the error. `Wait` reads standard output to its end into memory, up to the largest result frame the result limits allow, then waits for the CLI to exit. It returns the frame only when the exit status is zero and the stream ended cleanly. A non-zero or unclear exit, a stream larger than the cap, a stalled stream, a stop, or a timeout fails the run. The error includes the last 1 KiB of the CLI's standard error, with anything other than printable ASCII replaced, because the helper's messages come from inside the sandbox. `Run` still validates the frame, so a complete exit with a truncated or corrupt frame fails as well.

| Timeout | Default | What it bounds |
| --- | --- | --- |
| Run | 30 minutes | Everything from `Start` to the end of the result stream. When it fires, the run fails with `ErrTimeout`. |
| Stream idle | 2 minutes | Each stalled write of the snapshot, and each stall in the result stream after its first byte. The helper writes the result only after the harness ends, so the wait before the first byte is bounded by the run timeout instead. |

`Cancel`, the end of `Wait`'s context, a timeout, and `Cleanup` all stop a run the same way. They run `docker kill --signal=KILL` on the run's container, repeating every 500 ms in case the stop arrived before the daemon created it, and kill the CLI process only if it has not exited within 10 seconds. Killing only the CLI would leave the container running.

`Stop` runs `docker kill --signal=TERM` instead, repeated in the same way only until Docker accepts it. The image's first process, tini, passes the signal to the helper. The helper then ends the agent, or the check that is running, as a Worker's host does: SIGTERM to its process group, SIGKILL after one second (three for Pi), and at most two more seconds for its output to close. It then collects the changes and the state and sends the result frame. All of this has 15 seconds (`StopGrace`: at most 5 seconds for the agent plus the 10 seconds a killed container gets), after which the container is killed as above. A helper from an older image does not know the signal and ends without a result, so its work is not kept, as before.

`Cleanup` stops the run, waits for the CLI, and lists containers with `docker ps --all` filtered on all of its labels: the fixed label, the worker when set, the job, the attempt, and the run. It removes each listed container with `docker rm --force`. A container that is already gone, or that `--rm` is already removing, is listed again after a short wait. Cleanup succeeds once the listing is empty, so it can be called any number of times, and it fails if the container is still listed after about 5 seconds. It never removes a container that lacks any of these labels, including one from another run of the same job and attempt.

The helper is `cmd/factory-sandbox-helper`, a separate command rather than a `factory` subcommand, so the image holds only this program, its frame code, and Factory's agent runners, not the CLI and its server, provider, store, and credential code. It reads the snapshot frame with `ReadBundle` and snapshot limits into `/work`, runs a harness on it, and writes the result frame with result limits. It writes nothing else to standard output and exits non-zero on any error. `--harness` selects the harness: `probe`, the default, or `agent`, described in [the agent sandbox](#the-agent-sandbox). The probe harness calls no model: it writes `patch/snapshot.sha256`, a checksum line per snapshot file, and `logs/run.txt`, which reports the job and attempt, the file count, the user ID, whether the root filesystem is read-only, whether an outside address is unreachable, whether a public DNS name resolves, the network interfaces, and each environment variable's name with a SHA-256 of its value. When the gateway variables are set, it also sends one small request to each gateway route with the token and records the status and reply in `logs/gateway-anthropic.txt` and `logs/gateway-openai.txt`.

The `sandbox-helper` Dockerfile target builds the helper from `go.mod`, the helper, and `internal`, and copies it into `gcr.io/distroless/static-debian13:nonroot`, the base the controller image already uses, running as `65532:65532`. The existing images are unchanged. `make sandbox-helper-image` builds it as `factory-sandbox-helper:local`.

Unit tests use the test binary as a fake docker CLI, so `make test` needs no Docker. They check the exact run arguments and labels, including the runtime and worker label, the pinned image rule, the job ID rule, failure on a non-zero exit with a valid frame, a truncated frame, an oversized stream, cancel, the end of `Wait`'s context, the run and idle timeouts, a snapshot that is never read, idempotent cleanup, a container that is already gone, and that cleanup leaves containers with other labels alone. `make test-sandbox-docker` builds the helper and agent sandbox images, pins each by its image ID, and runs integration tests against real containers. They check a round trip through `sandbox.Run` with its result files, that the container ran as user 65532 with a read-only root filesystem, an unreachable network, and only the loopback interface, a non-zero helper exit, cancel, and that no container with the job's label remains. Pinning by image ID works with both of Docker's image stores.

Not built yet: image distribution beyond the preflight's pull. The model-backed harness and the prompt are in [the agent sandbox](#the-agent-sandbox).

## The model gateway

`internal/gateway` is an `http.Handler` that forwards model API calls. It holds one upstream per provider from its config: the provider's API base URL, which defaults to the official API, and an optional static provider key. A base URL must be `https`; plain `http` is accepted only for a loopback address, which the tests use. A base URL may carry a path prefix for an OpenAI-compatible service. The gateway sends the key only to that upstream and never through a proxy from the environment.

### Tokens

`Issue(grant)` returns a token for one grant: a job ID, an attempt generation, the providers it may call, an expiry, a maximum number of requests, a maximum total of request body bytes, and optionally the provider keys for this grant only. Every other field is required, so a token is never unbounded. A grant's own key wins over the upstream's static key; a provider with neither is refused at issue, as is a key for a provider the grant does not allow. The token is `fxgw_`, a 24-hex-digit ID, `_`, and a 64-hex-digit secret from `crypto/rand`. The gateway keeps only the ID and a SHA-256 of the secret, finds the grant by ID, and compares the hash in constant time. `Revoke(token)` removes the grant, stops its in-flight requests, and drops its keys; the expiry does the same at the expiry time, without waiting for traffic. Grants and their keys live only in memory, so a gateway restart revokes every token. Token budgets from model usage (input and output tokens) are not counted, because that needs parsing each provider's streamed usage events; request and byte budgets bound an attempt instead.

### Requests

The sandbox sends the token where the provider SDK sends its key: `X-Api-Key`, `X-Goog-Api-Key`, or `Authorization: Bearer`. Routes are `/anthropic/...`, `/openai/...`, and `/google/...`. The gateway forwards only these upstream paths, and only `GET` and `POST`. Anthropic and OpenAI paths are matched exactly; a Google path must be `/v1beta/models/<model>:<method>` with one of the listed methods and a model name of lowercase letters, digits, `.`, `_`, and `-`, up to 128 characters:

| Provider | Upstream key header | Paths |
| --- | --- | --- |
| Anthropic | `X-Api-Key` | `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models` |
| OpenAI | `Authorization: Bearer` | `/v1/responses`, `/v1/chat/completions`, `/v1/models` |
| Google | `X-Goog-Api-Key` | `/v1beta/models/<model>:streamGenerateContent`, `:generateContent`, `:countTokens` |

Batch, file, and other endpoints whose work outlives a request are not forwarded. The forwarded request goes to the configured upstream host whatever `Host` the sandbox sent, keeps the query string, except that a Google request keeps only its `alt` parameter, so a key sent as `?key=` does not reach Google, and carries the upstream path from the allowlist, not the client's encoding of it. The gateway removes `Authorization`, `Proxy-Authorization`, `X-Api-Key`, `Api-Key`, `X-Goog-Api-Key`, `Cookie`, `Forwarded`, `X-Real-Ip`, `OpenAI-Organization`, and `OpenAI-Project`, and Go's `httputil.ReverseProxy` removes hop-by-hop and `X-Forwarded-*` headers, before the real key is set. Protocol upgrades are refused. Responses lose `Set-Cookie`. An upstream `401` or `403` keeps its status, but its body is replaced with a generic message, because providers echo part of a rejected key.

A refused request never reaches the upstream. An unknown, malformed, expired, or revoked token, or one for another provider, gets `401` with one generic message. A spent request or byte budget gets `429`. A path outside the allowlist gets `404`, another method `405`, and a body over the cap `413`. A declared body length is checked before anything is forwarded and reserves exactly that many bytes of the budget, so concurrent requests do not starve each other. A body of unknown length may use what is left, up to the cap, and is cut with `413` or `429` when it passes it; unused bytes are returned to the budget afterwards. Every error body is JSON in the Anthropic error shape.

| Limit | Default |
| --- | --- |
| Request body | 32 MiB |
| Whole request, including a streamed response | 15 minutes |
| Upstream response headers | 10 minutes |
| Upstream connect and TLS handshake | 10 seconds each |
| Client request headers (`Server()`) | 10 seconds, 64 KiB |

Responses stream: the proxy flushes after every write, so server-sent events reach the sandbox as they arrive. The gateway logs one line per request with the job, generation, provider, method, allowlisted path, status, request and response bytes, and duration. It never logs the token, the key, or a path that did not match the allowlist, and no error message contains the key.

### Tunnel

A grant issued with `Tunnel` (`"tunnel": true` in the admin API) opens CONNECT tunnels instead of routes, so a sandbox can use the operator's own harness login without the gateway seeing it. The sandboxed worker issues one for an agent with an [operator login](#operator-login). On the same listener, a `CONNECT host:443` with `Proxy-Authorization: Basic` whose password is the token gets the same expiry and revoke checks as a route. A route grant cannot open a tunnel, and a tunnel grant cannot use a route. A tunnel grant must not carry `Keys`: the admin API and `AdminClient` refuse one that does, and the gateway never sends a key for it. The host must be in a fixed table for the grant's providers: `api.anthropic.com` for Anthropic, `api.openai.com` for OpenAI, and `generativelanguage.googleapis.com` for Google. Only port 443 is allowed, and IP literals are refused. The gateway resolves the name itself and refuses it if any address is loopback, link-local, private (RFC 1918 or ULA), a metadata address, or another non-public range. It then dials the checked address, so DNS cannot change the answer between the check and the dial. `MaxRequests` caps the grant's tunnel connections and `MaxRequestBytes` caps the bytes spliced in both directions; the tunnel closes when the bytes run out. Revoke and expiry close open tunnels. The gateway never parses the stream, so the client's TLS runs end to end and the gateway adds no header. It logs one line per tunnel with the job, generation, quoted target, status, result, and bytes each way, and never a header value. OAuth refresh and sign-in hosts are not in the table until they are verified. Unit tests use a fake TLS upstream and an injected host table, resolver, and dialer, with no real network.

### The gateway service

`factory gateway --config <absolute path>` runs the gateway on its own, outside the worker that controls Docker. A sandboxed worker issues and revokes its grants through the admin API. The config is strict JSON: unknown fields, duplicate keys, and trailing data are refused, and secrets live in their own files, never in the JSON.

| Field | Meaning |
| --- | --- |
| `listen` | Address for sandbox traffic, such as `:8080`. |
| `admin_listen` | Address for the admin API: one IP address and port, such as the gateway's fixed address on a control network it shares with the worker (`10.20.0.5:9090`), or `127.0.0.1:9090`. Wildcards (`:9090`, `0.0.0.0`, `[::]`) and host names are refused, because the gateway joins every attempt network and a wildcard would listen there too. |
| `admin_secret_file` | Absolute path of an owner-only (0600 or 0400) file holding the admin bearer secret: 32 to 4,096 printable bytes, no newline. Generate it, for example with `openssl rand -hex 32`; never choose one by hand. |
| `upstreams` | `anthropic`, `openai`, and `google`, each with an optional `base_url` and an optional `key_file`, a static key in the same kind of private file. Without a static key, every grant for that provider must bring its own. |
| `default_max_requests`, `default_max_bytes` | A grant's budget when the request names none. Defaults 2,000 requests and 256 MiB. |

The admin API needs `Authorization: Bearer <secret>` on every call. The gateway compares SHA-256 hashes of the presented and configured secrets in constant time, so neither content nor length leaks, and refuses anything else with `401`. After 20 failed calls within a minute it refuses every admin call, the right secret included, with `429` and `Retry-After` for a minute, and logs that once without any presented secret. Replies carry `Cache-Control: no-store`.

The admin API is out of the sandboxes' reach by construction, not by convention. An attempt network is internal and has no gateway router, so a sandbox has a route only to addresses on its own network. The admin API listens only on the one address `admin_listen` names, which is on another network, so neither the gateway's name nor its address on the attempt network nor the admin address answers from a sandbox. In Compose, put the gateway and the worker on a control network with a fixed subnet, give the gateway a fixed `ipv4_address` there, and set `admin_listen` to it; the gateway then also joins each attempt network as the worker creates it.

| Call | Body | Reply |
| --- | --- | --- |
| `GET /v1/health` | none | `{"status":"ok","providers":[...]}` |
| `POST /v1/grants` | `job_id`, `generation`, `providers`, `ttl_seconds` (1 to 86,400), optional `max_requests`, `max_bytes`, and `keys` (provider to key) | `{"token":...,"expires_at":...}` |
| `POST /v1/grants/revoke` | `{"token":...}` | `{"requests_left":...,"bytes_left":...}`, what was left of the grant's budget; `204` for an unknown or already revoked token |

A revoke stops the grant's requests that are still running and waits up to two seconds for them to end before it answers. A request counts as spent once it is admitted, and one that does not end in time counts with all the bytes it reserved, so the answer is never more than what was left. A gateway from before this answer sends `204` for every revoke.

Requests are one JSON object of at most 64 KiB with known fields only; anything else gets `400` or `413`, and error replies never repeat a key. The service logs one line per issue and revoke with the job, attempt, providers, and lifetime, and never a key, token, or the secret. `gateway.AdminClient` is the worker's client for these calls; it ignores proxy settings so the secret and keys go only to the gateway.

### Attempt networks

Each attempt gets its own network, so concurrent attempts cannot reach each other. `Docker.CreateNetwork(ctx, job, generation)` runs `docker network create --driver=bridge --internal --ipv6=false --opt=com.docker.network.bridge.inhibit_ipv4=true` with the same labels as the attempt's containers and the name `factory-sbx-<16 hex>`, checks the network with `docker network inspect`, and connects the gateway container to it with `docker network connect`. If any step fails, it removes the network again. A daemon that has run out of address pools gives `ErrAddressPool` with the `default-address-pools` setting to raise; Docker's defaults hold about 31 bridge networks.

The run's `GatewayAccess` carries the network's name, the gateway's URL on it (`http://<gateway container>:<port>`, which Docker's DNS resolves on the network), and the token. A run without gateway access keeps `--network=none`; a run with it is refused unless its network is internal (no route out), has IPv6 off, and has `inhibit_ipv4`, which leaves the host without an IPv4 address on it. `none`, `host`, and `bridge` are refused by name.

The kernel still gives each host bridge an IPv6 link-local (`fe80::/64`) address. It is not a way out: on a network with IPv6 off, Docker sets `disable_ipv6=1` on the container's interface, so the sandbox has no IPv6 address and connecting to the host's link-local address fails with "network is unreachable". The sandbox cannot turn IPv6 back on, because it has no capabilities and a read-only root. The real-Docker test checks all three: only a link-local address on the host bridge, `disable_ipv6=1` with no IPv6 address in the sandbox, and a host listener on `[::]` that no sandbox reaches. This relies on the daemon disabling IPv6 per interface, which Docker 29 does; the preflight does not check it.

`Network.Remove()` disconnects every container still on the network, the gateway included, and removes it. It runs after the attempt's sandbox is cleaned up, and a network that is already gone counts as removed, so it can be repeated.

The container gets exactly four variables: `ANTHROPIC_BASE_URL=<gateway>/anthropic`, `ANTHROPIC_API_KEY=<token>`, `OPENAI_BASE_URL=<gateway>/openai/v1`, and `OPENAI_API_KEY=<token>`. They are passed as `--env=<name>` with the value in the docker CLI's own environment, so the token is not on the command line. The CLI's environment is the worker's with those four names replaced, so a key the worker holds under the same name can never be copied in.

### Preflight and sweep

`sandbox.Preflight(ctx, config, options)` checks the Docker host before the worker takes a job and returns a `*PreflightError` naming the check that failed, with what to do about it:

- `docker info` must answer and show a Linux daemon. The docker CLI may reach a daemon on the same machine through its socket, or a separate sandbox host through `DOCKER_HOST` or the `docker_binary` setting; a public service should use a separate host.
- Seccomp must be active and not `unconfined`.
- The runtime mode is `auto` (the default: `runsc` when the daemon has it, otherwise the daemon's default), `runsc`, or `runc`. With `require_gvisor`, the preflight fails unless containers will run under gVisor. The report's runtime is what the worker passes as `DockerConfig.Runtime`.
- Without gVisor, a daemon with neither AppArmor nor SELinux gets a warning, not a failure. Rootless mode is reported.
- The pinned image must be present, and is pulled if it is not; `docker image inspect` must show the pinned digest as its ID or one of its repository digests. An image pinned by its ID is never pulled, because `docker pull` would read the ID as a tag of a repository named `sha256`; when it is missing, the check says to run `make up` again.
- The gateway check is the caller's function, such as `AdminClient.Health`, because the sandbox package does not import the gateway.
- With a gateway container set, an attempt network is created, joined by the gateway, and removed.
- It warns when fewer than about 8 address pools are free.

`Docker.Sweep(ctx)` removes the containers and networks labelled `factory.sandbox=true` and with this worker's `factory.sandbox.worker` label, disconnecting what is still on a network first. It never touches another worker's leftovers. It needs the worker ID, runs at worker start before the worker takes a job, stops when its context ends, and can be repeated. Worker IDs must be unique among the workers that share a Docker host: two workers with the same ID would sweep each other's running sandboxes.

### Worker settings

The remote worker config takes a `sandbox` block, checked only when `enabled` is true. Without the block, or with `enabled` false, the worker runs jobs as before.

| Field | Meaning |
| --- | --- |
| `enabled` | Turns the sandbox on. |
| `image` | The agent image, pinned as `name@sha256:<digest>` or by its image ID, `sha256:<id>`. |
| `docker_binary` | Absolute path of the docker CLI. Default `docker` on `PATH`. |
| `runtime`, `require_gvisor` | `auto`, `runsc`, or `runc`; `require_gvisor` with `runc` is refused. |
| `limits` | `memory_bytes`, `scratch_bytes`, `cpus`, `pids`, and `run_timeout`, which must not exceed `limits.job_timeout` and defaults to it. |
| `gateway` | `admin_url` (HTTPS, loopback HTTP, or HTTP with `allow_insecure_http`), `admin_secret_file` (absolute), `url` (the gateway on attempt networks; its host must be `container`), `container` (the gateway container's name), and `max_requests` and `max_bytes`, the budget of one attempt, which all its containers share. Zero or unset takes the gateway's defaults. |
| `logins` | Optional, by adapter: `{"claude": {"env": ["CLAUDE_CODE_OAUTH_TOKEN"]}}`. The names of the worker's environment variables that hold that agent's [operator login](#operator-login). |

With the sandbox on, every harness profile must use the `claude`, `codex`, `opencode`, `pi`, or `gemini` adapter; generic profiles and `a2a-pi` are refused.

### Which harnesses can use it

Claude Code, Codex, OpenCode, Pi, and Gemini CLI are supported. Gemini CLI uses only a Gemini API key in the sandbox; Google sign-in and Vertex AI are not supported.

| Harness | Key from | Base URL to set | Paths it calls |
| --- | --- | --- | --- |
| Claude Code | `ANTHROPIC_API_KEY` | `ANTHROPIC_BASE_URL=<gateway>/anthropic`, as passed | `/v1/messages` (with `?beta=true`), `/v1/messages/count_tokens`, `/v1/models` |
| Codex | `CODEX_API_KEY` | `<gateway>/openai/v1` | `/v1/responses` |
| OpenCode | `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` | the provider's `baseURL`: `<gateway>/anthropic/v1` or `<gateway>/openai/v1` | `/v1/messages`, or `/v1/responses` and `/v1/chat/completions` |
| Pi | a key in its `models.json` provider | `baseUrl` in `models.json`: `<gateway>/openai/v1` with `api` `openai-completions`, or `<gateway>/anthropic` with `anthropic-messages` | `/v1/chat/completions`, or `/v1/messages` |
| Gemini CLI | `GEMINI_API_KEY` | `GOOGLE_GEMINI_BASE_URL=<gateway>/google` | `/v1beta/models/<model>:streamGenerateContent` (with `?alt=sse`), `:generateContent`, `:countTokens` |

These paths come from Factory's end-to-end fake model, its Pi `models.json`, and Gemini CLI's Gemini API client, and are all in the gateway's allowlist. The agent sandbox's helper sets each agent's key and base URL from the six gateway variables; see [agent mode](#agent-mode). For Codex it sets the runner's `HTTPOnly`, which defines a `factory` provider for the base URL with `wire_api="responses"` and `supports_websockets=false`: Codex's built-in OpenAI provider opens a websocket first and does not fall back, and the gateway refuses upgrades. Gemini CLI runs with the root-owned system settings that the image copies to `/opt/factory/gemini-system-settings.json`, as it does natively, and keeps its home and session ID in the job's state. Each of the first four real CLIs in the agent image reaches the gateway fixture with the token; Gemini CLI has been checked with the fake agent only. No turn has been run against a real model.

Without an [operator login](#operator-login), a Claude subscription sign-in (`CLAUDE_CODE_OAUTH_TOKEN` or a credentials file) on the worker's host is not used in the sandbox. A sandboxed worker ignores it and logs one warning when it finds one.

### Tests

Unit tests use `httptest` for the client and the upstream. They cover the real key replacing the token and the client's credentials and hop-by-hop headers being dropped, the OpenAI bearer key and base path, the Google key header, its path pattern, and its query filter, unknown, tampered, expired, revoked, and wrong-provider tokens, paths, methods, and upgrades outside the allowlist, request and byte budgets with declared and unknown lengths, the body cap, a hung upstream and a long stream cut by the timeout, events flushed one at a time, revoke stopping an in-flight stream, the token and key absent from logs and responses even when the upstream echoes the key, and 60 concurrent requests sharing one budget under `-race`. They also cover per-grant keys being sent upstream, winning over a static key, and being dropped on revoke and on expiry without traffic; the admin API's authentication, failed-authentication throttle, issue, revoke, defaults, refusals, and logs without secrets; the strict service config, including the refusal of a wildcard or host-name `admin_listen`; and `factory gateway`'s argument and config checks. Docker unit tests check the network and the six name-only `--env` flags, the values the docker CLI sees, that a worker key under the same name does not reach it, `--network=none` without gateway access, and refusals for a missing, non-internal, IPv6, host-addressed, `none`, `host`, or `bridge` network, and bad gateway URLs and tokens. They also check attempt network creation, labels, the gateway joining, removal after a failed step, address-pool exhaustion, idempotent removal, the sweep leaving other workers' containers and networks alone and stopping when its context is canceled, the preflight's reading of sample `docker info` output (seccomp off or unconfined, gVisor present or absent or required, rootless, no AppArmor, address pools), the image pull and digest check, and the gateway and network checks.

`make test-sandbox-docker` also runs a real-Docker test. It creates a uniquely named internal network with `inhibit_ipv4`, checks that the host bridge has no address, and runs the gateway on it from `internal/sandbox/testdata/gateway-fixture`, a test-only program built by the test and run from the helper image with a read-only mount, so no other image is needed. The fixture puts a fake provider on its own loopback and holds a random fake key; no real provider is called. A sandbox run on the network then reaches both gateway routes with its token and gets the fake provider's reply that it saw the real key and not the token. The run also shows the outside address unreachable, a public name unresolvable, the environment limited to the image's own variables and the six gateway variables, the key variables equal to the token, and the real key in no variable and no result file. The gateway's log has both requests with the job and attempt, and neither the key nor the token. The test removes the containers and the network it created.

A second real-Docker test runs `factory gateway` as a container from the helper image, with the factory binary built by the test and mounted read-only, and a fake provider (`internal/sandbox/testdata/netprobe`) on the gateway's loopback. The gateway's admin API listens on its fixed address on a control network, as in Compose. The test issues each of two attempts a grant with its own fake key through the admin API, gives each an attempt network, and shows that each sandbox reaches both gateway routes and the fake provider gets that attempt's key. A listener on one attempt network cannot be reached from the other by name or by address, while a container on its own network can reach it. A sandbox cannot reach the admin API by the gateway's name, its attempt-network address, or the admin address, while a wildcard listener in the gateway's network namespace, the control, answers. Sandboxes have IPv6 off and cannot reach the host, as described under [attempt networks](#attempt-networks). The sweep removes only this worker's containers and networks, leaving another worker's, and the preflight passes against the real daemon and gateway. The gateway's log holds no key, token, or admin secret.

## The agent sandbox

This is part of step 4. It runs a real agent in the Docker backend's container, through the gateway, and brings its work back. [The sandboxed worker](#the-sandboxed-worker) uses it for each attempt.

### The snapshot

`sandbox.BuildSnapshot(ctx, project, spec, stateDir, scratch)` builds the list of files to send. It sends the project as a plain tree with no `.git`: exactly the files `git ls-files -z --cached --others --exclude-standard` lists, so ignored files such as `.env` stay behind. It skips and lists symlinks, submodules and nested repositories, files that are not regular, unsafe names, and any path with a `.git` component in any letter case. A project that already has a `.factory-job` path is refused. The job folder `.factory-job/` then carries `job.json` and, under `state/`, the thread's agent state from earlier jobs.

`job.json` is a `JobSpec`, decoded strictly: version 1, the mode (`agent`, or `validate` to check that the agent can reach its model), the adapter and provider, the model, the prompt (up to 1 MiB), whether to resume the thread's conversation, the reply limit, and the checks. Each check has a name, an argument list, an advisory flag, and a timeout of up to an hour; a job has up to 32 checks, all advisory or all configured. The adapter and provider must be one of Claude Code with Anthropic, Codex with OpenAI, OpenCode or Pi with either, or Gemini CLI with Google. The prompt is no longer a field of `sandbox.Job`.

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
| `evidence/check-output.json` | For each check, the end of what it printed, whether that was cut, and how long it took. It is a separate file, so a Worker from before it ignores it. |
| `logs/agent.txt`, `logs/checks.txt` | The agent's standard error and the checks' output, up to 1 MiB each. |
| `state/...` | The agent's state for the next job on the thread: regular files only, since agents remake their links on each run. |

The helper removes the token from the reply and logs, and scans every returned file and name for it. When a changed file, its name, or a skipped path holds the token, the run fails with `token_in_changes` and returns no patch, no reply, and no skipped paths, but keeps its logs, checks, and state. A state file that holds the token is withheld and counted in `state_withheld`; the rest of the state comes back. When the changes, including the deleted list, do not fit the result limits, the run fails with `result_too_large` and returns no patch. State that does not fit or cannot be read is dropped as a whole and reported with `state_dropped`.

What the real agents keep in state was measured by running each one in the image against the gateway fixture, with no real model: the fixture's fake provider does not answer in a model protocol, so every turn ended `agent_failed`, and a completed turn may write more. Claude Code wrote `.claude.json`, a backup of it, a plugin store entry, and its session transcript under `claude-config/`, plus `claude-session-id`. Codex wrote about 80 files under `codex-home/`: SQLite databases with their write-ahead logs (state, logs, goals, memories, queue, thread history), its session rollout, its bundled system skills, lock files, and an installation ID. OpenCode, with either provider, wrote its database, its log, a snapshot Git folder per project, and lock files under `opencode-home/`. Pi wrote its thread file. No returned file, in state or elsewhere, held the token, its last 20 characters, or the real key, before or after the scan was added, so `state_withheld` was 0 for every agent.

The result frame is at most 108,074,095 bytes (about 103 MiB) with tar headers, long-name records, and padding. The Docker backend streams it into an unlinked temporary file in the worker's temporary folder, not memory, and `ReadBundle` extracts it as a stream, so the worker's memory does not grow with the result. The helper holds the patch and the state in memory, up to the 64 MiB total, before it writes them. `sandbox.ReadResult` validates the evidence: every value is bounded and from a fixed set, and a reply is allowed only on success. `sandbox.ApplyPatch` applies the patch to a project. It checks every path first and refuses any path in `.git` or `.factory-job`, in any letter case, and any path both written and deleted. That first check covers path syntax only: what is on disk is checked file by file as the patch is applied, so a link, a file where a folder should be, or a nested repository stops it part way, and the caller then discards the target. It never writes or deletes through a link, into a nested repository, or over anything that is not a regular file, and it writes each file through a temporary file and a rename, as 0644 or 0755. Nothing else may write to the target meanwhile. The target can hold files the snapshot left out, such as ignored files in a thread's worktree kept from an earlier job, so `sandbox.CheckPatchSent` first refuses a patch that writes or deletes a path that exists in the target but was not sent. `sandbox.ReplaceState` swaps the thread's state folder for the returned one and keeps the old one if that fails. The returned state was written inside the sandbox, so it must only ever feed sandboxed runs.

### The image

The `sandbox-agent` Dockerfile target is `node:24-alpine` with Bash (Claude Code needs it to run commands), Git, ripgrep, fd, and tini, the agents at the agent worker's versions (Claude Code 2.1.337, Codex 0.175.0, OpenCode 1.19.6, Pi 1.3.0, Gemini CLI 0.73.0), Gemini CLI's root-owned system settings, and the helper. It runs as 65532:65532 with HOME at `/work/home`, and `/tmp` is a link to `/work/tmp`, because the root file system is read-only and Codex and OpenCode get no `TMPDIR`. tini is the first process; the helper itself stops the processes agents leave behind. The agent versions are Dockerfile build arguments shared with the agent worker image. It is 2.87 GB, against 3.01 GB for the agent worker image. `make sandbox-agent-image` builds it as `factory-sandbox-agent:local`. The image has no compilers or language toolchains beyond Node, so most project checks end `missing_tool` in it.

The first four agents start, reach the gateway with the token, and keep their state under the backend's flags: they run from the read-only image, and Codex's helper links in `CODEX_HOME` point back into it. The scratch tmpfs was `noexec` until the wiring step. That stopped a project's own programs: in the image, `./run.sh` and `node_modules/.bin/<tool>` failed with `Permission denied`, and so would a test binary that `go test` builds in scratch space, while `sh run.sh` and `node` scripts ran. Because the agent can already run any code through an interpreter, `noexec` did not contain it; it only broke builds and checks. So the scratch tmpfs is now `nosuid` and `nodev` without `noexec`.

### Tests

Unit tests need no Docker. They cover the snapshot's file rule and what it skips, the job file's validation, the result evidence's validation, every apply rule, the state swap, and, in the helper, each adapter's environment and arguments with a fake agent per adapter (including Pi's `models.json`, with no real key written), changes against the baseline after the agent commits, a new conversation when the saved one is gone, an agent failure, a result too large, state too large to return, a `.factory-job` folder the agent made, checks of each outcome, the token absent from what checks are given and from the result, a run failed with `token_in_changes`, a state file withheld for the token, processes the agent left running being stopped, and a changed file or a folder on its path swapped for a link not being followed. They also cover a stop, with the changes and state handed back while the agent or a check runs, also when the agent ignores it, a container that hands back nothing, half a frame, or ends as an older helper does, and a kept result put back whole when a file or the state cannot be written. The state swap's restore of the old state when the swap fails is tested by failing the rename. `make test-sandbox-docker` builds both images and runs real containers: for each of the five agents, with a fake agent in their place that calls the gateway fixture, two jobs on one thread through `sandbox.Run`, with the reply coming back from the fake provider through the gateway, a changed, an added, and a deleted file applied, the agent's link skipped and listed, a check that passes and one whose tool is missing, and the state returned by the first job resumed by the second. Another test cancels a run while the agent is working and checks that the container is gone, and one stops a run the way a person does and checks that its changes and state come back. A CI job runs `make test-sandbox-docker` on Linux with the runner's default classic image store, and the end-to-end job uses the containerd store, so image-ID pins are tested with both.

## The sandboxed worker

With `sandbox.enabled`, `factory worker` checks the sandbox before it contacts the Controller and refuses to start when the sandbox is not ready. It reads the gateway's admin secret, runs the preflight with the gateway's admin health as its gateway check, logs the preflight's warnings, and uses the runtime the preflight chose. It does not look for agent CLIs on its own `PATH`, because the agents run from the image. While it runs, it checks the Docker daemon (`docker version`) and the gateway's admin health at most every 20 seconds, with a five-second limit, when it claims or sends a heartbeat. While either fails, it reports `execution_ready: false`, so the Controller gives it no job (and, when the web UI setup directory is configured, shows it as not ready); once both answer again, it reports readiness as before. The first check comes 20 seconds after the start-up preflight. After it takes its worker lock, it sweeps its own leftover containers and networks; a failed sweep also stops it. Unless Claude Code has an operator login, a Claude subscription sign-in on the worker's host is ignored, with one warning. It also warns when `require_harness_credentials` is off and some agent has no operator login, and when `verification_checks` are set, since those required checks run in the image and fail the job when their program is missing from it.

Only Claude Code, Codex, OpenCode, Pi, and Gemini CLI profiles are accepted. A sandboxed agent is ready only when the Controller sends a saved API key for a provider the gateway serves it: Anthropic for Claude Code, OpenAI for Codex, either for OpenCode and Pi, and Google for Gemini CLI. The worker's own keys and sign-ins never make it ready, except through an [operator login](#operator-login). Keys are reported and sent only with `require_harness_credentials`; without it the worker offers its agents as before and no key is sent, so the gateway's static key files must serve the grant. Harness settings offer each agent's fixed model list; Pi has no catalog on the worker's host, so it offers OpenCode's list. Checking Harness settings runs the agent in the sandbox in `validate` mode, with a grant for the chosen provider, and maps the helper's reason to the usual validation reasons.

For each attempt the worker:

1. plans the project's checks from the attempt's worktree, before the agent runs; the worktree is new for a job's first attempt and is kept from the earlier job for a thread's later ones;
2. builds the snapshot from that worktree and the thread's sandbox state, kept in a `sandbox` folder of the agent's state apart from any state a native harness reads, with a job file holding the adapter, provider, model, prompt, whether to resume, the reply limit, and the planned command checks with a two-minute timeout each;
3. creates the attempt network and issues a grant for the chosen provider only, carrying the Controller's key when there is one, with the configured budget and an expiry one minute past the run timeout;
4. runs the sandbox, then revokes the grant and removes the network on every exit, including a cancel and a panic, with a revoke that has its own ten-second limit and does not end with the job;
5. keeps the run's logs in a new `sandbox-logs-*` folder under the attempt's output, and replaces the thread's sandbox state with the returned state;
6. fails the job unless the agent succeeded, the reply is within the reply limit, and the returned checks are exactly the planned ones by name and order;
7. fails the job if the patch writes or deletes a path that exists in the worktree but was not in the snapshot, such as an ignored `.env` kept from an earlier job; otherwise applies the patch to the worktree, and records the sandbox's check outcomes as the attempt's evidence: a required check that did not pass, including one that ended `not_completed`, fails the job, and a check whose program is missing from the image says so in its detail;
8. publishes as before.

A project whose plan is the website check, or that has no checks, is planned again after the patch is applied, and that plan runs on the worker's host, since the website check only reads files. Command checks are planned only before the agent runs: a project that gains them during the attempt, such as one the agent creates, does not run them, and never on the host; a website project that gains them gets its pages listed again. The patch is refused rather than applied without the unsent paths, because the checks in the sandbox ran against the whole patch and the published result must be what they checked. A cancel ends the job canceled; [what a stopped run leaves](#a-stopped-run) is described below. A failure of the sandbox, Docker, or the gateway (creating the network, issuing the grant, the run itself, a malformed result, swapping the state, or applying the patch) fails the job and is logged on the worker as an infrastructure failure, without reporting the agent as failing, so its model settings stay confirmed. The agent's own failed status and a timeout, of the job or of the sandbox run, are reported as an agent failure, as they are for an agent on the host. Such a failure, unless the job was canceled, also adds the limitation `The sandbox or model gateway on the Worker failed, not the agent.` to the failed finish's evidence, and the dashboard shows it in plain words with the failed request. A Controller from before that limitation rejects the finish with a 400, so the worker sends it once more without the limitation; the job still ends failed, without the reason. Resuming a thread whose saved conversation is gone starts a new one inside the helper. The agent never runs on the worker's host: the sandboxed runner refuses to run outside the sandbox, so a path that missed the sandbox fails rather than falling back to a local process. The provider key reaches the gateway only through the admin API, never the container's environment, arguments, or snapshot. The GitHub token stays out too: the worker passes it to Git as a credential argument, the checkout's origin has no token, and the snapshot never includes `.git`.

### A steer note during a run

A [steer note](../features/ticket-comments.md#steer-notes) stops the container the way a person's stop does, as described below, and the attempt goes on in a new container. Steps 2 to 7 run again for it, apart from the plan of the checks, which stays the same: a new snapshot from the kept worktree and state, a new network, and a new grant. The first container, its network, and its grant are gone before the second container starts. The new grant asks for the budget the last one left, at least one request and one byte because zero means the gateway's default; when either is used up, it asks for one of both. If the gateway does not say what was left, the new grant asks for the same budget as the last one, and the worker logs that once per attempt. When the stopped container's work cannot be kept, the agent starts again from the last kept worktree with the original task and every note, on the same shared budget, and the result carries the limitation `A note paused the agent, but Factory could not keep its work so far. It started again with your note.`

### A stopped run

When a person stops a ticket's running job, the Worker learns it from a heartbeat and asks the sandbox to stop, as described under the Docker backend. The result says `stopped` and has no reply and no check results. It passes the same checks as a finished run's: the frame, its limits, the paths, the evidence, the secrets check in the helper, and the refusal of a path that exists in the worktree but was not sent. The Worker then sends one more heartbeat, with a five-second limit, because a stop ends the regular ones. Only if the Controller confirms the lease does it apply the changes to the ticket's worktree and swap the sandbox state. It keeps all of it or none: the files a patch touches are held as hard links first, and any failure puts them back. A Worker that itself dies during that short write can leave part of it. The next job on the ticket starts from that worktree and state, as it does for an agent on the host. The stopped job still ends canceled, with no changes, reply, passed checks, or publication.

When the result is missing, late, refused, or comes from an agent that failed by itself, or the lease is not confirmed, nothing is written. If the Worker still holds the job, its canceled finish carries the limitation `The run was stopped, and its changes could not be kept.`, which the ticket shows in plain words. The Worker sends the finish again without it to a Controller that does not know it. A stop before the agent started has nothing to keep and adds nothing.

Only a person's stop and a steer note do this. A timeout, a lost lease, and the Worker's own shutdown kill the container at once and write nothing. While a stopped run hands back its work, a Worker shutdown still kills it at once; the job's timeout no longer applies after a person's stop, because the 15 seconds bound it, but it still ends a hand-back that a steer note asked for; and a lease lost meanwhile is found by the last heartbeat, so nothing is written. A notebook's next job starts in a new workspace, so stopping a notebook job also kills the container at once and keeps nothing.

### Operator login

The default route keeps the real key outside the sandbox. The operator-login route is opt-in per harness and puts the value in the sandbox. Code running in the job, including the agent's tools, can read and use it. Use it only with repositories you trust.

Factory never stores, collects or relays this value: not in the Controller, not in the gateway, not in the job record. It comes from the operator's own environment on the worker host. A Claude.ai subscription sign-in is the person's own, for the unmodified Claude Code binary; do not share one across users or serve other people's requests from it.

The operator names, in the worker config's `sandbox.logins`, the environment variables that hold an agent's own login, and starts the worker with them set:

```json
"sandbox": {
  "enabled": true,
  "logins": {
    "claude": {"env": ["CLAUDE_CODE_OAUTH_TOKEN"]},
    "codex": {"env": ["CODEX_API_KEY"]}
  }
}
```

```sh
sops exec-env secrets.enc.yaml 'factory worker --config /etc/factory/remote-worker.json'
```

With Compose, list the same names under the worker service's `environment:` with no values, so Compose copies them from the shell that runs it, for example `sops exec-env secrets.enc.yaml 'docker compose -f docker-compose.yaml -f docker-compose.sandbox.yaml -f logins.yaml up -d'` with:

```yaml
services:
  worker:
    environment:
      - CLAUDE_CODE_OAUTH_TOKEN
```

`make up` does not add such a file. It keeps a `logins` entry you add to the `sandbox` block it generated in `worker/remote-worker.json`.

- **Names.** Each adapter needs at least one name, with no repeats. A name matches `^[A-Z][A-Z0-9_]{0,63}$` and is not `PATH`, `HOME`, a `FACTORY_` or `DOCKER_` name, or one ending in `_PROXY` or `_BASE_URL`. Every adapter the sandbox runs takes a login. Codex needs `CODEX_API_KEY` in its list, because the Codex CLI signs in with no other variable. Gemini CLI's list must be exactly `GEMINI_API_KEY`: in the sandbox it signs in only with a Gemini API key, not with Google sign-in or Vertex AI, so no other Google or Node setting is passed to it. `CLAUDE_CODE_OAUTH_TOKEN` is accepted for Claude Code.
- **Values.** The config holds names only. The worker passes each name to `docker run` as `--env=NAME`, so the docker CLI copies the value from the worker's environment; no value is in the config, the arguments, the job file, or a log. Each value must be at least 8 characters, so that removing it from what comes back (see below) cannot match ordinary text; real provider keys and sign-in tokens are much longer. An agent with a login is ready only while every named variable has such a value, whether or not `require_harness_credentials` is on, and an attempt or model check that finds one missing or too short fails before the sandbox starts, with an error that names the variable and never shows the value. The Controller sends no saved key for that agent, and a login wins over a key saved in AI model settings.
- **Network.** The attempt's grant is a [tunnel](#tunnel) grant with no keys, and the sandbox gets only `HTTPS_PROXY=http://factory:<token>@<gateway>` with the login. The proxy reaches the container through a private (0600) `--env-file` that the worker removes when the docker CLI exits, not through the CLI's own environment, so the CLI keeps the worker's own proxy settings for its calls to the Docker daemon and the token stays off the command line. The agent calls the provider's own API host through the gateway's tunnel, so the gateway never sees the login, and it allows only `api.anthropic.com`, `api.openai.com`, and `generativelanguage.googleapis.com` on port 443. OAuth refresh and sign-in hosts are not allowed. The agent gets no gateway base URL. Codex runs with `--disable plugins --disable remote_plugin --disable api_key_model_discovery`, because those features call `chatgpt.com` and GitHub, sending the key to the first. Pi gets the provider's standard key variable (`ANTHROPIC_API_KEY` or `OPENAI_API_KEY`) as the `apiKey` in its `models.json`, with no `baseUrl`, when that variable is one of the login names.
- **What comes back.** As a best-effort backstop against accidental leaks, the helper looks for the token and every login value, by exact match, in what it returns: it replaces them in the agent's log, the reply, and its own error messages, fails the job with `token_in_changes` when the changes hold one, and withholds a state file that holds one. This does not protect the login from job code, which can read it and send or store it in any encoded form. Checks get neither the login nor `HTTPS_PROXY`.
- **Warnings.** At start the worker logs `sandbox: <harness> uses an operator login; job code in the sandbox can read it` once for each such agent.

Unit tests cover the name rules and refusals in the config and the job file, the name-only `--env` flags, the proxy URL in a private env file that is gone after the run while the docker CLI keeps the worker's own `HTTPS_PROXY`, empty and short values refused by name only, a tunnel grant with no key, readiness only with every value usable, with or without `require_harness_credentials`, an attempt with a missing value running nothing, the warnings, each runner's added environment and Codex's flags, and, in the helper, each agent's environment with a fake agent, the login removed from the log, the reply, and errors, changes and state that hold it failing or withheld, and checks that see neither. `make test-sandbox-docker` runs each of the five fake agents with a login from the test's environment: the agent calls the provider host through the gateway fixture's tunnel, which an end-to-end-only build of the gateway sends to the fixture's fake TLS provider, and the test checks that the provider saw the login, the gateway's log shows the tunnel and holds no login, and nothing the sandbox returned holds the login or the token. No real provider has been called with a login, so what an agent does after a successful sign-in is untested.

Unit tests use the fake backend and a fake admin API. They cover the job file and the files sent, the grant's provider, key, budget, and expiry, the patch, state, and logs coming back, the grant revoked and the network removed when the agent fails, the sandbox fails, the result is malformed, the run is canceled, or the run panics, a missing key sending no key, results whose checks or reply do not match being refused, validation sending only the job file, a patch refused for replacing an ignored file the snapshot left out, a whole attempt through the Controller with checks run only in the sandbox and the result published, a failed required check failing the job, a missing tool's detail, a cancel ending canceled even when the backend's error hides the cancel, which failures report the agent as failing and which add the sandbox limitation, a finish an older Controller rejects for that limitation sent again without it, readiness false while the sandbox health check fails and true again once it passes, the website pages listed again after the change, readiness only with a saved key, and a worker whose preflight or admin secret fails refusing to start before any request to the Controller.

## What later steps need from the Docker backend

- Steps 3 and 4 so far delivered the gateway and its service, attempt networks, the preflight and sweep, the worker settings, and, in the agent sandbox image, the model-backed harness with the prompt inside the snapshot.
- The wiring into the remote worker is built; see [the sandboxed worker](#the-sandboxed-worker). `make up` runs it in the Compose stack with either of Docker's image stores, by default for a new stack and with `SANDBOX=on` for an existing one, and tags the pinned image so that rebuilding `factory-sandbox-agent:local` elsewhere does not remove it; see [Run agents in a sandbox](../features/compose-local-control-plane.md#run-agents-in-a-sandbox).
- The per-grant keys are the Controller's saved AI model keys, sent per attempt with `require_harness_credentials`, or else static key files on the gateway.
- A Compose service or deployment guide that runs `factory gateway` on a network with a route to the providers, not inside the worker that controls Docker.
- The memory cap must stay larger than the scratch size, because tmpfs pages count against it.

## Open decisions

- Model-token budgets. Counting input and output tokens means parsing each provider's usage, including streamed events, and a request can overrun a budget before its usage is known.
- Which toolchains the agent sandbox image carries, or how a project chooses an image, so that its checks can run there.
- The website check is not part of `job.json` yet.
- Whether the gateway should accept an outbound proxy for operators who need one. It ignores proxy environment variables today.
- The preflight checks the daemon's seccomp setting, not each container's profile; a daemon with a custom default profile is trusted as configured.
- A `--ulimit nofile` cap. The agent image runs tini as its first process, and the helper stops the processes agents and checks leave behind.
- A `Cancel` after a run already finished successfully does not change the result `Wait` returns.
- Whether to reject names that differ only by letter case, which matters for macOS workers.
- Whether staging files are synced to disk before the result is applied.
