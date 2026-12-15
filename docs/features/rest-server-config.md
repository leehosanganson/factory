# REST server configuration

This is the detailed configuration reference for the currently implemented `factory server` and both `factory worker` modes; it is not the full target Worker protocol. The standalone HTTP Worker uses the Controller-mediated Worker API and a basic shared secret. The legacy Worker connects directly to PostgreSQL and may also use the separate mTLS worker-session listener. The target product direction is described in [Factory Worker MVP](../roadmap/factory-unit-mvp.md). Configuration is operator-selected, not caller-controlled. For `factory server`, the legacy `api_key_file` is required and remains an operator credential. Named `principals` configure additional bearer credentials by stable ID and role (`submitter` or `operator`); at least one named operator must be enabled. Every operator credential retains operator-wide job listing, inspection, operations, cancellation, and eligible recovery authority. Submitters may submit work and inspect/list only jobs attributed to their principal. A submitter has no access to operations or operator actions. Each verifier file is a private version-1 JSON digest file; raw bearer values are not stored in server JSON or the verifier. The legacy shared key maps to `legacy-shared` and remains operator-wide. A local process or container is not a security sandbox.

```json
{
  "mode": "local_process",
  "repositories": {
    "widget": "/srv/factory/checkouts/widget"
  },
  "harness": {
    "executable": "/usr/local/bin/pi",
    "args": [
      "-p",
      "--no-session",
      "--append-system-prompt",
      "{system_prompt}",
      "{task}"
    ]
  },
  "api_key_file": "/run/secrets/factory-api-key",
  "principals": [
    {
      "id": "alice",
      "role": "submitter",
      "token_file": "/run/secrets/factory-alice-verifier.json",
      "enabled": true
    },
    {
      "id": "factory-operator",
      "role": "operator",
      "token_file": "/run/secrets/factory-operator-verifier.json",
      "enabled": true
    }
  ],
  "persistence": {
    "backend": "sqlite",
    "path": "/var/lib/factory/jobs.db"
  },
  "web_ui": {
    "enabled": true,
    "operator_id": "factory-operator"
  },
  "worker_listener": {
    "listen_address": "127.0.0.1:8081",
    "server_cert_file": "/run/secrets/factory-worker-api.crt",
    "server_key_file": "/run/secrets/factory-worker-api.key",
    "client_ca_file": "/run/secrets/factory-worker-ca.crt",
    "max_client_cert_lifetime": "REPLACE_WITH_OPERATOR_SELECTED_DURATION",
    "certificates": [
      {
        "sha256": "0000000000000000000000000000000000000000000000000000000000000000",
        "principal_id": "worker-1",
        "enabled": true
      }
    ]
  },
  "github_webhook": {
    "secret_file": "/run/secrets/factory-github-webhook",
    "trigger_label": "factory:ready",
    "sources": {"acme/issues": "widget"},
    "owners": {"acme/issues": "factory-operator"},
    "owner_generations": {"acme/issues": 1}
  },
  "provider": {
    "backend": "github",
    "token_file": "/run/secrets/github-token",
    "base_branch": "main",
    "repositories": {
      "widget": "acme/widget"
    }
  },
  "verification_checks": [
    ["go", "test", "./..."],
    ["go", "vet", "./..."]
  ],
  "parallel_subtasks": {
    "enabled": true,
    "max_concurrency": 4
  },
  "limits": {
    "request_body_bytes": 524288,
    "task_bytes": 262144,
    "queue_capacity": 32,
    "workers": 2,
    "max_records": 1000,
    "max_events_per_job": 200,
    "registry_bytes": 268435456,
    "job_timeout": "30m",
    "harness_output_bytes": 1048576
  }
}
```

For `factory server`, `workers_enabled` defaults to `true`; set it to `false` only for a PostgreSQL-backed API control plane intended to share the database with separately launched direct-PostgreSQL workers. To enable the separate HTTP Worker API, add `"remote_worker_api": {"enabled": true, "secret_file": "/absolute/private/path" }` to server JSON. This block accepts only `enabled` and `secret_file`, requires PostgreSQL persistence, and loads a private regular secret file with at least 32 bytes. Its secret is separate from `api_key_file`, named `principals`, and worker-session credentials. The Controller API listener does not terminate TLS: use HTTPS through a TLS-terminating proxy except for loopback-only development. The separate standalone worker is started with `factory worker remote --config <absolute-path>` and uses a strict, independent configuration with no DSN, API-caller, or server fields. Its required fields are `controller_base_url`, `shared_secret_file`, `worker_id`, `repositories`, `harness_profiles`, and `limits`; `verification_checks` is optional. The optional `allow_insecure_http` boolean defaults to `false`; enable it only for a private, trusted HTTP network. See [REST worker process](rest-worker.md) for the complete schema and protocol behavior.

