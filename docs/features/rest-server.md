# REST job server (current behavior)

`factory server --config <absolute-path>` starts Factory's authenticated REST job service. It accepts bounded requests for operator-configured repositories, persists jobs using memory (default), SQLite, or PostgreSQL, executes the configured workflow, and exposes job status/history. Use the [strict configuration guide](rest-server-config.md) for the schema and [operations guide](rest-server-operations.md) for API behavior, persistence, recovery, capacity, and backup.

## Current execution topology

The all-in-one server starts local workers by default. Factory also supports two standalone modes: `factory worker --config <absolute-path>` connects directly to PostgreSQL, while `factory worker remote --config <absolute-path>` uses the separately enabled shared-secret HTTP Worker API and has no database connection. The remote HTTP API is a shipped Worker pull protocol, not a fleet coordinator or a claim that every part of the target Controller/Worker product is complete. The legacy direct-PostgreSQL mode remains supported. See [REST worker process](rest-worker.md), [server configuration](rest-server-config.md), and the [target Factory Worker MVP](../roadmap/factory-unit-mvp.md).

The [local Compose stack](compose-local-control-plane.md) starts PostgreSQL, Controller, one remote Pi Worker, and the HTTPS UI. The Worker uses the Controller HTTP API, not a database connection. Local startup and configuration checks do not establish full beta acceptance.

## Job outcome and recovery

Jobs use idempotent admission and bounded status/history. Cancellation is cooperative. With SQLite or PostgreSQL, queued jobs may resume after restart; interrupted running jobs are retained for investigation and are not automatically replayed. Memory state is lost on restart. When a GitHub provider is configured, the current service requires a confirmed PR create/update for success. This differs from the target product decision, where a successful configured harness result is sufficient and publication is optional.

## Optional current capabilities

The server also supports persistent recurring schedules, direct-request Threads, an in-product owner notification inbox, a read-only weekly digest at `GET /v1/digest` that groups the caller's visible Threads by week, and an optional operator dashboard. Current schedules use five-field cron in a [time zone](rest-server-operations.md#when-a-schedule-runs) and revision-guarded mutations; see the [configuration guide](rest-server-config.md) for current limits and [operations guide](rest-server-operations.md) for audit, access, and run-inspection behavior. Schedule firings and explicit run-now requests create standalone Jobs, outside Threads, or a ticket for a teammate when the schedule names one; see [who does the repeating work](rest-server-operations.md#who-does-the-repeating-work). The dashboard is operator-focused and is not yet the target user-facing Thread/Job workbench. Optional GitHub issue poller and webhook adapters admit work into the same lifecycle; they are deferred from the target MVP. See [implemented features](README.md) and the individual integration guides.

## Trust boundary

The server executes configured harnesses and repository content with the service account's local authority. A process or container is not a security sandbox. Operators control repository roots, credentials, network access, and resource bounds. API requests cannot select arbitrary executables, shell commands, or filesystem paths. Factory does not release or deploy, and merges a pull request only when a person approves the request (`POST /v1/threads/{id}/merge`, the dashboard's **Approve**).

## Source and API reference

The current API is specified in the [OpenAPI specification](../openapi/rest-api-v1.json). Compatible API changes update the spec and info.version; incompatible API changes publish a new versioned document. For source navigation and process-level behavior, see the [operations guide](rest-server-operations.md). Current implementation must not be confused with the target architecture in the [roadmap](../roadmap/roadmap.md).
