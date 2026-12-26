# Hosting and LLM provider model — future direction

## Status

**This is a design document for future direction. Nothing in it is implemented unless a linked current feature document says so.** Managed hosting, tenant isolation, sign-up, per-tenant secrets, metering, billing, and a Factory-managed LLM provider do not exist today. The current code is a single-owner or small-team self-hosted service. Where this document names a current behavior, it cites the file that describes it.

This document records the product direction the user gave on 2026-12-11. It does not choose the implementation, pricing, or sandbox technology. Those are listed as open decisions below. On 2026-12-21 the user put the self-hosted version first: "i don't expect managed service to be live in the first release (in fact maybe ever unless there's demand). make the self hosted version robust first, similar to how langfuse operate". Only Phase 0 is current work; the managed parts of this document are kept as background. Related target contracts remain the authority for their own scope: [Factory Worker MVP](factory-unit-mvp.md), [REST job contract](rest-api-contract.md), and [roadmap](roadmap.md).

## Direction from the user

1. **Primary: open-source self-hosting.** People host their own Factory on their own machines or servers. Factory is MIT-licensed (see [LICENSE](../../LICENSE)). Self-hosting is the product that must work first and best.
2. **Only if there is demand: managed hosting.** People sign up and start using Factory with no setup. Factory runs it for them. It is not part of the first release and may never be built.
3. **LLM providers.** Developers either bring their own LLM provider, as the Worker AI service settings do today, or use a Factory-managed LLM provider.
4. **Expected everyday users.** Many users are not developers. They do product research, keep a diary, or run simple project management, such as a house renovation or a property purchase. They want to write things down and have agents work on them in parallel, with easy access. The first step chosen for them is "notebook projects", which is being planned separately. It is mentioned here only as context.
5. **Scope of this step.** The user chose a design document only for now. Self-hosted features continue to be built, and they must not block managed hosting later.

## Two deployment shapes

### Self-hosted (open source, today's shape)

One operator runs one Factory stack for themselves or a small trusted group. Today the shapes are:

- The default Compose stack, started with `make up`, with PostgreSQL, a Controller, and an HTTP Pi Worker. See [local Compose setup](../features/compose-local-control-plane.md).
- The optional three-service Compose layout, with `ui`, `controller`, `worker`, and `postgres`. See [three-service Compose](../features/three-service-compose.md).
- The desktop launcher, `factory start`, which runs the Compose stack without a terminal. See [desktop launcher](../features/desktop-launcher.md).
- A single `factory server` with memory, SQLite, or PostgreSQL persistence, configured in strict server JSON. See [REST server configuration](../features/rest-server-config.md).
- A separately launched `factory worker remote` or legacy `factory worker` process. See [REST worker processes](../features/rest-worker.md).

The operator owns the machine, the secrets, the repositories, the LLM accounts, and the backups.

### Managed (future, multi-tenant)

Factory runs one service for many unrelated people. Each person signs up, gets their own space, and never has to install anything. The operator of the service owns the infrastructure, the sign-up flow, the billing, and the abuse response. Users are not trusted with host access, and they must not be able to see one another's data, projects, or Workers.

The two shapes must share one codebase where possible (see the open questions). The same product should run on a laptop and in the managed service, and, as a goal (not yet decided), a user could export their data from one and import it into the other.

### Who is trusted in each shape

- **Self-hosted:** the operator is trusted with the machine, the secrets, and the repositories. Anyone allowed to sign in is trusted with the operator's agents and credentials, which is why the current docs say to use sign-in on a shared machine.
- **Managed:** the Factory operator is trusted with tenants' data and keys. Tenants are trusted with nothing beyond their own space. Their prompts, repository content, and agent output are treated as hostile input that can try to reach other tenants or the host.
- **Non-developer users** in either shape should never need to decide what a trust boundary means. Defaults must be safe without a terminal.

## What exists today that managed hosting can build on

