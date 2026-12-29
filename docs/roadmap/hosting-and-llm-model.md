# Hosting and LLM provider model — future direction

## Status

Self-hosting comes first. This is a proposal for hosting independent customers on a managed service and offering a managed model provider, not a release plan. See [implemented features](../features/README.md) for installations and integrations available now.

## Direction from the user

1. **Primary: open-source self-hosting.** People host their own Factory on their own machines or servers. Factory is MIT-licensed (see [LICENSE](../../LICENSE)). Self-hosting is the product that must work first and best.
2. **Only if there is demand: managed hosting.** People sign up and start using Factory with no setup. Factory runs it for them. It is not part of the first release and may never be built.
3. **LLM providers.** Developers either bring their own LLM provider, as the Worker AI service settings do today, or use a Factory-managed LLM provider.
4. **Expected everyday users.** Many users are not developers. They do product research, keep a diary, or run simple project management, such as a house renovation or a property purchase. They want to write things down and have agents work on them in parallel, with easy access. They can already work with [notes](../features/notebooks.md) without a code host.
5. **Scope of this step.** The user chose a design document only for now. Self-hosted features continue to be built, and they must not block managed hosting later.

## Two deployment shapes

### Self-hosted (open source, today's shape)

An operator runs a stack for a trusted group. See the installation guides for [Compose](../features/docker-compose.md), [Kubernetes](../features/kubernetes.md) and [NixOS](../features/nixos-server.md). [Workers](../features/rest-worker.md) can run on other computers.

The operator owns the machine, the secrets, the repositories, the LLM accounts, and the backups.

### Managed (future, multi-tenant)

Factory runs one service for many unrelated people. Each person signs up, gets their own space, and never has to install anything. The operator of the service owns the infrastructure, the sign-up flow, the billing, and the abuse response. Users are not trusted with host access, and they must not be able to see one another's data, projects, or Workers.

The two shapes must share one codebase where possible (see the open questions). The same product should run on a laptop and in the managed service, and, as a goal (not yet decided), a user could export their data from one and import it into the other.

### Who is trusted in each shape

- **Self-hosted:** the operator is trusted with the machine, the secrets, and the repositories. Anyone allowed to sign in is trusted with the operator's agents and credentials, which is why the current docs say to use sign-in on a shared machine.
- **Managed:** the Factory operator is trusted with tenants' data and keys. Tenants are trusted with nothing beyond their own space. Their prompts, repository content, and agent output are treated as hostile input that can try to reach other tenants or the host.
- **Non-developer users** in either shape should never need to decide what a trust boundary means. Defaults must be safe without a terminal.

## Starting point

[Account sign-in and project access](../features/rest-web-ui.md) separate users within one installation. The [HTTP Worker](../features/rest-worker.md) uses a shared secret, not a separate identity for each customer. Neither these controls nor the [Docker sandbox](../features/docker-sandbox-execution.md) establish isolation between independent customers.

## Gaps for managed hosting

The following requirements concern a shared managed service, not individual self-hosted installations.

- **Tenant isolation of data.** Every row, job, Thread, schedule, notification, and project must carry a tenant identifier and be filtered by it. Today the model is one owner plus principals. Cross-tenant tests are needed before any shared deployment.
- **Workspace isolation.** A Worker must never expose files from another customer, including through shared project folders, working copies or cached agent state.
- **Tenant isolation of Workers.** A Worker that runs tenant code needs its own identity. Shared Workers across tenants need a clear assignment rule. The Controller, not the caller, must choose the Worker.
- **Sign-up and sign-in.** Decide how to verify addresses, recover accounts and manage team sign-in independently for each customer.
- **Per-tenant secrets.** Each tenant's LLM keys, repository tokens, and Git identities must be stored separately, encrypted, and never shown back in full. Today the encryption key for saved AI model keys is a single key for the whole Controller.
- **Sandboxing.** Validate the isolation of untrusted work, including network and credential access, before taking on unrelated customers.
- **Quotas and usage metering.** Limit concurrency, execution time, output, storage and model spending by customer.
- **Billing.** Billing is an integration seam only. Factory should emit usage events and expose plan limits. It should not contain payment logic at this stage. The choice of payment provider is an open decision.
- **Backups.** Managed hosting needs tested, automated, point-in-time backups for the database and workspaces, plus restore drills. The current PostgreSQL ownership contract says backup and restore are outside its verified scope. See [PostgreSQL ownership deployment contract](postgresql-ownership-deployment-contract.md).
- **Abuse and egress controls.** Users can submit arbitrary tasks. Managed hosting needs controls on outbound network access, public Git links, the GitHub webhook surface, content moderation, and automated abuse detection. The Git link feature already refuses private addresses. See [REST worker processes](../features/rest-worker.md) and [GitHub issue webhook](../features/github-issue-webhook.md) for the current partial controls.
- **Data export and portability.** Users must be able to export their notebooks, projects, and history and import them into a self-hosted Factory. This needs a stable, documented export format. Today the backup and portable recovery-bundle commands are SQLite-only and operator-only.

## LLM provider model

Factory would support two ways to pay for and reach a model. Both must work, and the choice is per user or per deployment.

### Bring your own provider (current)

