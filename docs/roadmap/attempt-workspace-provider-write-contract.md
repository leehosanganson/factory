# Attempt workspace and provider-write contract

Status: planned. Last checked: 2 January 2027.

Target protocol separating external publishing from Workers and isolating per-generation workspaces. Today an [HTTP Worker](../features/rest-worker.md) publishes checked changes while the Controller records the intended commit and verifies the outcome ([server operations](../features/rest-server-operations.md)).

## Safety objective and non-guarantees

Each attempt generation gets exclusive mutable storage and returns bounded candidate artifacts to a trusted integrator and serialized publisher. These are lifecycle/correctness invariants, **not** hostile-code containment or a Factory security-isolation guarantee; operators own repo/model/harness threat risk, and Factory does not claim exactly-once effects.

Neither a DB lease, a pre-request generation check, worker cancellation, nor a single read-only absence lookup fences an accepted or delayed provider write. Whenever a write may still complete, keep it unresolved, block retries and competing writes for its identity, and retain job, attempt evidence, and workspace/artifacts until authoritative provider evidence proves both outcome and request quiescence (or an operator completes a reviewed provider-specific resolution). Never trade this invariant for availability.

## Attempt-private workspace and source identity

- Allocate exclusive workspace/scratch per `(job_id, generation)` under a trusted storage supervisor; never reuse, clean, or expose a suspect/expired generation's workspace until stop proof and side-effect disposition finish.
- Record immutable source identity before execution: repo alias, canonical repo ID, base ref, exact commit/tree SHA, submodule/LFS policy and object IDs, and snapshot version. Retries must never advance to a newer checkout HEAD or shared mutable Git state.
- Build an attempt-private snapshot with defined rules for submodules, LFS/filters, symlinks, untracked files, and Git hooks. Current capture preserves tracked symlinks (mode `120000`) as link text without dereferencing during validation (reproducibility only, not OS containment).
- Never pass Worker auth, DB authority, signing keys, or provider credentials into harness inputs, env, FDs, snapshots, logs, or task data. Treat post-run size checks as observation, not proof of host-enforced limits.

## Hostile artifact handoff and trusted integration

Treat all Worker artifacts and metadata as hostile even after exit 0. The trusted integrator must:

- Bind the manifest to authenticated job, generation, base source identity, and output contract; unconditionally reject stale generations.
- Enforce file-count, path-length, per-file byte, total byte, and file-type caps.
- Reject absolute paths, `..`, normalized traversal, duplicate/case-colliding names, symlinks, hardlinks, devices/FIFOs/sockets, unexpected ownership/mode/setuid bits, path races, and writes outside fresh staging.
- Copy via FD-relative/no-follow operations without trusting archive paths or Worker ownership; verify only allowed paths changed and reject `.git` metadata, secrets/config, or unapproved binaries.
- Reconstruct the final diff/commit in a trusted context and hand only that immutable result to the publisher. Validation failures leave the job failed/unresolved with bounded evidence; never auto-sanitize and publish.
- Bind integration to the current generation. Commit it in one transaction with durable artifact references, or make it safely repeatable before any provider operation.

## Trusted serialized publisher boundary

Workers receive zero provider tokens, Git push credentials, or direct provider-write access. One serialization authority owns each external identity—at minimum `(provider, repository, job_id/branch)` and conflicting shared remote refs. It accepts only a durable operation record naming the job, generation, source, commit, repository, branch and operation kind. It checks current ownership first, which is not fencing by itself, and holds serialization until the outcome is conclusive.

Persist operation identity and intent **before** any external write:

| State | Linearization rule |
| --- | --- |
| `prepared` | Immutable op ID, generation, repo/ref, expected base/commit, and request digest persisted; no network call started. |
| `in_flight_or_unknown` | Persisted before transport send. Any crash, timeout, disconnect, lost response, or ambiguous DB commit keeps outcome unknown. |
| `confirmed_applied` | Exact provider state observed and verified. **Visibility alone never releases serialization or proves quiescence**; stay blocked until provider evidence proves no later conflicting effect. |
| `conclusively_not_applied` | Entered only with documented provider-specific proof (conditional idempotency/fencing bound) ruling out delayed completion—never from one absence lookup. |
| `blocked_unknown` | Outcome or quiescence uncertain; retain logical serialization lock, block retries/reassignment, surface operator recovery. |

Ambiguous DB commits remain unresolved (never assume rollback). Publisher restart must reconcile unresolved records before serving writes; lease expiry never transfers an active publisher lock.

## Provider retry, cancellation, cleanup, and restore rules

- **Push & PR timeouts/errors:** verify exact remote ref/commit or matching PR (repo, op/job ID, branch/head, base, state) read-only. Absence lookup, outage, partial pagination, or mismatch keeps `blocked_unknown`; never mark `succeeded` until both provider and DB outcomes are durable.
- **Branch deletion/retry is a write:** serialize and fence like push/PR; never use cleanup to clear uncertainty.
- **Cancellation & cleanup:** stops new stages via supervisor, never rolls back accepted writes. Cleanup requires [stop proof](worker-recovery-cancellation-contract.md), durable evidence preservation, and retention policy; never clean suspect workspaces.
- **Backup & restore:** keep job/attempt generations, source identity, artifact manifests/objects, provider ops, and publisher locks consistent. Restores may roll back generations and never prove a write did not occur or an old process stopped; fence old authority and workers before recovery ([PostgreSQL ownership](postgresql-ownership-deployment-contract.md)).

## Required deterministic tests and gates

Use independent control-plane, supervisor and publisher processes, a disposable DB, barriers, and a fake provider that can delay.

1. Concurrent generations: isolated workspaces, stale artifacts rejected.
2. Source identity drift is detected.
3. Adversarial artifacts cause no external write or provider call.
4. A crash at every state transition causes no blind second write.
5. Delayed provider acceptance with an absent read stays locked.
6. A visible match while the original request is pending does not unlock without quiescence proof.
7. Mismatch, duplicate, pagination, outage and lost DB acknowledgement lead to read-only recovery only.
8. An ownership race after the DB check is serialized at the publisher.
9. Killing a Worker with active children or writes blocks cleanup until stop proof and disposition.
10. A restore with mismatched DB, workspace or operations blocks claims and writes, with diagnostics free of secrets.
11. Credential custody: no secret or raw response leaks.

Dependencies: [Worker identity](worker-identity-credential-contract.md), [Worker recovery](worker-recovery-cancellation-contract.md), and production validation beyond [PostgreSQL ownership](postgresql-ownership-deployment-contract.md). Validate live provider fencing separately; Kubernetes placement does not fence provider writes.
