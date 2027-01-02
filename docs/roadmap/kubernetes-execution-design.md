# A Kubernetes Pod per job

Status: partly built (`execution.mode` configuration compatibility stub only; no Kubernetes executor, gateway, or manifests). Last checked: 2 January 2027.

Proposal to run each job's workflow and verification in separate ephemeral sandboxed Pods. Distinct from the shipped [Kubernetes installation](../features/kubernetes.md) (shared Worker Pod) and [Docker sandbox](../features/docker-sandbox-execution.md).

## Compatibility stub and goals

- **Built stub:** operator-only `execution.mode` accepts `local` (default) or `kubernetes`. `kubernetes` with memory/SQLite fails closed (`requires PostgreSQL persistence`); with PostgreSQL it fails closed (`not implemented`). Never falls back to `local` or ordinary containers.
- **Goals:** preserve the [REST job contract](rest-api-contract.md) (admission, idempotency, verification evidence, provider confirmation before success, no merge/release/deploy); leave memory/SQLite local execution unchanged; integrate with PostgreSQL `factory worker` processes without claiming fleet coordination or cross-worker workspace recovery.

## Threat model and trust boundaries

Assume submitters, repos, issues/PRs, task text, build scripts, workflow outputs, and model responses may be hostile. Goals: constrain job code to a gVisor/Kata sandbox Pod, deny job Pods durable secrets or Kubernetes authority, isolate per-job workspaces, and fence stale Store writes. **Not protected against:** compromised node/kernel/runtime, cluster admin, worker host/process, model gateway, or control-plane credentials. PostgreSQL fencing protects Store mutations only—never external Kubernetes API or provider writes.

| Boundary | Rule |
| --- | --- |
| Control plane -> Worker | Authenticated bounded job + durable state; API credentials never enter job Pods. |
| Worker -> Kubernetes API | Namespaced RBAC on owned job resources and `pods/exec` only; no cluster-admin, Secret read, or caller command proxy. |
| Worker -> Workflow Pod | Ephemeral repo snapshot + task context via framed protocol; zero provider, API, DB, Kubernetes, or model credentials. |
| Workflow Pod -> Model gateway | Narrow, schema-validated, job+generation-bound **trusted Pi-specific gateway** holding model keys outside the sandbox. No generic proxy, arbitrary tools, URL fetch, shell, provider writes, or secret forwarding. |
| Worker -> Verifier Pod | Separate credential-free, network-denied sandbox Pod receiving validated tree + operator checks; cannot inherit workflow memory/filesystem/claims. Isolated runner, not a correctness proof. |
| Worker -> Code provider | Provider tokens stay on Worker; publication runs outside both job Pods. |

## Execution shape and Pod security requirements

Flow: (1) PostgreSQL Worker claims job -> (2) resolves digest-pinned images, checks `RuntimeClass` and cluster prereqs, creates workflow Pod -> (3) transfers bounded snapshot via exec framing; Pi calls gateway -> (4) collects/validates untrusted output, runs separate credential-free verifier Pod -> (5) writes fenced evidence, publishes from Worker -> (6) removes ephemeral Pods/scratch.

| Layer | Mandatory fail-closed requirement |
| --- | --- |
| RuntimeClass | Explicitly configured gVisor or Kata `RuntimeClass` on both Pods; missing/unschedulable class fails closed with no ordinary-container fallback. |
| Images | Immutable `image@sha256:<digest>` for every container (including init/sidecars); reject tags, ephemeral debug containers, and implicit injection. |
| Admission | Cluster-side admission policy (not local preflight alone) enforces exact Worker template, labels, quotas, and zero caller-supplied Pod fields. |
| Pod security | Non-root UID/GID, read-only rootfs, `allowPrivilegeEscalation: false`, drop all Linux caps, seccomp, restricted PSA, `automountServiceAccountToken: false`; deny privileged, host PID/IPC/net, hostPath, devices, unsafe sysctls, PVCs, and unreviewed volumes/sidecars. |
| NetworkPolicy | Default-deny ingress/egress on both Pods (CNI enforcement is a live-cluster gate). Workflow egress: gateway + approved artifact endpoint only (deny Internet, DNS, metadata, provider, DB, cross-namespace). Verifier egress: deny all. |
| Ephemeral storage | Bounded per-attempt scratch only; **no shared durable artifact store, S3, or cross-worker recovery**. Pod/worker/node loss destroys transient artifacts and leaves the job unresolved for operator investigation. |