The legacy `factory worker --config <absolute-path>` uses the strict shared server config plus its required worker-only `worker_controller` block and requires `persistence.backend: "postgres"`; its config may omit `api_key_file` and `principals` because it opens no human API. `worker_controller` requires `base_url` (an HTTPS origin URL), `client_cert_file`, `client_key_file`, and `server_ca_file` (absolute paths). The client private key must be in an effective-user-owned regular file, owner-readable and inaccessible to group/others. No path component may traverse a symlink; special files are rejected without blocking, and key files are limited to 1 MiB. The public server CA file is not subject to this private-key file policy. Key loading failures stop worker startup and report no configured path or key contents. Factory does not issue or generate the worker key or its certificate, or manage their issuance, rotation, or revocation lifecycle. Server mode rejects `worker_controller`. Heartbeat interval is fixed by the program. Keep trusted repository, harness, limits, provider, and PostgreSQL settings consistent across processes. In particular, every process sharing the database must use the same `limits.workers` value, which is the database-wide execution cap. The direct-PostgreSQL Worker and its limitations are detailed in [REST worker process](rest-worker.md).

`web_ui` is optional and disabled by default. When enabled, `operator_id` must identify an enabled named operator; the UI is served on the same listener. Optional `password_file` is an absolute path to a private version-1 web password verifier mapping usernames to enabled principals. When set, browser token login is disabled; API bearer authentication is unchanged. Without it, existing named-token browser login remains available. Password file changes require a restart. HTTPS is required for its Secure session cookie. See [the embedded REST operator dashboard guide](rest-web-ui.md) for the narrow proxy routes, sessions, CSRF, and container image. The optional `github_webhook` accepts only GitHub `issues.labeled` events at `POST /v1/webhooks/github/issues`. It requires PostgreSQL storage, an absolute private secret file containing at least 32 bytes, an exact trigger label, matching `sources` and `owners` maps, and an `owner_generations` entry for each source. Register every exact source/label pair as `webhook` in the shared PostgreSQL database before startup. See [GitHub issue intake ownership](intake-owner.md). Each exact `owner/repository` source maps to an existing repository alias and an enabled named Factory principal; the event cannot select either. HMAC validation uses the exact raw request bytes. Delivery ID and body digest are persisted atomically with the canonical Thread and Job, while raw event body and signature are not retained. See [GitHub issue webhook](github-issue-webhook.md). `listen_address` defaults to `127.0.0.1:8080`; explicitly binding a non-loopback address exposes the API on that interface and requires suitable network controls. The optional `worker_listener` is a separate TLS/mTLS listener and must use a different address from the job API listener. It requires configured SQLite or PostgreSQL persistence, absolute server certificate/key and client CA file paths, an operator-selected positive `max_client_cert_lifetime` duration string, and either inline certificate mappings or a `mapping_file`. Select the duration to match your certificate issuance and rotation policy; Factory does not set a universal lifetime recommendation. Client certificates with an invalid validity interval or a span longer than this cap are rejected with the generic unauthenticated response before mapping or session/capability access. Existing configs with `worker_listener` must add this required setting. Each lowercase 64-character `sha256` is compared against SHA-256 of the exact client leaf certificate DER; `principal_id` is stable configured identity, not a trusted certificate subject. Configure either the legacy inline `certificates` array or `mapping_file`, not both. The mapping file is an operator-managed version-1 JSON file with a `mappings` array of `{ "sha256": "<lowercase SHA-256>", "principal_id": "<stable-id>" }` entries. Duplicate fingerprints are rejected; multiple distinct certificate fingerprints may map to the same principal for overlap rotation. Removal permanently revokes a fingerprint, and restart/reload cannot add it back. Mapping-file changes are persisted and audited in SQLite/PostgreSQL; `SIGHUP` reloads only this file, and invalid candidates leave the current mappings active. The listener requires a verified client certificate chain and exposes only health/readiness, session registration, capability-authenticated own-session inspection and retirement, `POST /v1/worker/session/heartbeat`, and the existing mTLS-authenticated explicit session retirement route. Capability routes derive the session from the bearer token and reject caller-selected session IDs. Registration returns a random 256-bit bearer capability with a 15-minute expiry; only its SHA-256 digest and expiry are stored. A same-principal/same-boot retry rotates the capability, returns the replacement once, and invalidates the previous capability. Issuance, rotation, and renewal audit events store the digest and expiry in the same transaction as the capability update. Capability authentication requires an `Authorization: Bearer` token and a client certificate mapped to the same principal. Both retirement routes invalidate the current capability. Heartbeat accepts only `{}` with no unknown fields, persists a monotonic `heartbeat_at` for the active session, and extends the same capability's expiry when its remaining lifetime reaches half of the 15-minute TTL. Renewal retains the capability digest and is audited atomically with the heartbeat update. Presence is advisory only: future availability policy may use staleness only when considering new assignments; stale heartbeat does not prove process stop or authorize recovery, cleanup, replay, or reassignment. Separately launched `factory worker` processes register before their coordinator starts and send periodic HTTPS/mTLS heartbeats; they do not retire sessions at shutdown. A stale active session can require authenticated operator retirement before a new boot registers. Authentication diagnostics report only bounded success/failure outcomes; they omit principals, certificate data, request bodies, and credentials. A retired principal/boot ID pair cannot be registered again, while a different boot ID may register only after explicit retirement. The configured certificate lifetime cap is checked before identity mapping and session/capability access; Factory does not issue or manage worker credentials. This slice still does not implement worker job protocol operations or issuance, storage, renewal, and lifetime management for worker private keys. Mapping-file reload and certificate-fingerprint revocation are implemented, but they do not revoke or stop active worker processes.

