# Worker keys

Back up before upgrading. Upgrade **every Controller** sharing PostgreSQL before joining computers: older processes may accept impersonation by shared key. To downgrade restore the pre-upgrade database.

## Controller configuration and transport

```json
"remote_worker_api": {
  "enabled": true,
  "secret_file": "/run/secrets/factory-remote-worker"
}
```

| Setting | Constraint |
| --- | --- |
| `enabled` | Requires `persistence.backend: "postgres"`. When disabled omit both files |
| `secret_file` | Required absolute path. Match Worker `shared_secret_file`, 32–4096 bytes. `FACTORY_WORKER_API_TOKEN` overrides file loading; printable ASCII without spaces |
| Secret permissions | Regular file, effective user 0400/0600 without final symlink, or readable root-owned file not group/other writable. Keep private even if validation permits wider reads |
| `certificate_file` | Optional absolute path. First certificate must be the TLS endpoint leaf, not CA. Join verifies `--certificate sha256:…` before sending code and pins only this certificate via `server_certificate_file` |
| Worker `controller_base_url` | HTTPS origin behind trusted TLS termination; Controller API itself speaks HTTP. No redirects. Plain HTTP off loopback requires `allow_insecure_http: true` (default false); only on trusted private networks |
| Worker `client_cert_file` and `client_key_file` | Pair of absolute paths for mutual TLS. Private key: effective user only, regular, no symlink components, ≤1 MiB |

After leaf renewal uninstall and rejoin pinned Workers. For frequent rotation trust the CA instead. Never put secrets in URLs, jobs, logs or source control.

## A key for each computer

[Join instructions](../guides/add-a-computer.md) and [API](../openapi/rest-api-v1.json). The [contract](../../workers/CONTRACT.md#before-they-can-talk) covers shared key privileges. Neither human nor legacy session keys authenticate Worker calls.

| Operation | Rule |
| --- | --- |
| Admin code | Requires server repository `local`; joining computer creates its own. Code returned only at creation. Poll status waiting, used or expired |
| Wrong, expired or used codes | In 15 minutes: 10 block that address including valid attempts. At 200 globally, wrong attempts get throttled but valid codes still work elsewhere; only matching pending prefixes continue counting per address. 100 matching guesses invalidate a code |
| Storage | Hashes only. Rotating shared secret invalidates pending codes, not individual keys. PostgreSQL reserves used IDs including shared-key names; collisions get numbered suffixes |
| Individual key | Wrong ID: `403 wrong_computer`. No other computer's claims, unrelated ticket history or duplicate connected folders. Folder conflicts and online status are per Controller process |
| Admin removal | Revocation applies next request, including active work. Investigate as lost Worker |

## Manage the computers

| Admin action in Compute | Effect |
| --- | --- |
| Name or pause | Requires Controller settings file; persists under `compute` and follows former IDs. Empty name resets. Pause drains runs and holds new work including delivery |
| Forget | Only disconnected computer without a created agent. Reconnection starts new; not key revocation |
| Capacity | 100 connected reports, 100 named or paused records. Other history expires oldest first or at restart |

IDs and harness names are claims, not authentication.
