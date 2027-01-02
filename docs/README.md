# Documentation

Find a page by what you want to do. New to Factory? Read [Start with Factory](guides/start.md).

## Install

- [Start with Factory](guides/start.md): pick Docker, Kubernetes or NixOS.
- [Docker Compose](guides/docker-compose.md): install from two files, update, back up, restore.
- [Kubernetes](guides/kubernetes.md): install on a cluster.
- [Kubernetes options](guides/kubernetes-options.md): GitOps, own PostgreSQL, S3, images.
- [A Worker outside the cluster](guides/kubernetes-worker.md): connect another machine with a certificate.
- [NixOS](guides/nixos-server.md): one machine with HTTPS and PostgreSQL, without Docker.
- [NixOS Worker](guides/nixos-worker.md): run the Worker on another machine.
- [`factory install`](guides/server-install.md): a separate Docker server, managed from the command line.
- [Stack from a checkout](guides/checkout-stack.md): build and run Factory from its source.
- [Share a checkout stack](guides/share-factory.md): network, certificate and internet access.
- [Sandbox of a checkout stack](guides/checkout-sandbox.md): run agents in containers.
- [Add a computer](guides/add-a-computer.md): let agents work on another computer.
- [Agents on the Docker server](guides/docker-host-worker.md): run them outside containers.
- [Host sandbox](guides/host-sandbox.md): turn it on for a Linux Worker.
- [Keys for the service](guides/agent-keys.md): sign an agent in on a Worker.
- [Operator login](guides/sandbox-login.md): use a login of the Worker in the Docker sandbox.
- [Workers with Nix](guides/nix-worker.md): NixOS and nix-darwin modules.
- [Which Workers there are](../workers/README.md): what each image and setup contains.
- [Factory Desktop](features/desktop-client.md): connect from Linux or macOS.

## Use

- [Sign-in](features/sign-in.md): passwords, two-step codes and sessions.
- [Ticket board](features/board.md): lanes, assignment, filters, drafts and saved requests.
- [Review a ticket](features/review.md): approve, send back or download work.
- [Notes](features/notes.md): shared pages, page types, pictures, search and limits.
- [Note history](features/note-history.md): versions, restore, and results that clash.
- [Notes and agents](features/agent-notes.md): hand over work, project memory, review a result.
- [Dated notes](features/dated-notes.md): dates in a note, weekly digest, phone reminders.
- [Tickets](features/tickets.md): runs and waiting for other tickets.
- [Tasks in a ticket](features/ticket-tasks.md): steps for people and agents in one ticket.
- [Comments](features/comments.md): mentions, steer notes and agent replies.
- [Goals](features/goals.md): group tickets and plan them with an agent.
- [Calendar](features/calendar.md): events, who sees them, and limits.
- [Assets](features/assets.md): IDs, links, last change, weekly digest.
- [GitHub issues](guides/github-issues.md): bring them to Backlog or start from a label.
- [Phone](guides/phone.md): install the app, alerts and reminders.
- [Connect an agent](guides/connected-agents.md): let your own agent manage Factory.
- [Project memory](guides/project-memory.md): let a coding agent find and keep decisions.
- [Your data](features/your-data.md): where your information goes and stays.

## Operate

- [People](features/people.md): roles, members, invites and who acts next.
- [Agents](features/agents.md): add agents and computers, choose a model.
- [Team sign-in](guides/team-sign-in.md): Google, GitHub or Authentik.
- [Run a server from the binary](guides/rest-server.md): build it, make keys, send a first job.
- [Upgrade a Worker](guides/worker-upgrade.md): the steps for each Worker, and how to go back.
- [Notebooks move to PostgreSQL](guides/move-notebook.md): what happens by itself, and why one waits.
- [Interrupted work](guides/interrupted-work.md): what to do when a server or Worker stopped halfway.
- [Back up a SQLite server](guides/sqlite-backup.md): back up, restore and move it.
- [Back up a checkout stack](guides/compose-backup-restore.md): one private file, and restore.
- [Back up Kubernetes](guides/kubernetes-backup.md): back up, restore and upgrade.
- [Back up NixOS](guides/nixos-backup.md): back up and restore the server.
- [Restore problems](guides/restore-problems.md): a damaged record, or tickets that keep waiting.
- [Desktop launcher](guides/desktop-launcher.md): `factory start`, `stop` and `status`.
- [systemd server](guides/rest-server-systemd.md): one server under its own account.

