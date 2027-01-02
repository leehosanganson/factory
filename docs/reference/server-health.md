# Server health

How to see that a Factory server runs, whether it can take work, and what it holds.

## Health and readiness

| Route | Sign-in | Answer |
| --- | --- | --- |
| `GET /healthz` | None | 200 `{"status":"ok"}` while the process runs. |
| `GET /readyz` | None | 200 `{"status":"ready"}`, or 503 `not_ready`. |

Readiness checks the database, and the publishing provider when this server runs workers. SQLite must accept a write, so a long lock makes it not ready. One check runs at a time and takes at most 2 seconds. Other requests wait for its result.

While the server is not ready, all other API routes answer 503 `not_ready`, before they look at the token. Nothing was accepted then: send the request again later with the same `Idempotency-Key`. Use `/healthz` to decide about a restart and `/readyz` to decide about traffic.

When it stays not ready, read the server log and check the database and the provider. After start, the log has `REST server ready; persistence backend: <name>`.

## Server doctor

```sh
factory server doctor --config /etc/factory/server.json
```

Run it as the server's user. It changes nothing and starts nothing.

| It checks | It does not check |
| --- | --- |
| The JSON and its limits | Whether PostgreSQL answers |
| Secret files, without showing their content | Whether the provider answers or accepts the token |
| The folder of the SQLite database | The secret file of an `oidc` sign-in |
| Repositories, agent program and provider files, only with `workers_enabled` | Whether the agent is signed in to its model |

## Operations

`GET /v1/operations` needs an operator's token or a web session of an admin.

| Field | Meaning |
| --- | --- |
| `queued`, `running`, `succeeded`, `failed`, `canceled` | Jobs in each state. |
| `queue_capacity`, `queue_saturated` | A full queue refuses new jobs with 503 `queue_full`. |
| `recovery_needed` | Running jobs without a live worker: see [Interrupted work](../guides/interrupted-work.md). |
| `retained_records`, `record_limit` | Records kept. A limit of 0 means no limit, as with SQLite and PostgreSQL. |
| `worker_mapping_*` | Count, generation, result and time of the last [certificate reload](worker-listener.md#change-certificates-without-a-restart). |

The answer has no tasks, names, paths or secrets.

## Stop and connection limits

| Limit | Value |
| --- | --- |
| Time to stop after `SIGTERM` | 15 s |
| Read headers / whole request | 5 s / 30 s |
| Write a response, except streams | 30 s |
| Idle connection | 60 s |
| Request headers | 1 MiB |

Allow at least 20 seconds before you kill the process. A job that still runs then is [interrupted](../guides/interrupted-work.md).

## Trust

The server speaks HTTP without TLS and listens on loopback by default. Put it behind a proxy with TLS, and limit who can reach it, before you open it to a network. Agents run with the authority of their account: a container or worktree is not a sandbox.
