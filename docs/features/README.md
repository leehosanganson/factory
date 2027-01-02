# Implemented features

Factory is a self-hosted web app for projects. People and agents share notes, tickets, goals and schedules. The Controller serves the API, keeps the work and assigns runs to Workers. A Worker runs an agent on its own computer and reports the result. See the [roadmap](../roadmap/roadmap.md) for proposals.

## Working in Factory

- [Your data](your-data.md) - see where your information goes and what stays after account removal.
- [Web app](rest-web-ui.md) - see a project as lists or a canvas, assign tickets to users or agents, review results and approve changes.
- [Notes](notebooks.md) - edit Markdown together, comment on a passage and keep or drop agent suggestions. See the [live editing protocol](../reference/live-editing-contract.md).
- [Tickets and runs](thread-model.md) and [ticket comments](ticket-comments.md) - plan work before starting an agent, [steer a run](../reference/live-steer.md) and discuss the result.
- [Goals](goals.md) and [calendar](calendar.md) - plan related tickets, set dates and see upcoming schedule runs.
- [Connect an agent](../guides/connected-agents.md) - let an agent on your computer work in Factory with your permissions.

## Install and run Factory

- [Start with Factory](start.md) - pick Docker, Kubernetes or NixOS and follow at most five steps.
- [Add a computer](../guides/add-a-computer.md) - let agents work on another computer, or directly on your Linux server.
- [REST job server](../reference/rest-server.md)
- [Run Factory with Docker Compose](docker-compose.md) - install from two files, behind your own reverse proxy or without one, update and back up.
- [Install a Factory server](../guides/server-install.md) - `factory install`: install, share, upgrade, roll back, back up and restore a separate Docker server.
- [Run Factory on NixOS](../guides/nixos-server.md) - one machine with HTTPS and PostgreSQL, without Docker, and Workers there or on other machines.
- [Run Factory on Kubernetes](kubernetes.md) - install, upgrade, back up and restore on your own cluster with Kustomize, also from your own GitOps repository.
- [Local Compose task board](compose-local-control-plane.md)
- [Back up and restore](../guides/compose-backup-restore.md) - save the checkout Compose stack in one private file and restore it.
- [Desktop launcher core](../guides/desktop-launcher.md) - `factory start`, `stop` and `status` for the Compose stack, without a terminal.
- [Optional three-service Compose stack](../reference/three-service-compose.md)
- [Factory Desktop](desktop-client.md) - connect to an existing Factory server from Linux or macOS

## Product evaluation

- [App marketability evaluation](../marketability-evaluation.md) - Playwright journeys, screenshot inspection, usability, and product-readiness scoring.

## Product pictures

- The pictures and films of the main README show the web app with the sample data in [`frontend/media/`](../../frontend/media/sample.ts), light and dark. Run `npm run media --prefix frontend` from the repository root to rebuild them and the share picture in [docs/media](../media/). See [Contributing](../../CONTRIBUTING.md#tests-and-documentation) for browser and ffmpeg requirements.

## Technical references

- [HTTP API](../openapi/rest-api-v1.json)
- [REST server configuration](rest-server-config.md)
- [REST server operations](rest-server-operations.md)
- [PostgreSQL store](../reference/postgres-store.md)
- [Experimental Worker-local A2A Pi adapter](../reference/a2a-pi.md) - opt-in A2A 1.0 protocol bridge with native Pi supervision.
- [REST worker processes](rest-worker.md) — reference of all Worker settings: standalone HTTP Worker API, its projects folder, and legacy direct-PostgreSQL Worker modes.
- [Standalone Workers with Nix](../guides/nix-worker.md) — flake package, NixOS and nix-darwin service modules for bare-metal Workers.
- [Docker sandbox and model gateway](docker-sandbox-execution.md) - how a configured Worker isolates an agent run.
- [REST job client](../reference/rest-client.md)
- [Supervised systemd deployment](../guides/rest-server-systemd.md)

## Optional integrations and intake

- [Autonomous GitHub issue poller](../reference/issue-poller.md)
- [GitHub issue webhook](../reference/github-issue-webhook.md)
- [GitHub issue intake ownership](../reference/intake-owner.md)
- [Manual GitHub App live-provider test](../development/github-app-live-test.md)

## Separate local CLI workflows

- [Primary Factory-to-Pi workflow](../guides/primary-workflow.md)
- [Implementation workflow](../reference/implementation.md)
- [Tidy workflow](../reference/tidy.md)
- [PR monitor](../reference/monitor.md)
- [Detached jobs](../reference/jobs.md)
- [Issue work intake and tracking](../reference/work.md)
