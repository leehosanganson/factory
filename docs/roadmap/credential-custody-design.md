# GitHub App delegated credential custody design

Status: planned. Last checked: 2 January 2027.

Proposal for delegated per-user GitHub App OAuth grants. Distinct from the existing [GitHub web connection](../reference/project-connections.md#github) and [GitHub App publisher](../development/github-app-live-test.md).

## Identity and authorization rules

- API bearer auth resolves to one Factory principal; clients may never supply a GitHub username, account ID, installation ID, or principal ID to choose an acting grant.
- Max one active GitHub App user grant per principal; OAuth initiation requires that principal's API bearer token. Public callback binds a grant solely via a server-side, short-lived, atomic single-use state record.
- Check both sides of the authorization intersection before admission and before writes: user-side repo access (`GET /user/installations/{installation_id}/repositories`, Metadata: read) and App-installation access (`GET /installation/repositories`, installation token). Never rely on cached authorization or one side alone. Verify source issue access via the user token.
- Never put bearer tokens, OAuth codes, access/refresh tokens, or encryption keys in WorkRequests, queue rows, prompts, logs, worktrees, PRs, or API responses. Store only a principal/grant reference; Workers use a short-lived provider-scoped handle without serializing raw tokens.

## Grant record, envelope, and key rotation

Persist only: Factory principal ID (record ID + AAD), verified GitHub numeric user ID and login, optional installation/repo metadata with freshness timestamp, encrypted access/refresh tokens with expirations, record version/update time, non-secret key ID, and envelope version.

| Control | Requirement |
| --- | --- |
| Master key | Operator-provisioned **random** 32-byte AES-256 key (never JSON config, CLI flags, process args, or a fallback key beside data). A secret mount or manager is preferred; the delivery interface is open. Open a key file with regular-file, non-symlink, owner/mode, exact-32-byte, and `O_NONBLOCK` checks; fail closed if missing/unsafe. |
| Encryption | Stdlib `crypto/aes` + `crypto/cipher` AES-GCM with fresh `crypto/rand` nonce per write. AAD binds envelope version, record type, and principal ID against cross-principal transplant. Reject bad versions, unknown key IDs, bad nonces, tag failures, or bad schema with zero partial decode; write atomically under single-host lock. Minimize plaintext lifetime; do not claim Go memory zeroization. |
| Key rotation | One active key ID + bounded prior decrypt-only keys. Add new active key -> idempotently decrypt/re-encrypt all grants atomically -> verify all readable under new key -> remove old key. Recovery checks use active and prior keys; unreadable != absent. |
| Key loss / corruption | Fail closed with no plaintext fallback or auto-delete; log sanitized principal/record ID only. Lost final decryption key requires fresh OAuth reauthorization. |

## OAuth web-flow lifecycle and refresh

Applies to GitHub's [GitHub App user access token web flow](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app) (`https://github.com/login/oauth/authorize`), not OAuth Apps. Register exact [callback URL](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/about-the-user-authorization-callback-url) matching with wildcard disabled.

1. Authenticated principal requests initiation; server generates 256-bit random `state`, persists only its digest with principal ID, explicit callback URI/config version, 10-minute TTL (Factory policy), and unused status (never embed principal ID in external `state`).
2. Return `302 Found` with `client_id`, explicit registered `redirect_uri`, `Cache-Control: no-store`, strict referrer policy; never build callback URLs from untrusted Host/forwarding headers.
3. On public callback, atomically consume valid unexpired `state` before code exchange (single-use; concurrent/replayed callbacks fail; post-consumption failure requires fresh flow). Redact `code` and `state` in proxy and app logs.
4. Exchange code server-side (`client_id`, `client_secret`, `code`, registered `redirect_uri`), verify GitHub user identity and permissions, encrypt/persist grant atomically, and return a minimal status page (never tokens).
5. Pre-persistence failures create no grant and preserve existing grants. Lost response after persistence = linked (no re-exchange). Uncertain persistence: inspect first—valid record = linked; confirmed absence in healthy store = fresh flow; unreadable/corrupt/key-inaccessible = fail closed for operator reconciliation.

V1 rejects callback linking if an active grant exists (conflict; no auto-replace, no public API unlink route). Operator revoke marks unavailable, pauses/reconciles active work, then removes ciphertext.

**Refresh & revocation:** respect returned expiries (never hard-code) and refresh before use within a bounded clock skew; serialize refresh per principal because [GitHub refresh tokens rotate](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/refreshing-user-access-tokens) and immediately invalidate old tokens. Persist rotated tokens atomically before use; lost response marks unavailable unless safely reconciled (no blind retry). Verify the returned GitHub user ID **before** replacing the grant. A mismatch is a security failure: disable the grant, keep the old record for diagnosis, and require fresh authorization. Expired, revoked, reduced-permission, or unknown status blocks admission and pauses work—**never fall back to the App's installation credential**.

## Open implementation gates

1. **Permissions & HTTPS Git transport:** GitHub docs confirm App user tokens for REST issues (`Issues: read`), refs (`Contents: write`), and PRs (`Pull requests: read/write`), but do **not** document user-token HTTPS Git clone/push (only installation tokens for clone). Verify empirically.
2. **Cross-installation requests:** test source issue + target repo across distinct installations; fail closed unless both user and installation have access.
3. **Callback & PKCE:** verify exact callback (wildcard off), decide PKCE (`S256`) and verifier-to-state binding, and test web-flow denial/error callbacks (do not infer from Device Flow `access_denied` or OAuth Apps). `response_type` and code expiry remain unknowns.
4. **Container secret ownership:** non-root secret-file UID/GID/mode rules and rotation rollback.
5. **Refresh concurrency & loss reconciliation** for one-time rotating refresh tokens.
6. **Allowed cross-repo issue-to-code combinations.**
7. **In-flight work disposition** on unlink, user access loss, app uninstall, permission reduction, or key loss.