- **Shared PostgreSQL store and separate Workers.** The server can use PostgreSQL, and a workers-disabled API control plane can share that database with separately launched `factory worker` processes. All-in-one workers remain the default, and there is no fleet coordinator. See [PostgreSQL store](../features/postgres-store.md) and [PostgreSQL ownership deployment contract](postgresql-ownership-deployment-contract.md).
- **Standalone HTTP Workers.** A Worker can poll the Controller over an HTTP Worker API and needs no database connection. The current authentication for it is a shared secret. See [REST worker processes](../features/rest-worker.md).
- **Principals and roles.** Each API caller resolves to a configured principal with a role, such as `submitter` or `operator`. Bearer tokens are stored as SHA-256 verifier files, not as plain text. See [REST server configuration](../features/rest-server-config.md) and [REST client](../features/rest-client.md).
- **Ownership checks.** Submitters see and change only their own Threads and Jobs. Operators have wider views. See [REST server operations](../features/rest-server-operations.md) and the [Thread model](thread-model.md).
- **Localhost no-auth rule.** With sign-in off, a browser on the same computer gets an operator session without a password. This is for a single user on a trusted machine. See [local Compose setup](../features/compose-local-control-plane.md) and [embedded web UI](../features/rest-web-ui.md). Managed hosting must never inherit this rule.
- **Username and password.** The dashboard supports account sign-in with username and password, backed by a PBKDF2 verifier file that maps each username to an enabled principal. It has a global rate guard. See [embedded web UI](../features/rest-web-ui.md). The repository has no single sign-on (SSO) design yet, so SSO is an open item in this document, not a planned feature.
- **Credential custody.** The Controller keeps saved AI model API keys encrypted and gives a key only to the Worker for the provider it belongs to. The GitHub App grant custody design is a future proposal, not current behavior. See [three-service Compose](../features/three-service-compose.md) and [credential custody design](credential-custody-design.md).
- **Worker identity direction.** The worker identity contract describes mTLS, per-worker principals, and fenced ownership. It is a proposal, and only session registration and advisory heartbeat exist. See [worker identity and credential contract](worker-identity-credential-contract.md).
- **Projects folder.** Each Worker can manage a folder of projects, with version control and Apply and Undo in the UI. This is currently a single folder per Worker. See [REST worker processes](../features/rest-worker.md) and [desktop launcher](../features/desktop-launcher.md).
- **Backups for SQLite.** The online SQLite backup command exists, but it does not include the workspace tree. See [systemd deployment](../features/rest-server-systemd.md). PostgreSQL backup is an operator responsibility and is not a tested Factory guarantee.

## Gaps for managed hosting

Each gap below is future work. None is implemented.

- **Tenant isolation of data.** Every row, job, Thread, schedule, notification, and project must carry a tenant identifier and be filtered by it. Today the model is one owner plus principals. Cross-tenant tests are needed before any shared deployment.
- **Tenant isolation of workspaces and the projects folder.** Today the Worker mounts the whole projects folder, and an agent can read or edit any project in it. See [REST worker processes](../features/rest-worker.md). Managed hosting needs one isolated workspace per tenant, and no agent may see another tenant's files.
- **Tenant isolation of Workers.** A Worker that runs tenant code needs its own identity. Shared Workers across tenants need a clear assignment rule. The Controller, not the caller, must choose the Worker.
- **Sign-up and sign-in.** This includes email verification, password reset, account recovery, session expiry, and rate limits. It also needs a decision on SSO (see the open questions). Today's account setup is operator-driven.
- **Per-tenant secrets.** Each tenant's LLM keys, repository tokens, and Git identities must be stored separately, encrypted, and never shown back in full. Today the encryption key for saved AI model keys is a single key for the whole Controller.
- **Sandboxing.** The current docs say that processes, containers, Nix shells, and Compose are not security sandboxes. See [REST server](../features/rest-server.md) and [REST job contract](rest-api-contract.md). For self-hosting, the operator accepts this risk. For managed hosting, untrusted users would run code and prompts that the service does not trust. A stronger isolation layer is required, such as a per-job virtual machine or a hardened sandbox. The v1 choice is in [Docker sandbox execution](docker-sandbox-execution.md).
- **Quotas and usage metering.** Limits are needed per tenant on jobs, concurrency, run time, output size, storage, and LLM tokens. Today there are per-job limits of five minutes and bounded output. See [REST server configuration](../features/rest-server-config.md). Tenant-level quotas are not implemented.
- **Billing.** Billing is an integration seam only. Factory should emit usage events and expose plan limits. It should not contain payment logic at this stage. The choice of payment provider is an open decision.
- **Backups.** Managed hosting needs tested, automated, point-in-time backups for the database and workspaces, plus restore drills. The current PostgreSQL ownership contract says backup and restore are outside its verified scope. See [PostgreSQL ownership deployment contract](postgresql-ownership-deployment-contract.md).
- **Abuse and egress controls.** Users can submit arbitrary tasks. Managed hosting needs controls on outbound network access, public Git links, the GitHub webhook surface, content moderation, and automated abuse detection. The Git link feature already refuses private addresses. See [REST worker processes](../features/rest-worker.md) and [GitHub issue webhook](../features/github-issue-webhook.md) for the current partial controls.
- **Data export and portability.** Users must be able to export their notebooks, projects, and history and import them into a self-hosted Factory. This needs a stable, documented export format. Today the backup and portable recovery-bundle commands are SQLite-only and operator-only.

## LLM provider model

Factory supports two ways to pay for and reach a model. Both must work, and the choice is per user or per deployment.

### Bring your own provider (current)

The developer enters their own API key or uses a local harness login. The key is kept by the Controller and handed only to the Worker for that provider. See [three-service Compose](../features/three-service-compose.md) and [local Compose setup](../features/compose-local-control-plane.md). The harness (Claude Code, Pi, Codex, OpenCode, or Gemini CLI) reads the key or login and calls the provider. The provider bill belongs to the user. This is the path that exists today.

