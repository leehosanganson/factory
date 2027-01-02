# Worker recovery, cancellation, and drain contract

Status: planned. Last checked: 2 January 2027.

Target protocol requiring verified stop proof and side-effect disposition before reassigning interrupted remote work. Today the [HTTP Worker](../features/rest-worker.md) claims jobs, retries transient heartbeats, handles cancellations, and reports results, while the [server](../features/rest-server-operations.md) never blindly replays interrupted runs.

## Safety objective and invariants

Never start a replacement attempt or competing external side effect solely on lease expiry, heartbeat loss, cancel request/ack, or a single status lookup. Both are mandatory:

1. **Execution stop proof:** trustworthy supervisor evidence that tracked attempt processes stopped and will not restart.
2. **Side-effect disposition:** all external operations confirmed or conclusively blocked/resolved per [attempt workspace and provider-write contract](attempt-workspace-provider-write-contract.md). Process stop never undoes or classifies an accepted provider write.

If either is missing or uncertain, persist `suspect`/`needs_operator`, retain workspace and evidence, and block cleanup, reassignment, and writes. Availability is subordinate to preventing overlapping work and duplicate writes. Operational lifecycle contract only—**not** hostile-code containment or an exactly-once guarantee; operators own repo/model threat risk, and requests never pick host commands or credentials.

## State model and evidence authority

Keep `Job`, append-only `Attempt`, and `ExternalOperation` separate; a transition in one never proves a transition in another. Generation allocation and `queued -> running` are one atomic transaction racing against cancellation (one wins). Every mutation enforces authenticated principal/session, boot ID, job, generation, and fencing token ([Worker identity](worker-identity-credential-contract.md)).

| Record | States | Authority & admissible evidence | Automatic transitions | Operator disposition limit |
| --- | --- | --- | --- | --- |
| **Job** | `queued`, `running`, `cancel_requested`, `needs_operator`, terminal (`succeeded`, `failed`, `canceled`) | Control-plane transaction + durable attempt/op evidence. Signals or ambiguous commits are not authority. | `queued -> canceled` only if cancel wins pre-claim; else `cancel_requested`. Terminal requires stop proof + disposition; uncertainty -> `suspect`/`needs_operator`. | Audited classification only; never proves stop, provider non-application, or safe reassignment. |
| **Attempt** (append-only) | `claimed`, `active`, `cancel_requested`, `stopping`, `stopped` or `suspect` | Generation-fenced control-plane record + trusted supervisor exact-attempt stop proof. | `claimed -> active -> stopping -> stopped` only on verified stop proof; else `suspect`. Never reassign on lease/heartbeat loss or absent inventory. | Appends investigation outcome; cannot assert stop or clear `suspect` without evidence. |
| **ExternalOperation** | `not_started`, `in_flight_or_unknown`, `confirmed`, `conclusively_not_applied`, `operator_blocked` | Durable publisher record + provider-specific evidence. `not_started` only when the trusted publisher can prove it never sent the request. Timeout, disconnect or lost acknowledgement = `in_flight_or_unknown`. | `confirmed` or `conclusively_not_applied` only when provider evidence proves outcome and quiescence; else remain blocked with no retry/unlock. | Audit record (actor, reason, time, evidence refs); cannot turn uncertainty into proof or unlock active writes. |

## Cancellation, drain, and stop-proof rules

Cancellation is idempotent for the active generation; terminal jobs never change.

1. The Controller persists the cancellation atomically against the claim.
2. The supervisor receives it bound to the generation, starts no new stage, asks for a cooperative stop, and ends the tracked processes within the grace period.
3. The Worker renews its lease only while it can still stop the work and report reliably. It starts no new write. A cancel acknowledgement is not stop proof.
4. The Controller records history, stop proof and the final state. An unresolved provider write stays blocked even after the process stopped.
5. Passed deadline, unavailable supervisor, unproven stop or ambiguous commit: `suspect`/`needs_operator`, and block cleanup, reassignment and writes.

Drain and shutdown:

1. Enter `draining` atomically, stop claiming, and set readiness false.
2. Keep renewing leases during the bounded finish or cancel. Never drop the control channel and assume that this stops work.
3. At the deadline, ask the supervisor to terminate and collect stop proof. The deadline itself is not stop proof.
4. Retire the session only when no tracked attempt is active. Otherwise mark the rest `suspect` and keep their workspaces. If the Controller is down, keep supervising without restarting or publishing.
5. On restart, reconcile the supervisor's inventory and quarantine tracked orphans before claiming.

A host that cannot keep these rules is not supported for independent Workers.

- **Valid stop proof:** generated by a trusted supervisor outside the workload for exact `(job, generation, runtime scope)`, proving pre-launch scope identity, zero remaining tracked/descendant processes, distinction from container/PID reuse, and authenticated timestamped result.
- **Insufficient signals (never stop proof):** lease timeout, heartbeat loss, DB row update, `SIGTERM`/`SIGKILL` sent, group-leader exit, HTTP cancel response, unverified runtime stop command, missing post-reboot runtime record, host reboot, or operator belief.

## Outage, restart, and workspace coupling

| Failure | Required behavior |
| --- | --- |
| Worker–Controller partition | Worker stops claims/writes and quarantines execution; Controller marks `suspect`. Healing never revives old authority. |
| DB/Controller outage or ambiguous commit | State unknown; halt side effects, never assume rollback or retry; wait for authoritative endpoint. |
| Lost claim/heartbeat/finish ack | Reconcile read-only against Controller; if inconclusive, stay `suspect` (no fresh token/generation retry). |
| Worker crash/reboot | Reconcile persistent supervisor inventory and external ops; else `suspect` + operator disposition. |
| Controller restart | Rediscover active/suspect generations and supervisor identities before claiming; missing identity blocks job. |
| DB restore/failover | No failover/restore guarantee ([PostgreSQL ownership](postgresql-ownership-deployment-contract.md)); fence former primary and all Workers before experimental recovery. |
| Credential revocation | Reject further requests/claims; revocation != stop proof—stop via supervisor or mark `suspect`. |

**Workspace & cleanup:** private per-generation workspace; never let old/suspect generations write into newer workspaces; forbid cleanup until stop proof and evidence preservation complete. DB generation fencing never fences filesystems, providers, or host processes—leases, containers, and Kubernetes replacement never make retry safe alone.

## Required deterministic fault tests and gates

Use independent Controller and worker/supervisor processes, a real test DB, barriers, a controllable supervisor, and a fake provider that can delay.

1. Claim races with a cancel of a queued job.
2. Cancel in every stage waits for stop proof.
3. Cancel during an unacknowledged provider write with an absent lookup stays uncertain.
4. Drain with cooperative and non-cooperative work fences late results.
5. Partitioned live Worker A against B, with PID/runtime reuse and descendants.
6. Crash and restart at every persistence barrier keeps append-only history.
7. Credential revocation during an attempt blocks mutations without implying a stop.
8. DB partition, lost acknowledgement, stale authority, restored snapshot and unavailable supervisor; operator disposition stays within its audit limits.
9. Cleanup is blocked while an attempt is active or suspect.
10. Logs and audit hold no transcripts, secrets, raw responses, host paths or fencing tokens.

Gates: integrate with [Worker identity](worker-identity-credential-contract.md), [attempt/provider-write](attempt-workspace-provider-write-contract.md), and production validation beyond [PostgreSQL ownership](postgresql-ownership-deployment-contract.md).
