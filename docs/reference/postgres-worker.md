# Direct PostgreSQL Worker

Use separate [server configurations](../features/rest-server-config.md). This legacy process runs no HTTP listener and uses PostgreSQL for claims and lifecycle, not the [HTTP Worker API](worker-protocol.md).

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

Shutdown and expiry do not retire sessions. Check for surviving processes before authenticated retirement of a stale session blocking registration. No automatic replay, workspace cleanup guarantee or checkpoint recovery. [Operational limits](worker.md).