## Reference

- [HTTP API](openapi/rest-api-v1.json): every route, field and error.
- [Server configuration](reference/server-config.md): main settings, principals, limits, secret files.
- [Server storage](reference/server-storage.md): database, files, workspaces, upgrade.
- [Server sign-in](reference/server-sign-in-config.md): settings of the web app and its sign-in.
- [Server publishing](reference/server-publishing-config.md): GitHub, GitLab and the issue webhook.
- [Server health](reference/server-health.md): readiness, doctor, job counts, stop.
- [Web accounts](reference/web-accounts.md): first admin, password file, limits, downgrade.
- [Web API proxy](reference/web-proxy.md): who reaches which route, ticket and file.
- [Project connections](reference/project-connections.md): GitHub, Git links, your folder, checks.
- [Ticket delivery](reference/ticket-delivery.md): checks, merge, retries and moved work.
- [Ticket API](reference/ticket-api.md): states, permissions, criteria, merge, events.
- [Create and assign tickets](reference/ticket-assignment.md): start work, waiting, tasks, error codes.
- [Build and check](reference/ticket-build-check.md): two agents on one ticket.
- [Project access](reference/project-access.md): who may open a project, and its limits.
- [Asset API](reference/asset-api.md): assets of a ticket, places on a canvas.
- [Job API](reference/job-api.md): permissions, cancel, events, model use.
- [Schedules](reference/schedules.md): when a schedule runs, waits or skips.
- [Workers](reference/worker.md): kinds of Workers, isolation, failures of a run.
- [Worker settings](reference/worker-config.md): JSON, projects folder, web research, storage.
- [Worker keys](reference/worker-keys.md): shared secret, join codes, pause and remove a computer.
- [Worker protocol](reference/worker-protocol.md): rules for your own Worker program.
- [Docker sandbox](reference/docker-sandbox.md): what it stops, settings, failures.
- [Host sandbox](reference/host-sandbox.md): what it hides and what stays open.
- [Model gateway](reference/model-gateway.md): keys, limits and grants for the Docker sandbox.
- [Agent adapters](reference/agent-adapters.md): Claude Code, Codex, Gemini CLI, OpenCode, Pi.
- [Managed agents](reference/managed-agents.md): add, move, remove, choose a model.
- [Agent results](reference/agent-results.md): files, pictures, notes, pull request text.
- [Project checks](reference/project-checks.md): commands after a run and their output.
- [Publishing changes](reference/publishing.md): GitHub, GitLab, corrections, secret check.
- [Nix Worker options](reference/nix-worker.md): all settings of both modules.
- [PostgreSQL Worker](reference/postgres-worker.md): the older Worker with database access.
- [Worker contract](../workers/CONTRACT.md): what a Worker and the server promise.
- [REST client](reference/rest-client.md): `factory rest` commands.
- [Worker listener](reference/worker-listener.md): client certificates for the older PostgreSQL Worker.
- [Three-service stack](reference/three-service-compose.md): optional images for `make up`.
- [Note storage](reference/note-storage.md): database notes, folder notes, pictures, sync.
- [Note downloads](reference/note-downloads.md): ZIP, Word, CSV and print.
- [Note results](reference/note-results.md): review and decide what an agent changed.
- [Note sources](reference/note-sources.md): uploads, text extraction, web research.
- [Live editing](reference/live-editing.md): sessions, changes, limits, recovery.
- [Live editing API](reference/live-editing-api.md): events, shapes, endpoints, errors.
- [Stored data](reference/stored-data.md): what the server and the browser keep.
- [Steer notes](reference/live-steer.md): delivery to a running agent.
- [Agent context](reference/agent-context.md): what agents read and may make.
- [Keys of connected agents](reference/connected-agent-keys.md): MCP endpoint, limits and tools.
- [Desktop links](reference/desktop-links.md): `factory://` links.
- [Images and channels](reference/images.md): image names and tags.
- [A2A Pi adapter](reference/a2a-pi.md): experimental bridge in a Worker.
- [GitHub webhook](reference/github-issue-webhook.md): start work from a label.
- [GitHub issue poller](reference/issue-poller.md): the same without a webhook.
- [Intake ownership](reference/intake-owner.md): one owner per repository and label.

