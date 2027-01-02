# Worker listener

The `worker_listener` block opens a second port where a Worker registers a session with a client certificate (mTLS). Only the older `factory worker --config`, which connects to PostgreSQL itself, uses it. For a new computer, use [Add a computer](../guides/add-a-computer.md) instead.

## Settings of the server

The listener needs SQLite or PostgreSQL.

| Setting | Rule |
| --- | --- |
| `listen_address` | Different from the API address. |
| `server_cert_file`, `server_key_file` | The listener's own certificate and key. TLS 1.2 or later. |
| `client_ca_file` | The authority that signs Worker certificates. |
| `max_client_cert_lifetime` | Longest accepted lifetime of a client certificate, such as `720h`. |
| `certificates` | List of `sha256`, `principal_id` and `enabled`, with at least one enabled. Needs a restart to change. |
| `mapping_file` | The same list in a file that can be reloaded. Set this or `certificates`, not both. |

Factory issues no certificates: use your own authority. The Worker's certificate must allow client authentication. Never send its private key to the authority, only a signing request.

The fingerprint is the SHA-256 of the issued certificate in DER form, as 64 lowercase hex digits, each used once:

```sh
openssl x509 -in worker.crt -outform DER | sha256sum
```

## Change certificates without a restart

```json
{"version": 1, "mappings": [{"sha256": "<fingerprint>", "principal_id": "worker-1"}]}
```

1. Add the new fingerprint for the same `principal_id`. Two can be active at once.
2. Send `SIGHUP` to the server. Only this file is read again.
3. Check `worker_mapping_reload_result` in [`GET /v1/operations`](server-health.md#operations): `accepted` or `rejected`. A rejected file leaves the old list active.
4. Move the Worker to the new certificate, remove the old fingerprint and send `SIGHUP` again.

**A removed fingerprint is revoked forever** and cannot be added again. This does not stop a Worker that is already running. The database records each change.

## Settings of the Worker

`factory worker --config <absolute path>` takes the [server configuration](server-config.md) with PostgreSQL. It may leave out `api_key_file` and `principals`. A server refuses `worker_controller`.

| `worker_controller` setting | Rule |
| --- | --- |
| `base_url` | HTTPS origin of the listener. |
| `client_cert_file`, `client_key_file` | The Worker's certificate and key. The key file is private to the Worker's user, at most 1 MiB, with no symbolic link anywhere in its path. |
| `server_ca_file` | The authority that signed the listener's certificate. |

## Sessions

| Request on the listener | Needs | Result |
| --- | --- | --- |
| `GET /healthz`, `GET /readyz` | Certificate | Health and readiness |
| `POST /v1/worker/session` | Certificate | 201 new, 200 repeated, 409 `session_conflict` |
| `GET` or `DELETE /v1/worker/session` | Certificate and session token | Read or end the session |
| `POST /v1/worker/session/heartbeat` | Certificate and session token | Renews the token |
| `DELETE /v1/worker/session/{id}` | Certificate and `boot_id` | Ends a left-over session |

A request body has at most 1,024 bytes. A session token lasts 15 minutes and the Worker renews it. The server keeps only its digest.

A Worker does not end its session when it stops. After a restart it gets 409 `session_conflict` until the old session is ended with the last request in the table. Before you end it, check that the old process has stopped: an old heartbeat does not prove that.