To prepare a client key and PKCS#10 certificate signing request (CSR) for an operator-managed CA, use an existing tool such as [OpenSSL `req`](https://docs.openssl.org/3.6/man1/openssl-req/) rather than treating Factory as a CA. For example, in a private working directory with OpenSSL 3.x (use the key algorithm/size required by the operator's CA and client policy):

```sh
umask 077
openssl req -new -newkey rsa:3072 \
  -keyout worker.key -out worker.csr \
  -subj "/CN=worker-1" \
  -addext "extendedKeyUsage=clientAuth"
```

OpenSSL prompts for a passphrase to encrypt the generated private key; retain that passphrase in an operator-approved secret manager and do not put it in command-line arguments, shell history, logs, or the CSR request. Never send `worker.key` to the CA. Submit only `worker.csr` through the CA's approved process, and require the issued leaf certificate to be valid for TLS client authentication and within the configured `max_client_cert_lifetime`. The CA controls what subject and extensions appear in the certificate; the example subject and requested extension are not authorization claims. Factory authorizes a client certificate by validating its chain against `client_ca_file` and mapping the SHA-256 fingerprint of the exact issued leaf-certificate DER to a `principal_id`. Compute/configure that fingerprint from the certificate returned by the CA; do not map the CSR or public-key fingerprint. The listener currently exposes only health/readiness and worker-session operations, not worker Job execution. The encrypted-key passphrase/unlock mechanism for any future worker client is not part of the current protocol, so this preparation recipe does not make a worker execution client available.

`repositories` maps a validated alias to an absolute checkout root; callers cannot supply paths. Before listening, the server verifies each configured path is an existing directory and the exact canonical Git working-tree root. Subdirectories, bare repositories, and symlink/path-indirected roots are rejected; linked worktree roots are accepted. Git must be installed. Validation errors identify the alias without echoing configured paths.

`harness` is a fixed executable and argv, never shell text. Arguments must contain `{task}` and `{system_prompt}` exactly once; other placeholders are rejected. `verification_checks` is an optional list of trusted operator-configured argv arrays invoked after workflow stages; callers cannot provide or change checks. When `verification_checks` is empty or omitted, the server's own workers (and a direct-PostgreSQL `factory worker`) follow the project's saved check choice after the workflow succeeds, the same way a remote Worker does: Automatic runs the advisory checks detected from the project's files, or the built-in website check, in the job's worktree with no inherited secrets; "I'll check it myself" runs nothing; see [Worker checks](rest-worker.md) for detection, limits, and cleanup. The optional boolean `auto_checks` defaults to `true`; `false` turns off detection, so with no `verification_checks` and the Automatic choice no checks run. The strict schema bounds `verification_checks` to 16 commands, 32 nonempty argv elements per command, and 16 KiB total argv bytes per command. Only `mode: local_process` is accepted.

