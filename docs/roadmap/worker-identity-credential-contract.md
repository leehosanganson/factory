# Worker identity and credential contract

Status: partly built (legacy PostgreSQL Worker has mTLS session registration/advisory heartbeat; HTTP Workers support per-computer keys alongside a shared secret; mTLS-bound job claims and mutations are unbuilt). Last checked: 2 January 2027.

Target protocol binding job claims, heartbeats, and mutations to per-Worker mTLS certificates. Shipped Worker authentication (per-computer `fwk_` keys via join codes, shared secret, and legacy PostgreSQL mTLS session listener) is in [Workers](../reference/worker-keys.md).

## Target architecture

Use **mTLS from a trusted Worker supervisor to the Controller worker API**. The Controller authenticates the client cert, maps its public-key fingerprint to an operator-provisioned worker principal (never trusting request JSON, headers, DB rows, worker-chosen IDs, or unmapped subject/SAN strings), and binds `(principal, fresh random boot ID)` to one active session returning a short-lived capability. Every job mutation checks authenticated principal, active session, job ID, monotonic generation, and opaque per-attempt fencing token. The Controller is the sole writer of ownership state.

A **boot ID** is an incarnation label, never an authenticator or hardware attestation; copied credentials remain a compromise. mTLS proves possession of configured key material only—never a unique physical machine, uncompromised supervisor, safe harness, or stopped process. Factory makes no host-containment guarantee; operators own repo/harness threat risk.

## Principal, authorization, and credential lifecycle

| Control | Contract |
| --- | --- |
| Principal & role | Unique operator-managed `worker`-role principal per revocable slot (distinct from human submitters; display name is metadata). Submitter/operator tokens cannot claim jobs; Worker credentials cannot call operator/submitter routes, list arbitrary jobs, change config, or publish. They give no database or provider access and cannot choose a job generation or token. |
| Least data & privacy | Return only assigned work with minimum fields (never global queues or other jobs). Deny auth before returning payload/status/history/artifacts. Return generic auth errors only (zero enumeration). |
| Issuance & custody | Distinct client cert/key per principal from an operator CA with bounded lifetime and audit trail (no self-enrollment, no arbitrary CAs). Store keys in supervisor-only secret storage; never intentionally pass keys, TLS sockets, FDs, or capabilities into checkouts, images, payloads, args, harness env, logs, or shared mounts. |
| Rotation | Overlap-based (provision + verify replacement cert for same principal, then revoke old). Reject unknown/expired certs; atomic config reload or fail readiness preserving last known-good verifier. Never fall back to shared key, caller-asserted ID, or anonymous access. |
| Revocation & outage | Immediately blocks new sessions/claims and fails active sessions on the next authenticated request (including renewals/mutations), not at lease expiry. Marks active attempts `suspect` without rewriting history; blocks replacement/writes until [stop proof](worker-recovery-cancellation-contract.md) and [side-effect disposition](attempt-workspace-provider-write-contract.md). On compromise, isolate host and rotate secrets (revocation != process death). Fail closed on DB/control-plane outage. |
| Audit & redaction | Record issuance, successful and failed authentication, rotation, revocation, mapping changes, session registration and retirement, and recovery decisions, by identifier only. Keep principal and boot ID in immutable attempt history. Never persist authorization headers, private keys, session capabilities, or fencing tokens in history, logs, or user output. |

## Proposed session and attempt sequence

1. Supervisor connects over mTLS and registers a fresh boot ID; Controller validates cert chain, expiry, revocation, and exact principal mapping.
2. Controller atomically records session and returns a short-lived in-memory capability; heartbeat renews advisory presence and expiry. Conflicting sessions for the same slot are rejected.
3. Future Controller claim atomically allocates the next job generation in PostgreSQL bound to `(principal, boot ID, opaque attempt token)`. Ambiguous commits never auto-retry.
4. Every Worker job mutation derives principal/boot from the authenticated session, then enforces current generation/token/lease; auth alone never bypasses fencing.
5. Worker never auto-retires its session on shutdown or heartbeat loss (neither proves processes stopped); expired active sessions may block a new boot until explicit operator retirement.

## Required protocol tests and rollout gate

1. Reject unknown, expired, disabled, revoked, wrong-CA, wrong-key, malformed, and unmapped certs with generic errors.
2. Duplicate principal/credential mappings fail closed; atomic overlap rotation, revocation, rollback, and failed reload.
3. Spoofed principal/worker/boot/role/job/generation/token fields are ignored; authenticated context wins.
4. Cross-principal and cross-role isolation (worker vs submitter/operator).
5. Mid-attempt revocation fails next request, marks `suspect`, keeps history, blocks replacement without stop proof.
6. Boot ID regeneration and competing-boot conflict handling.
7. Custody audit: zero keys/capabilities/DB/API/provider secrets in harness inputs, env, args, FDs, or mounts.
8. Outage and ambiguous commit prevent blind retries or duplicate writes.
9. Log/history/projection redaction audit.

Rollout gate: test jointly with [Worker recovery](worker-recovery-cancellation-contract.md), [attempt/provider-write](attempt-workspace-provider-write-contract.md), and production validation beyond [PostgreSQL ownership](postgresql-ownership-deployment-contract.md).