### Factory-managed provider (future)

Factory holds the provider key and pays for the calls. Users do not need a key. The managed path needs these parts:

- **A metering and proxy layer.** Each harness call goes through a Factory endpoint that checks the tenant, applies limits, records usage in tokens and cost, and forwards the call to the provider. The provider key never leaves the Factory service.
- **Per-tenant limits and cost visibility.** Tenants see their usage and remaining allowance. Operators see cost per tenant and per model. Hard caps stop a job before it overruns a budget.
- **A privacy statement.** Users must be told what is sent to the provider, what Factory stores (prompts, outputs, logs), how long it is kept, and whether it is used for training. The statement must match what the proxy actually stores. It must be written before any managed model is offered.
- **Pointing the harness at the managed endpoint.** The Worker harness needs a base URL and a short-lived, tenant-scoped token in place of the provider key. This must be checked for each harness, since each has its own configuration. The token must not reach the workspace or the agent's environment in a reusable form. The sandbox's [model gateway](docker-sandbox-execution.md#the-model-gateway) is a first part: it is built but not wired, holds the keys outside the sandbox, and gives each job attempt a token bound to that attempt with request and byte budgets and an expiry, revoked when the attempt ends. It runs as its own service, `factory gateway`, whose admin API issues those grants and can carry the attempt's own provider keys, held only in memory until the grant ends, so a user's own key need not be stored on the gateway. It records which harnesses can take a base URL and token today. Tenant scoping, usage metering in model tokens and cost, and per-tenant limits are not built.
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

- **Phase 0: self-host polish.** Make the self-hosted install reliable for non-developers. This includes the notebook projects work, clear sign-in defaults, a short install on Docker Compose, Kubernetes and bare metal, setup through environment variables, versioned images, backup and restore, and tested upgrades. No managed code is added.
- **Phase 1: tenant-ready seams.** Add tenant identifiers, owner checks, per-tenant workspace paths, pluggable secrets, usage events, and an export format. Each seam ships with tests that prove one owner cannot see another's data. The self-hosted product keeps working with one tenant.
- **Phase 2: private beta of managed hosting.** Run the service for a small group of invited users, using a stronger sandbox, a sign-up flow, quotas, backups, and abuse controls. Users bring their own LLM keys in this phase. Factory does not charge yet.
- **Phase 3: managed LLM.** Add the metering and proxy layer, per-tenant cost limits, the privacy statement, and a model list. Pricing and billing are decided before this phase starts.

Each phase needs its own design review before it starts. A phase that fails its review does not block the phases before it.

## Open questions and decisions for the user

1. **Same codebase or a fork?** Recommendation: the same codebase, with managed features behind configuration and tests. A fork would split security fixes and the export format.
2. **Pricing of the managed LLM.** Is it usage pass-through at cost plus a margin, or bundled into a fixed plan with limits? Pass-through is simpler to explain. Bundled is simpler for non-developers.
3. **Sandbox technology.** Decided on 2026-12-14: v1 runs each job in a fresh locked-down container, with gVisor used automatically when the server has it. Model API keys stay outside the sandbox behind a gateway. See [Docker sandbox execution](docker-sandbox-execution.md). Per-job virtual machines remain a later option.
4. **Free tier.** Is there one? If so, what are its limits on jobs, LLM tokens, storage, and project count?
5. **SSO.** Is SSO needed for the first managed version, or only for organizations later? The repository has no SSO design yet.
6. **Who hosts the managed service?** This determines the compliance, data-residency, and backup obligations. It should be decided before Phase 2.
7. **Privacy stance.** Are prompts and outputs ever used to improve models? Recommendation: never, unless the user opts in. This must be stated in the privacy statement.
8. **Data retention.** How long are jobs, logs, workspaces, and provider traces kept, by default and after account deletion?
9. **Export format.** Is the export a versioned archive of the database rows and project folders, or a higher-level format for notebooks? This affects Phase 1.
10. **Notebook projects.** Does the managed product start with notebook projects only, or with code projects too? This is being planned separately, and the answer changes the tenancy and sandbox needs.

## Related documents

- [Roadmap](roadmap.md) — the index that separates current behavior from target direction.
- [Factory Worker MVP](factory-unit-mvp.md) — target product and architecture.
- [Credential custody design](credential-custody-design.md) — a future GitHub App credential proposal.
- [Execution modes](execution-modes.md) — the executor boundary and later container options.
- [Docker sandbox execution](docker-sandbox-execution.md) — the planned per-job sandbox and the steps to build it.
- [Fleet coordination](fleet-manager-design.md) — later fleet direction, not a current feature.
- [Worker identity and credential contract](worker-identity-credential-contract.md) — proposed Worker identity.
- [PostgreSQL ownership deployment contract](postgresql-ownership-deployment-contract.md) — the PostgreSQL deployment limits.
- [Implemented features](../features/README.md) — what the current service does.