A named principal's `token_file` points to a private verifier JSON file such as `{"version":1,"principals":[{"id":"alice","token_sha256":"<64 lowercase hex SHA-256 digest>"}]}`. The `id` must match the configured principal ID. Generate tokens with a cryptographically secure secret manager and store only their lowercase SHA-256 digests in this file; never put raw tokens in JSON, arguments, task text, or logs. Token files must be owned by the effective service user, regular, non-symlink files, owner-readable, and inaccessible to group/others. All named-token verification data is loaded at startup, and rotation/enablement changes require restart. Keep at least one separately held named operator credential enabled when configuring named principals. Do not disable the only operator or assume the shared legacy key is disabled by named-principal configuration.
An optional `display_name` on a named principal is the name shown for it as a request owner. It must already be trimmed, have 1 to 80 characters, and contain no control characters; surrounding whitespace is rejected rather than removed, and an empty string is rejected, so omit the field to use the principal ID. Changing a display name takes effect at the next startup, as other principal settings do.

`parallel_subtasks` is optional and disabled when omitted or when `enabled` is false. Set `enabled: true` to use Factory's existing planner-driven parallel implementation during the implementation stage of one REST job; it validates declared file scope and dependency waves, isolates workers, integrates successful changes, and rolls back integration on workflow failure. `max_concurrency` is optional (default 4) and, when specified, must be an integer from 1 through 8. It limits simultaneous subtasks within each job. This is separate from `limits.workers`, which limits simultaneous REST jobs; total subtask activity can therefore scale with both settings. Parallel execution is attempted only where the existing workflow considers the checkout eligible; otherwise the existing serial implementation path is used. Planner and agent output remain untrusted, and parallel workflow guards do not make local processes or containers a security sandbox. Only enable this for trusted repositories and harnesses.

