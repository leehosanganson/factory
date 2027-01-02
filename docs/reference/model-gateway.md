# Model gateway

Run outside the Worker. The gateway holds upstream credentials for [Docker sandboxes](docker-sandbox.md), except in [tunnel mode](#tunnel).

```sh
factory gateway --config /etc/factory/gateway.json
```

## The gateway service

| Strict JSON | Constraint |
| --- | --- |
| `listen` | Sandbox traffic, e.g. `:8080` |
| `admin_listen` | One literal IP and port on separate control network, never wildcard, hostname or attempt address. Give gateway a fixed IP shared with Worker; **never expose admin to sandboxes** |
| `admin_secret_file` | Absolute private [secret file](worker-keys.md#controller-configuration-and-transport), random 32–4096 bytes, no newline. Never embed secrets in JSON |
| `upstreams` | At least one of anthropic, openai, google. Optional `key_file` with same protections. Optional `base_url` defaults to official HTTPS API; path prefix allowed, HTTP only loopback |
| `default_max_requests`, `default_max_bytes` | 2000 and 256 MiB. Nonnegative; zero selects default |

Expect provider list on authenticated health check. Both admin client and upstream transport ignore proxy environment settings.

| Admin API | Response |
| --- | --- |
| `Authorization: Bearer <secret>` required | 401 on failure. 20 failures in one minute block **all** for one minute (429, Retry-After). No-store responses |
| GET /v1/health | Status and providers |
| POST /v1/grants | `job_id`, `generation`, `providers`, `ttl_seconds` (1–86400); optional `max_requests`, `max_bytes`, `keys` or `tunnel`. Returns token and expiry |
| POST /v1/grants/revoke | Supply `token`. Remaining requests and bytes after ≤2s settling. Unsettled reservations count as spent. Unknown, already revoked or old gateway: 204 |
| Bodies | One known-field JSON object ≤64 KiB; 400 invalid, 413 oversized |

## Tokens

- One random bearer per grant, stored by ID and secret hash. In-memory only. Expiry, revoke or restart cancels active requests and loses grant keys. Worker allows 10s to revoke; failed revocation leaves access until expiry.
- Route grants need a key per allowed provider. Per-grant overrides static; reject extra keys. Limits count requests and request body bytes, **not model tokens**. Admission spends a request. Declared length reserved before forwarding; unknown length can stream until cut off, unused reservation returned.

## Requests

Only GET and POST. Supply token in SDK key header. Gateway fixes upstream host and path, strips credentials, cookies, forwarding, OpenAI organization/project and hop headers, sets upstream key. Query forwarded except Google retains only `alt`. Never put secrets in queries.

| Prefix | Upstream header | Allowed upstream paths |
| --- | --- | --- |
| /anthropic | X-Api-Key | /v1/messages, /v1/messages/count_tokens, /v1/models |
| /openai | Authorization: Bearer | /v1/responses, /v1/chat/completions, /v1/models |
| /google | X-Goog-Api-Key | /v1beta/models/<model>:streamGenerateContent, :generateContent, :countTokens. Model matches `[a-z0-9][a-z0-9._-]{0,127}` |

| Limit or error | Result |
| --- | --- |
| Client headers | 64 KiB, 10s |
| Request | 32 MiB, 15 minutes including streamed response |
| Upstream | Connect and TLS 10s each, response headers 10 minutes |
| Invalid, revoked, expired or wrong provider | 401 |
| Budget, body, path, method, protocol upgrade | 429, 413, 404, 405, 400 respectively |
| Upstream response | Streamed, no Set-Cookie. 401/403 bodies replaced. Logs include allowlisted path, attempt, status, sizes and time, not keys or token |

## Tunnel

| `tunnel: true` | [Operator login](../guides/sandbox-login.md) only |
| --- | --- |
| Authentication | CONNECT, Proxy-Authorization Basic with token as password. No route access or grant keys. Route tokens cannot tunnel |
| Targets | api.anthropic.com, api.openai.com, generativelanguage.googleapis.com according to grant, port 443 only. No OAuth refresh, sign-in hosts, IP literals or non-public resolutions. Dial verified address |
| Budget | Connections and bytes **both ways**. End-to-end TLS, no header injection. Logs target and counts, not headers. Exhaustion, expiry or revoke closes tunnel |