## Exec framing, artifact validation, and gateway

- **Fixed-helper invariant:** `pods/exec` runs a fixed pinned helper. **RBAC does not restrict exec argv**—security relies on Worker code review, pinned digests, and narrow Worker identity.
- **Framing & artifacts:** versioned, length-delimited multiplexed frames with job/attempt/phase correlation IDs, pre-allocation size caps, compression ratio caps, cryptographic digests, and timeouts; disconnects or malformed frames fail closed (no partial completion). Reject absolute paths, `..`, NULs, case/duplicate collisions, reserved paths, symlinks/hardlinks, special files, and unsafe permissions. Enforce file-count, size and nesting limits. Never follow links; verify file + manifest digests into private staging, fsync, and atomically rename.
- **Gateway limits:** strict schema, max encoded/decoded bytes, max turns/calls, deadlines, concurrency caps, and log redaction of secrets/prompts. Every request is checked for job, generation and expiry; stale generations are rejected. Key rotation, TLS and replay protection are open and must be settled before deployment.

## Lifecycle and approved conservative stale-worker policy

Store state (`queued`, `running`, `succeeded`, `failed`, `canceled`) is authoritative over Pod status. An uncertain job stays `running` and needs operator investigation: a lost Pod or an ambiguous write proves neither failure nor cancellation, and permits no retry. **Owner-approved policy:** Kubernetes API mechanics + PostgreSQL leases do **not** prove zero stale external writes. Do **not** reassign or auto-replay while a prior attempt or external write may remain active; persist unresolved state; accept that ephemeral artifacts may be lost and a delayed provider write may still land (even after an independent no-match lookup); require independent operator investigation. If zero stale provider writes later becomes mandatory, block rollout until provider-side conditional fencing is proven.

- **Create retry:** deterministic Pod name `(job_id, generation, phase)`; GET first and adopt only on exact match of namespace, UID/owner, job, generation, phase, and immutable security/image fields (mismatch blocks).
- **Exact-object delete:** delete with observed UID + `resourceVersion` preconditions (`409` re-observes; prevents deleting a newer object, does not fence old worker auth).
- **Cancellation & deadline:** cancel streams, delete owned Pods, wait for observed termination or uncertainty deadline; never mark `canceled` if a provider write may have occurred. Coordinate `activeDeadlineSeconds` with Worker context deadline; missing/evicted Pods never auto-replay.

## Deployment, tests, and open gates

- **Kustomize, RBAC & audit:** opt-in base + overlays; external secrets only (never Kustomize literals or job Pod specs); separate Controller, Worker, and zero-privilege Job SAs; namespace quotas; digest-pinned rollouts; generation-aware orphan cleanup (never rely on Pod TTL). Emit bounded structured audit events/labels; never log or expose prompts, repo content, model bodies, host paths, exec argv, raw Pod logs, tokens, or DSNs.
- **Non-goals & unresolved gates:** no generic K8s executor, fleet manager, checkpointing, auto-replay, caller log API, in-Pod publishing, or shared artifact recovery. Must approve before coding: supported K8s/RuntimeClass/CNI versions, admission engine, image provenance/rollback, helper framing/archive format, Pi gateway protocol/identity/TLS/budgets, RBAC verbs, quotas/deadlines/grace periods, audit sink, and live-cluster procedure.

### Required tests

1. Mode selection fails closed.
2. Cluster admission policy.
3. RBAC and default-deny NetworkPolicy.
4. Pi gateway: schemas, limits, authentication, replay and redaction.
5. Adversarial artifact framing and staging.
6. Lifecycle, cancellation, deadline and eviction.
7. Stale Worker: delayed create, delete refused with `409`, and a delayed write to a fake provider, also one that lands after a no-match lookup.
8. Log redaction.
9. The live-cluster gate below.

### Live-cluster gate

The first deployment needs explicit approval, an isolated non-production cluster, and disposable repositories and credentials. Record the Kubernetes, RuntimeClass and CNI versions, admission, RBAC, quotas and fault results. A failed or unknown result for isolation, admission, network, credentials or exact-object deletion blocks rollout. The owner deferred recovery artifacts kept by Factory. Passing does not prove production readiness.
