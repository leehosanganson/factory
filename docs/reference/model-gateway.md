# Model gateway

The only way from a [Docker sandbox](docker-sandbox.md) to a model provider. It keeps the provider keys, and the sandbox gets a token for one attempt.

| It limits | It does not limit |
| --- | --- |
| Providers, hosts, paths, methods, requests and bytes of each attempt | **Model tokens, cost, or what an agent sends to the provider.** Set a spending limit at the provider |
| The life of a token: until the attempt ends, at most 24 hours | Misuse before that: whoever has the token and reaches the gateway can use it up to its budget |

Run it beside the Worker, as its own container or process:

```sh
factory gateway --config /etc/factory/gateway.json
```

## The gateway service

```json
{
  "listen": ":8080",
  "admin_listen": "172.28.0.2:8090",
  "admin_secret_file": "/run/secrets/gateway-admin",
  "upstreams": {"anthropic": {"key_file": "/run/secrets/anthropic"}, "openai": {}}
}
```

| Setting | Constraint |
| --- | --- |
| `listen` | Sandbox traffic, e.g. `:8080` |
| `admin_listen` | One IP address and port, no host name or wildcard, on a network that only the Worker shares. **Never on an attempt network**: the admin API gives out tokens. Give the gateway a fixed address there |
| `admin_secret_file` | Absolute private [secret file](worker-keys.md#controller-configuration-and-transport), random, 32–4096 bytes, no newline |
| `upstreams` | At least one of `anthropic`, `openai`, `google`. `key_file`: a static key, needed when Factory sends no saved key. Same file rules as the admin secret. `base_url`: default the official API; a path is allowed, HTTP only on loopback |
| `default_max_requests`, `default_max_bytes` | Budget of an attempt: 2000 requests and 256 MiB. 0 means the default |

Unknown settings stop the start. The gateway and the Worker ignore `HTTP_PROXY` and `HTTPS_PROXY` here.

| Admin API | Rule |
| --- | --- |
| `Authorization: Bearer <secret>` | 401 when wrong. 20 wrong tries in a minute block **every** caller for a minute (429 with `Retry-After`), also the Worker |
| `GET /v1/health` | Status and the list of providers |
| `POST /v1/grants` | `job_id`, `generation`, `providers`, `ttl_seconds` (1–86400); optional `max_requests`, `max_bytes`, `keys` or `tunnel`. Returns token and expiry |
| `POST /v1/grants/revoke` | Takes `token`. Returns what is left of the budget, after at most 2 seconds for running requests. 204 for an unknown or already ended token |
| Request body | JSON of at most 64 KiB without unknown fields: 400 invalid, 413 too large |

## Tokens

- Grants live in memory, the token only as a hash. The end of a grant, or a restart of the gateway, ends its running requests and forgets its keys.
- The Worker revokes the token after each attempt and tries for 10 seconds. **If that fails, the token works until it expires**, one minute after the run timeout.
- Each allowed provider needs a key: the one in the grant, otherwise the static one.
- The budget counts requests and the bytes of request bodies. An accepted request counts even when the provider refuses it. A body without a stated length is cut off at the end of the budget.

## Requests

The sandbox sends its token where the SDK puts the API key. The gateway replaces it with the provider key, and removes other credentials, cookies, forwarding headers and the OpenAI organization and project. Queries pass through, for Google only `alt`.

| Prefix | Upstream header | Allowed upstream paths |
| --- | --- | --- |
| `/anthropic` | `X-Api-Key` | `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models` |
| `/openai` | `Authorization: Bearer` | `/v1/responses`, `/v1/chat/completions`, `/v1/models` |
| `/google` | `X-Goog-Api-Key` | `/v1beta/models/<model>` with `:streamGenerateContent`, `:generateContent` or `:countTokens` |

| Limit or error | Result |
| --- | --- |
| Client headers | 64 KiB, 10s |
| Request | 32 MiB, 15 minutes including streamed response |
| Upstream | Connect and TLS 10s each, response headers 10 minutes |
| 401 | Token invalid, ended, expired or for another provider |
| 429 | Budget used up, or the provider's own limit |
| 413, 404, 405, 400 | Body too large, path not allowed, method not GET or POST, protocol upgrade |
| 502, 504 | Provider not reachable, or too slow |
| 401 or 403 from the provider | Passed on without its text. Check the key |

The log holds path, attempt, status, sizes and time, no key or token.

## Tunnel

Used only for an [operator login](../guides/sandbox-login.md). **The login is then inside the sandbox, and the gateway cannot see what the encrypted connection carries.**

| Rule | Detail |
| --- | --- |
| Sign-in | `CONNECT` with the token as the Basic proxy password. A tunnel token cannot use the routes above, and a route token cannot tunnel |
| Targets | Port 443 of `api.anthropic.com`, `api.openai.com` or `generativelanguage.googleapis.com`, as the grant allows. No sign-in or token refresh hosts, no IP addresses, no name that leads to a private address |
| Budget | Connections, and bytes in both directions. The end of the budget or the grant closes the tunnel |
| Errors | 407 token refused, 403 host or address refused, 429 budget used up, 502 not reachable. 15 seconds to connect |
