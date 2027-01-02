# Web accounts

Keep a private backup of `web-passwords.json` and the separate model key before upgrading or enabling [team sign-in](../guides/team-sign-in.md). Never commit them.

## First account

| Setting | Rule |
| --- | --- |
| `web_ui.setup_directory` | Stores accounts, [invites](../features/people.md) and sign-in policy. No public password reset |
| `FACTORY_SIGN_IN` | Server and [two-file install](../features/docker-compose.md): `required`. [Checkout stack](../features/compose-local-control-plane.md): `off` requests automatic operator access through the local proxy. Only trust this on a private machine |
| Local access | Requires the known proxy, localhost and loopback `FACTORY_UI_BIND`. A shared `FACTORY_UI_HOSTNAME` or Docker Desktop detection blocks automatic access. Same-origin and CSRF checks still apply |
| `required` locally | First local caller through that proxy can claim `/ui/setup` without a token. Includes other local users, programs and potentially containers on Docker Desktop. Protect legacy `setup-token` files: they allow remote setup |
| Shared server | Set `FACTORY_ADMIN_USERNAME` with `FACTORY_ADMIN_PASSWORD_FILE` (absolute; mount a Secret on Kubernetes). For local use only, plaintext `FACTORY_ADMIN_PASSWORD` instead, never both. Public mode (`FACTORY_PUBLIC=1`) requires the file. Only creates, never replaces |

## Account limits

| Field | Rule |
| --- | --- |
| Accounts | 100 including admin and removed users; 1 MiB file. Oversized updates fail without saving |
| Username | Unique, 1–64 ASCII letters, digits, underscores or hyphens; start alphanumeric |
| Password | 16–1,024 UTF-8 bytes |
| Email | Optional, unique ignoring case, ≤254 bytes. One `@`, nonempty sides and domain parts, no whitespace or controls |
| Display name | 1–80 characters after trimming, no controls. On joining default to invite name then username. Admin display falls back to configured name then Admin |
| `409 name_taken` | On rename or joining: clashes with another display name, username (including removed), configured person, agent, Factory or Admin (except admin). Ignores case, repeated spaces, invisible characters and Unicode compatibility differences. Pending invites reserve nothing |
| Team name | Optional, 1–60 trimmed characters, no controls; clear with empty text |

## Strict password file

In a private directory, create a new verifier for enabled configured principals. Only the designated operator gets operator access.

```sh
python3 scripts/web-passwords.py /private/factory/web-passwords.json --account owner=local-owner --account operator=local-operator
```

Enter each password twice at the prompts. Set `web_ui.password_file` to the new absolute path instead of a setup directory and restart. No member management, invites, providers or two-step sign-in.

| File | Requirements |
| --- | --- |
| Verifier | Owner-only regular file (`0600` or `0400`), no symlinks except to protected root-owned files such as Kubernetes Secrets (no group or other writes) |
| Version 1 | `accounts` with `username`, `principal_id`, hex `salt` (16 bytes), hex `password_hash` (PBKDF2-HMAC-SHA256, 600,000 iterations, 32 bytes). Rejects duplicate or unknown fields |
| Setup directory | Account changes replace the private file atomically; version 1 upgrades to 2 for members. Restart after offline edits |
| Rename | Needs permission to replace the unchanged file, even for admin on version 1. On read-only mounts use the principal's configured `display_name` |

## Downgrade

Older versions reject unfamiliar fields. Restore a compatible private backup; account resets, removals and revocations since the backup will not be in it. [End sessions](../features/sign-in.md#end-all-sign-ins) and reapply those changes before reopening access.

| Before reverting past support for | Action |
| --- | --- |
| Member invites | Turn off, stop Factory and remove `invited_by` from accounts |
| Team name or v1 `display_name` | Clear team name before stopping; remove unsupported display fields offline |
| `email`, `session_revision`, `totp`, `identities`, `no_password`, OIDC policy or version 2 | Check backup compatibility first. Do not discard login protections by deleting fields |

## Sign-in limits

| Per Controller | Limit |
| --- | --- |
| All password checks, including invite acceptance; token login | 30/minute, 2 concurrent. Token login has only this guard |
| IPv4 address or IPv6 /64 | 5 failures, separate counter for invalid invites |
| Shared address | Only the proxy named in `FACTORY_WEB_FRONT_HOST` may state the client address. Behind any other proxy, load balancer or Docker Desktop everyone counts as one client, and **5 failures by one person lock out all** |
| Username (email shares it) | 20 failures across clients |
| Lockout | `429 Retry-After`: 1 minute, doubles to 15. Counts expire 15 minutes after last failure. Successful login clears counts; password change does not |
| Known browser | Signed Secure HttpOnly Strict cookie for most recent username, 90 days. Skips only username lockout. Distributed failures can still exclude new browsers indefinitely |
| Restart | Clears known-device trust and counters (10,000 tracked keys; expired then oldest evicted) |
| Second step | 1,000 pending tickets. Wrong codes (`401` at login) and wrong current passwords (`403`) count, except fresh enrollment code mistakes. First step alone never clears counts |
| Provider | 20 starts per client per 15 minutes. 1,000 pending flows, 900 plain sign-ins; oldest plain flows may expire early. Only matched callbacks count failures against client, not username |

- Check [proxy addresses](web-proxy.md) and add edge limits. Failures log client and keyed account digests rather than credentials. Keep request bodies private: invite fragments go in POST bodies, not access URLs. Only hashes of invite tokens, recovery codes and session tokens persist.
- Keep each browser on one Controller for login and enrollment. The model key seals each authenticator secret against its username (AES-256-GCM); protect it separately.
