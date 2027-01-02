# Direct PostgreSQL Worker

The older way to run a Worker in its own process: it takes jobs straight from PostgreSQL. **It needs the database password**, which gives access to all data of the server. Prefer the [HTTP Worker](worker.md). Both processes use the [server configuration](../features/rest-server-config.md), each with its own file.

```sh
factory server --config /etc/factory/control-plane.json
factory worker --config /etc/factory/worker.json
```

| Setting | Requirement |
| --- | --- |
| `persistence.backend` | `postgres` only, same database via `persistence.dsn` or `dsn_file` |
| `limits.workers` | Same on **every** process including API. Shared cap; mismatches make capacity depend on claimant |
| API `workers_enabled: false` | Disables local execution. No workspace/provider callback for job reconciliation: inspect provider manually and retain artifacts |
| Worker | Trusted roots, harness argv, limits, optional verification and provider. Configured publication required for successful workflow. Does not load `api_key_file` or `principals` |
| `worker_id` | Optional label (defaults from PID), not authentication |
| `worker_controller` | Worker only. HTTPS `base_url` and absolute `client_cert_file`, `client_key_file` and `server_ca_file`. [Client key permissions](worker-keys.md). Manage issuance, revocation and rotation externally |

## Session

| Event | Effect |
| --- | --- |
| Before claims | Fresh boot ID, mutual TLS registration on separate listener. Advisory session only; bearer in memory |
| Renewal | 15-minute capability, renewal window second half. Heartbeat every 5 minutes, 10-second timeout |
| Registration or heartbeat failure | No new claims. Active work drains without deadline after heartbeat failure |
| Graceful shutdown | Stops claims; heartbeat continues through shutdown call only, not necessarily to process exit |

The end of a Worker does not end its session. If an old session blocks a new start, make sure that no program of that Worker still runs, and then retire the session. An interrupted job does not start again by itself.
