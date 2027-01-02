# Hosting and LLM provider model

Status: planned (option, not a release commitment). Last checked: 2 January 2027.

Design boundary for potential multi-tenant managed hosting and a Factory-managed LLM proxy. Open-source self-hosting (MIT, [LICENSE](../../LICENSE)) comes first. The owner asked only for this design document. Managed hosting may never ship: it needs demand and a separate owner decision. Shipped deployments are in the [documentation index](../README.md).

## Deployment shapes and trust boundaries

| Dimension | Self-hosted (shipped) | Managed multi-tenant (future option) |
| --- | --- | --- |
| Operator | User/team owns host, secrets, repos, LLM keys, backups | Factory service owns infra, sign-up, billing, abuse response |
| Trust boundary | Signed-in users share the operator's agents and credentials (require sign-in on shared machines) | Tenants are mutually untrusted; prompts, repos, and agent outputs are hostile input |
| Users | Self-hosting hobbyists, developers, and invited non-developers | Everyday non-developers (research, planning, notes) and developers |
| Non-developers | Safe defaults: no terminal and no security decisions | Same |
| Portability | One codebase preferred; goal (uncommitted) is export/import between self-hosted and managed | Same |

Current starting point: [account sign-in and project ACLs](../features/rest-web-ui.md) separate users inside one install, and HTTP Workers support per-computer keys alongside a shared secret ([Workers](../features/rest-worker.md)). Neither these nor the [Docker sandbox](../features/docker-sandbox-execution.md) isolate unrelated tenants.

## Multi-tenant gaps required before managed launch

| Area | Requirement |
| --- | --- |
| Data isolation | Every row, job, thread, schedule, notification and project has a tenant ID. Filter every read and write by it, and test that one tenant cannot reach another's data. |
| Workspace & Worker isolation | No shared project folders, working copies, or cached state across tenants; Controller selects Workers; dedicated Worker identity. |
| Sign-up & auth | Per-tenant email verification, account recovery, and team SSO policies. |
| Per-tenant secrets | Separate encrypted storage per tenant for LLM keys, repo tokens, and Git identities (replaces single Controller key); never return secrets in full. |
| Sandboxing | Validated isolation of untrusted workloads, network, and credentials beyond current Docker sandbox. |
| Quotas, metering & billing | Per-tenant caps on concurrency, runtime, output, storage, and model spend. Emit usage events and enforce plan limits. No payment logic at this stage; the payment provider is undecided. |
| Backups & portability | Automated point-in-time backups of the database and workspaces, with tested restores (beyond the test-only [PostgreSQL ownership contract](postgresql-ownership-deployment-contract.md)). Users can export notebooks, projects and history in a documented format and import them into a self-hosted Factory. Today's backup CLI is for SQLite and operators only. |
| Abuse & egress | Outbound network/egress controls, public Git link and [webhook](../reference/github-issue-webhook.md) hardening, content moderation, and automated abuse detection. |

## LLM provider model

Both options must coexist per user or deployment:

- **Bring your own provider (shipped):** local Worker logins or saved provider keys; the [sandbox gateway](../features/docker-sandbox-execution.md#the-model-gateway) keeps keys out of agent containers.
- **Factory-managed provider (future):** Factory pays for the calls and keeps the provider key server-side. A proxy meters every call by tenant and model, and stops work before it exceeds its budget. Tenants see their remaining allowance; operators see the cost. Gateway grants are bound to the attempt and tenant, and the model list is fixed. Before launch, publish what goes to the provider, what Factory stores and for how long, and whether it is used for training.

## Guardrails for current self-hosted code

Avoid blocking managed hosting later:

- Pass project/workspace IDs rather than assuming one global projects root.
- Use opaque tenant-ready IDs and an owner field on every new record.
- Keep harness/provider selection configurable, secrets behind a small interface, authz centralized, usage events explicit, and user export formats versioned.
- Wrap local-machine assumptions (absolute paths, loopback trust, single shared keys) behind named seams.

## Proposed phases (conditional on demand)

0. **Self-hosting (current):** harden upgrades, restores, and interrupted-run recovery.
1. **Tenant-ready seams:** tenant IDs, owner checks, per-tenant paths, pluggable secrets, usage events, export format, and cross-tenant isolation tests.
2. **Private managed beta:** stronger sandbox, sign-up, quotas, backups, abuse controls; BYO LLM keys, no billing.
3. **Managed LLM:** metering proxy, spend caps, privacy statement, model catalog, billing.

Each phase requires its own design review.

## Open decisions for the owner

1. Single codebase with config flags (recommended) vs fork.
2. Managed LLM pricing: cost pass-through + margin vs bundled plan.
3. Multi-tenant sandbox runtime beyond Docker.
4. Free-tier quotas (jobs, tokens, storage, projects).
5. Tenant-configurable team SSO providers.
6. Hosting operator and region, before the private beta (phase 2): they set compliance, data residency and backup duties.
7. Prompt/output training policy (recommended: never without opt-in).
8. Retention windows for jobs, logs, workspaces, and traces (default and post-deletion).
9. Export archive format (raw DB/folders vs higher-level notebook format).
10. Initial managed scope: notebook projects only vs code projects too.
