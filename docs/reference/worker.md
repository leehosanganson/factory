# Workers

[Add a computer](../guides/add-a-computer.md) or [compare installations](../../workers/README.md). Workers execute trusted programs and repository content with local privileges unless confined. Use dedicated accounts and network controls.

| Mode | Connection |
| --- | --- |
| `factory server` | Built-in workers on by default |
| `factory worker remote` | [HTTP protocol](worker-protocol.md), no database credentials. Used by Compose. Requires PostgreSQL Controller with [Worker API enabled](worker-keys.md) |
| [`factory worker`](postgres-worker.md) | Legacy direct PostgreSQL connection; separate config and claims |

Enabling HTTP does not disable other workers. No fleet coordinator. Durable queued jobs can resume after restart; investigate interrupted runs and uncertain writes before retrying. Lease loss does not prove processes stopped.

## Standalone HTTP Worker

```sh
factory worker remote --config /etc/factory/remote-worker.json
```

Expect polling and agent reports in Compute. See [JSON and storage](worker-config.md), [adapters](agent-adapters.md), [managed agents](managed-agents.md), [results](agent-results.md), [checks](project-checks.md), [publication](publishing.md) and [Nix](../guides/nix-worker.md).

| Isolation | Access |
| --- | --- |
| [Docker](docker-sandbox.md) | Required for restricted projects. Controller trusts `sandboxed: true`, not independently verified |
| [Host sandbox](host-sandbox.md) or native process | Open projects only, as for built-in and legacy workers |

The Controller rechecks access to ticket projects at assignment. Lost access fails the run (`access`); waiting for a capable Worker does not block other jobs.

## Model use

| Optional `usage` | Native ticket runs: Claude Code, Pi and Codex |
| --- | --- |
| `model` | ASCII alphanumeric first, up to 128 including `._:/-`; drops known secrets |
| `input`, `cached`, `output` | Integers 0–1,000,000,000. Input excludes hits; cached counts reads only. Codex needs a valid subtraction |
| Missing | Unknown, not zero. An unreported attempt invalidates totals. Pipeline executor collects none |

Upgrade Worker **before or with** sandbox helper: old Workers reject new result fields. Older Controllers can receive results without usage.

## Runs without publication

[No-publish contract](../../workers/CONTRACT.md#what-a-worker-must-do): older Workers skip these jobs. Local edits and independently available credentials remain possible.

| Connected project checkout | Constraint |
| --- | --- |
| [Attempt checkout](../openapi/rest-api-v1.json) | Authenticated, live uncanceled owner, `Factory-Attempt` identity, `Factory-Repository` owner/name, `Factory-Git-Read` refs or pack |
| Controller | Only GitHub git-upload-pack; rejects publication |
| Worker | Up to `limits.job_timeout`; closes temporary endpoint before execution. Read failure stops job |