Web research (Worker setting): the all-in-one `factory server` accepts the same optional top-level `web_research` block as the [standalone Worker](rest-worker.md#standalone-worker-configuration), for its own workers. It is off when absent or when `enabled` is `false`, it is validated with the same strict rules, and a bad value stops the server from starting. The setting has no effect until the all-in-one server runs notebook jobs. Only standalone Workers that report a Projects folder can offer web research.

The loader rejects unknown/duplicate JSON fields and trailing JSON. Use `factory server doctor --config /absolute/path/to/server.json` for a local-only, read-only preflight of server config, credential-file permissions, SQLite path metadata, configured Git checkout roots, and harness executable availability. It does not test provider reachability or PostgreSQL connectivity, open/create SQLite, start a listener, or run the harness. Its diagnostics name fields/categories only and omit configured paths and values. Start the service with `factory server --config /absolute/path/to/server.json`; no other argument ordering or config source is accepted. Resource limits are positive and bounded: request body 2 MiB, task 256 KiB, queue 1024, workers 64, retained records 1,000, events per job 200, logical registry budget 256 MiB, job timeout 24 hours, and captured output 16 MiB maximum. Defaults are 512 KiB body, 256 KiB task, queue 32, two workers, 1,000 records, 200 events, 256 MiB registry budget, 30 minutes, and 1 MiB output. Task limits count UTF-8 bytes.

The registry budget is a deterministic retained-state estimate, not a Go heap/RSS ceiling. Each record charges 256 fixed bytes plus normalized task, repository alias, and idempotency-key bytes; each event charges 64 fixed bytes plus event type and message bytes. Replays add no bytes. The memory backend applies that aggregate budget and may evict oldest terminal records or truncate old events under pressure. SQLite rejects admissions when its configured retained-record cap is reached, and PostgreSQL enforces its configured retained-record and shared queue capacities; durable stores do not evict terminal jobs or their idempotency keys. Per-job event history is bounded. Database/WAL/disk usage is governed by filesystem or database capacity and operator maintenance. Admission fails with `registry_full` when bounded memory capacity cannot be reclaimed, or with a generic storage error if durable persistence fails.

The server captures no more than the configured combined stdout/stderr limit per job across workflow and verification subprocesses, continues draining child output after the cap, and does not expose raw transcripts over the HTTP API. The `memory` registry, jobs, history, and idempotency data do not survive process restart; SQLite and PostgreSQL retain these records and classify startup work for recovery. Set `persistence.backend` to `postgres` and provide `persistence.dsn` to opt into PostgreSQL; configured PostgreSQL fails closed if unreachable. PostgreSQL may be shared by an API control plane and separate workers; SQLite remains single-server storage. See [PostgreSQL Store](postgres-store.md) and [REST worker process](rest-worker.md). New durable databases use principal-scoped idempotency keys and record `submitted_by`. Idempotency key reuse across different named principals is independent; within one principal, exact retry replays and different payloads conflict. Issue-provenance tuple uniqueness remains global across principals: a tuple reserved by another principal/job returns a generic sanitized conflict and does not disclose who owns it or which job was reserved. The schema migration backfills every existing job and associated idempotency key to the reserved `legacy-shared` principal, because the former single shared credential cannot identify individual historical callers. This attribution is a migration identity, not evidence of the actual human submitter. Upgrade the server binary and config schema together: normal `factory server` configuration requires a `principals` array containing at least one enabled named operator, so the legacy key alone is no longer sufficient for startup. Worker mode does not load caller credentials; `api_key_file` and `principals` may be omitted from its config. Keep `api_key_file` provisioned for compatibility and emergency operator access. Queued jobs are candidates for resumption; running jobs require operator reconciliation and are never automatically replayed.

`persistence.backend` defaults to `memory`, which is volatile and loses jobs, history, and idempotency records on restart. Set `backend` to `sqlite` and provide an absolute `path` for single-server durable storage, or set it to `postgres` and provide a PostgreSQL URL in `dsn` for durable storage that can be shared across processes. SQLite's parent directory must already exist and be private (no group/other permissions); new database files are created with owner-only access. SQLite/PostgreSQL schema upgrades run before the listener starts. Configured durable-store failures are fatal—there is no fallback to memory. SQLite must not be shared across hosts or network filesystems. The CLI backup and portable recovery-bundle commands remain SQLite-only; use PostgreSQL-native backup/restore procedures for PostgreSQL. See [PostgreSQL Store](postgres-store.md) and the [REST server operations guide](rest-server-operations.md). No down migration is provided because downgrading would risk destroying job data.

`provider` is optional. When configured, `backend` must be `github`, `token_file` must point to an absolute private regular file, `base_branch` selects the PR target, and `repositories` maps every configured alias to its exact GitHub `owner/repository`. Startup checks the GitHub token and provider API; readiness continues probing the selected store. The provider pushes only to the matching configured GitHub remote and creates or updates one PR per job-specific branch. Once a PR create or update request is dispatched, any failed or unverifiable response—including transport loss, interruption, non-2xx status, malformed data, or identity mismatch—fails with an uncertain outcome. The immediate publisher does not look up the PR after that write and does not retry it. The job fails and its workspace is retained; it does not report success. Memory mode stores provider outcomes only for the life of the process, so use SQLite or PostgreSQL when restart durability is required. Never use credentials in repository remote URLs.

With SQLite or PostgreSQL selected, queued jobs are eligible for resumption and running jobs require operator investigation; the server does not replay possibly ambiguous provider operations automatically. Confirmed PR identity and URL are returned by authenticated `GET /v1/jobs/{id}` and retained in job history. Separately, for an eligible failed or interrupted job with a persisted provider attempt and retained workspace, the explicit authenticated `POST /v1/jobs/{id}/reconcile` action performs a read-only lookup when the API runtime has the required executor. An exact match is stored as a separate provider observation with an audit event, but no provider outcome or success status is written because the earlier provider write may still complete. The route returns a conflict and the job remains failed or running. Repeating an identical observation does not add another audit event; conflicting observations are rejected. No harness or provider write is replayed. In a workers-disabled control plane backed by separate workers, this endpoint cannot perform the lookup because worker processes do not expose that callback. Repeating the original idempotency key after restart returns the original job rather than creating a second one. Provider failure, an unconfirmed provider write, workflow failure, and cancellation do not produce a successful job result.

Key files must be regular, non-symlink files owned by the effective user, owner-readable, and inaccessible to group/others. The shared key and provider token are read at startup; rotation requires restart. Raw secrets are redacted in formatting and are not passed to the workflow harness.
