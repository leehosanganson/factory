# Documentation

Find a page by what you want to do. New to Factory? Read [Start with Factory](features/start.md).

## Install

- [Start with Factory](features/start.md): pick Docker, Kubernetes or NixOS.
- [Docker Compose](features/docker-compose.md): install from two files, update, back up, restore.
- [Kubernetes](features/kubernetes.md): install on a cluster, upgrade, back up, restore.
- [NixOS](guides/nixos-server.md): one machine with HTTPS and PostgreSQL, without Docker.
- [`factory install`](guides/server-install.md): a separate Docker server, managed from the command line.
- [Stack from a checkout](features/compose-local-control-plane.md): build, run and share Factory from its source.
- [Add a computer](guides/add-a-computer.md): let agents work on another computer.
- [Agents on the Docker server](guides/docker-host-worker.md): run them outside containers.
- [Workers with Nix](guides/nix-worker.md): NixOS and nix-darwin modules.
- [Which Workers there are](../workers/README.md): what each image and setup contains.
- [Factory Desktop](features/desktop-client.md): connect from Linux or macOS.

## Use

- [Web app](features/rest-web-ui.md): sign-in, tickets, people, agents and projects.
- [Notes](features/notes.md): shared pages, page types, pictures, search and limits.
- [Note history](features/note-history.md): versions, restore, and results that clash.
- [Notes and agents](features/agent-notes.md): hand over work, project memory, review a result.
- [Dated notes](features/dated-notes.md): dates in a note, weekly digest, phone reminders.
- [Tickets](features/thread-model.md): runs, tasks and waiting for other tickets.
- [Comments](features/ticket-comments.md): mentions, steer notes and agent replies.
- [Goals](features/goals.md): group tickets and plan them with an agent.
- [Calendar](features/calendar.md): events, who sees them, and limits.
- [Connect an agent](guides/connected-agents.md): let your own agent manage Factory.
- [Your data](features/your-data.md): where your information goes and stays.

## Operate

- [Server operations](features/rest-server-operations.md): health, restarts, limits and SQLite backups.
- [Back up a checkout stack](guides/compose-backup-restore.md): one private file, and restore.
- [Agent sandbox and model gateway](features/docker-sandbox-execution.md): how Docker isolates a run.
- [Desktop launcher](guides/desktop-launcher.md): `factory start`, `stop`, `status` and image tags.
- [systemd server](guides/rest-server-systemd.md): one server under its own account.

## Reference

- [HTTP API](openapi/rest-api-v1.json): every route, field and error.
- [Server configuration](features/rest-server-config.md): every setting of the server JSON.
- [Worker](features/rest-worker.md): settings, agents, sandbox and protocol.
- [Worker contract](../workers/CONTRACT.md): what a Worker and the server promise.
- [REST server](reference/rest-server.md): `factory server` and its boundaries.
- [REST client](reference/rest-client.md): `factory rest` commands.
- [PostgreSQL store](reference/postgres-store.md): what it keeps and guarantees.
- [Three-service stack](reference/three-service-compose.md): optional images for `make up`.
- [Note storage](reference/note-storage.md): database notes, folder notes, pictures, sync.
- [Note downloads](reference/note-downloads.md): ZIP, Word, CSV and print.
- [Note results](reference/note-results.md): review and decide what an agent changed.
- [Note sources](reference/note-sources.md): uploads, text extraction, web research.
- [Live editing](reference/live-editing.md): sessions, changes, limits, recovery.
- [Live editing API](reference/live-editing-api.md): events, shapes, endpoints, errors.
- [Stored data](reference/stored-data.md): what the server and the browser keep.
- [Steer notes](reference/live-steer.md): delivery to a running agent.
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

- [Contributing](../CONTRIBUTING.md): setup, tests, writing rules and pull requests.
- [Guidance for AI agents](../AGENTS.md): rules and where to look.
- [Design style](ux/taste.md): how every screen must look.
- [User journeys](../frontend/journeys): plain-language tests of the web app.
- [End-to-end tests](../e2e/README.md): the whole system in Docker.
- [GitHub App test](development/github-app-live-test.md): a manual check against GitHub.
- [Live editing internals](development/live-editing.md): source map, write path, fixture tests.

## Direction

Plans, not what works today.

- [Product brief](roadmap/product-brief.md): for whom Factory is, and why.
- [Roadmap](roadmap/roadmap.md): what comes next, and in which order.
- [Architecture](roadmap/architecture.md): a server and Workers you can throw away.
- [Comparison with other products](competitive-review.md): strengths, gaps and sources.

Designs that are not built, or only in part:

- [Agent access](roadmap/agent-access-design.md): one project memory for every agent.
- [Storage](roadmap/storage-design.md): nothing important lives only on a Worker.
- [A Kubernetes Pod per job](roadmap/kubernetes-execution-design.md)
- [Attempts and publishing](roadmap/attempt-workspace-provider-write-contract.md): isolate each attempt, publish from the Controller.
- [Worker recovery](roadmap/worker-recovery-cancellation-contract.md): prove that a lost run stopped.
- [Worker identity](roadmap/worker-identity-credential-contract.md): a credential for each Worker.
- [GitHub permissions per person](roadmap/credential-custody-design.md)
- [Evaluation before delivery](roadmap/dogfood-three-service-decision.md): an independent check of each change.
- [Job lifecycle](roadmap/rest-api-contract.md): later safeguards.
- [Issue follow-up](roadmap/rest-job-lifecycle.md): from intake to merge.
- [Managed hosting](roadmap/hosting-and-llm-model.md) and [fleet coordination](roadmap/fleet-manager-design.md)
- [PostgreSQL ownership](roadmap/postgresql-ownership-deployment-contract.md): a protocol that only tests use.
- [Rootless containers](roadmap/oci-sandbox-host-contract.md): an option nobody has chosen.

Old pages and short pointers: [execution modes](roadmap/execution-modes.md), [Controller and Workers](roadmap/factory-unit-mvp.md), [Docker sandbox](roadmap/docker-sandbox-execution.md), [live editing](roadmap/live-editing-contract.md), [tickets](roadmap/thread-model.md), [comments](roadmap/ticket-comments.md), [marketability, December 2026](marketability-evaluation.md), [maintainability scores, November 2026](maintainability/intuitiveness-scorecard.md).