Local commands, without a server:

- [Run a task with Pi](guides/primary-workflow.md): from setup to pull request.
- [`factory implement`](reference/implementation.md): stages, options and recovery.
- [`factory tidy`](reference/tidy.md): review and fix a whole repository.
- [`factory monitor`](reference/monitor.md): follow an open pull request.
- [`factory job`](reference/jobs.md): detached jobs.
- [`factory work`](reference/work.md): record requests made from issues.

## Develop

- [Contributing](../CONTRIBUTING.md): rules for features, issues, tests, documentation and pull requests.
- [Tests and checks](development/checks.md): what to run, and what GitHub runs.
- [Design tools](development/design-tools.md): record a journey, compare screens, the design file.
- [Packages](development/packages.md): install pnpm, change or upgrade a dependency.
- [Guidance for AI agents](../AGENTS.md): rules and where to look.
- [Design style](ux/taste.md): how every screen must look.
- [User journeys](../frontend/journeys): plain-language tests of the web app.
- [End-to-end tests](../e2e/README.md): the whole system in Docker.
- [Web app code](development/web-app.md): live reload, shared behavior, browser tests, journeys.
- [Server code](development/server.md): path of a job in the code, process tests.
- [GitHub App test](development/github-app-live-test.md): a manual check against GitHub.
- [Sandbox internals](development/sandbox.md): limits that the code must keep, tests.
- [Desktop development](development/desktop.md): build and test the desktop client.
- [Publish images](development/images.md): build, tag and publish images.
- [Live editing internals](development/live-editing.md): source map, write path, fixture tests.

## Direction

Plans, not what works today.

- [Product brief](roadmap/product-brief.md): for whom Factory is, and why.
- [Roadmap](roadmap/roadmap.md): what comes next, and in which order.
- [Architecture](roadmap/architecture.md): a server and Workers you can throw away.
- [Comparison with other products](competitive-review.md): rivals, council rules and the last result.

Designs that are not built, or only in part:

- [Agent access](roadmap/agent-access-design.md): one project memory for every agent.
- [Storage](roadmap/storage-design.md): nothing important lives only on a Worker.
- [A Kubernetes Pod per job](roadmap/kubernetes-execution-design.md)
- [Attempts and publishing](roadmap/attempt-workspace-provider-write-contract.md): isolate each attempt, publish from the Controller.
- [Worker recovery](roadmap/worker-recovery-cancellation-contract.md): prove that a lost run stopped.
- [Worker identity](roadmap/worker-identity-credential-contract.md): a certificate for each Worker.
- [GitHub permissions per person](roadmap/credential-custody-design.md)
- [Evaluation before delivery](roadmap/dogfood-three-service-decision.md): an independent check of each change.
- [Job lifecycle](roadmap/rest-api-contract.md): later safeguards.
- [Issue follow-up](roadmap/rest-job-lifecycle.md): from intake to merge.
- [Managed hosting](roadmap/hosting-and-llm-model.md) and [fleet coordination](roadmap/fleet-manager-design.md)
- [PostgreSQL ownership](roadmap/postgresql-ownership-deployment-contract.md): a protocol that only tests use.
- [Rootless containers](roadmap/oci-sandbox-host-contract.md): an option nobody has chosen.

Old pages and short pointers: [web app](features/rest-web-ui.md), [execution modes](roadmap/execution-modes.md), [Controller and Workers](roadmap/factory-unit-mvp.md), [Docker sandbox](roadmap/docker-sandbox-execution.md), [live editing](roadmap/live-editing-contract.md), [tickets](roadmap/thread-model.md), [comments](roadmap/ticket-comments.md), [marketability, December 2026](marketability-evaluation.md), [maintainability scores, November 2026](maintainability/intuitiveness-scorecard.md).