Today users bring their own provider account. A [Worker](../features/rest-worker.md) can use a local login or provider keys. With the [sandbox gateway](../features/docker-sandbox-execution.md#the-model-gateway), keys stay outside the agent container.

### Factory-managed provider (future)

Factory holds the provider key and pays for the calls. Users do not need a key. The managed path needs these parts:

- **A metering and proxy layer.** Each harness call goes through a Factory endpoint that checks the tenant, applies limits, records usage in tokens and cost, and forwards the call to the provider. The provider key never leaves the Factory service.
- **Per-tenant limits and cost visibility.** Tenants see their usage and remaining allowance. Operators see cost per tenant and per model. Hard caps stop a job before it overruns a budget.
- **A privacy statement.** Users must be told what is sent to the provider, what Factory stores (prompts, outputs, logs), how long it is kept, and whether it is used for training. The statement must match what the proxy actually stores. It must be written before any managed model is offered.
- **Model access.** Extend the existing per-attempt gateway grants with customer identity, token accounting and spending limits.
- **Model choice.** The managed product offers a fixed list of models. Users pick from that list. The model settings on an agent's page are the starting point. See [embedded web UI](../features/rest-web-ui.md).

## Rules for current self-hosted work

These rules keep today's work from blocking managed hosting. They are proposed guidance for new code. They do not describe current behavior.

- Do not assume one global projects root in new APIs. Pass a project or workspace identifier, and resolve the path inside the Worker.
- Use tenant-ready identifiers for new records, such as opaque IDs that are unique without a global counter. Keep an owner field on every new record, even when there is one owner.
- Keep provider selection pluggable. A harness and its provider should be chosen by configuration, not hard-coded in the request path, so a managed endpoint can be added later.
- Do not add new local-machine-only assumptions, such as absolute home paths, loopback-only trust, or a single shared API key, without a named seam where the assumption can be replaced.
- Keep sign-in and authorization decisions in one place, so sign-up can be added without rewriting every handler.
- Keep usage events, such as job start, finish, duration, and model calls, as explicit records, so metering can read them later.
- Keep secrets behind a small interface, so per-tenant secret storage can replace the current file-based storage.
- Keep export formats in mind. Prefer documented, versioned formats over internal row layouts for any new user data.

## Proposed phased path

Phase 0 is current work. Phases 1 to 3 are a proposal that starts only if there is demand for a managed service and the user decides to build it. The phases are ordered and have no dates.

- **Phase 0: self-hosting.** Keep testing updates and restoration on supported installations. Reduce manual recovery after interrupted runs.
- **Phase 1: tenant-ready seams.** Add tenant identifiers, owner checks, per-tenant workspace paths, pluggable secrets, usage events, and an export format. Each seam ships with tests that prove one owner cannot see another's data. The self-hosted product keeps working with one tenant.
- **Phase 2: private beta of managed hosting.** Run the service for a small group of invited users, using a stronger sandbox, a sign-up flow, quotas, backups, and abuse controls. Users bring their own LLM keys in this phase. Factory does not charge yet.
- **Phase 3: managed LLM.** Add the metering and proxy layer, per-tenant cost limits, the privacy statement, and a model list. Pricing and billing are decided before this phase starts.

Each phase needs its own design review before it starts. A phase that fails its review does not block the phases before it.

## Open questions and decisions for the user

1. **Same codebase or a fork?** Recommendation: the same codebase, with managed features behind configuration and tests. A fork would split security fixes and the export format.
2. **Pricing of the managed LLM.** Is it usage pass-through at cost plus a margin, or bundled into a fixed plan with limits? Pass-through is simpler to explain. Bundled is simpler for non-developers.
3. **Sandbox technology.** What additional isolation would be required beyond the self-hosted Docker sandbox?
4. **Free tier.** Is there one? If so, what are its limits on jobs, LLM tokens, storage, and project count?
5. **Team sign-in.** Which providers and account policies would a hosted customer control?
6. **Who hosts the managed service?** This determines the compliance, data-residency, and backup obligations. It should be decided before Phase 2.
7. **Privacy stance.** Are prompts and outputs ever used to improve models? Recommendation: never, unless the user opts in. This must be stated in the privacy statement.
8. **Data retention.** How long are jobs, logs, workspaces, and provider traces kept, by default and after account deletion?
9. **Export format.** Is the export a versioned archive of the database rows and project folders, or a higher-level format for notebooks? This affects Phase 1.
10. **Notebook projects.** Does the managed product start with notebook projects only, or with code projects too? This changes the isolation requirements.

## Related documents

- [Roadmap](roadmap.md) — the index that separates current behavior from target direction.
- [Worker architecture](factory-unit-mvp.md) — current deployment and open questions.
- [Credential custody design](credential-custody-design.md) — a future GitHub App credential proposal.
- [Execution modes](execution-modes.md) — the boundary for future executors.
- [Docker sandbox execution](../features/docker-sandbox-execution.md) — the existing Worker sandbox and gateway.
- [Fleet coordination](fleet-manager-design.md) — later fleet direction, not a current feature.
- [Worker identity and credential contract](worker-identity-credential-contract.md) — proposed Worker identity.
- [PostgreSQL ownership deployment contract](postgresql-ownership-deployment-contract.md) — the PostgreSQL deployment limits.
- [Implemented features](../features/README.md) — what the current service does.
