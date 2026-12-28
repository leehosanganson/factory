# Implemented features

This index links to documentation for behavior in the current Factory CLI and REST service. It describes shipped behavior, not completion of the target Factory Worker MVP. See the [Factory Worker MVP](../roadmap/factory-unit-mvp.md) for target direction. The linked guides are the detailed references; this page does not repeat their descriptions.

## REST service and browser UI

- [REST job server](rest-server.md)
- [Run Factory with Docker Compose](docker-compose.md) - install from two files, behind your own reverse proxy or without one, update and back up.
- [Install a Factory server](server-install.md) - `factory install`: install, share, upgrade, roll back, back up and restore a separate Docker server.
- [Run Factory on NixOS](nixos-server.md) - one machine with HTTPS and PostgreSQL, without Docker, and Workers there or on other machines.
- [Run Factory on Kubernetes](kubernetes.md) - install, upgrade, back up and restore on your own cluster with Kustomize, also from your own GitOps repository.
- [Local Compose task board](compose-local-control-plane.md)
- [Back up and restore](compose-backup-restore.md) - save the checkout Compose stack in one private file and restore it.
- [Desktop launcher core](desktop-launcher.md) - `factory start`, `stop` and `status` for the Compose stack, without a terminal.
- [Optional three-service Compose stack](three-service-compose.md)
- [Factory Desktop](desktop-client.md) - connect to an existing Factory server from Linux or macOS
- [Embedded REST operator dashboard](rest-web-ui.md)
- [Ticket comments and timeline](ticket-comments.md)
- [Connect an agent to Factory](connected-agents.md) - let Claude or another agent on your computer manage tickets, projects, goals, schedules and notebooks for you.
- [Goals](goals.md) - named groups of related requests in one project, with progress and pull requests.
- [Calendar](calendar.md) - events, also repeating ones, with dated tickets and the coming runs of schedules, read as one range.

## Product evaluation

- [App marketability evaluation](../marketability-evaluation.md) - Playwright journeys, screenshot inspection, usability, and product-readiness scoring.

## Product pictures

- The pictures and films of the main README show the web app with the sample data in [`frontend/media/`](../../frontend/media/sample.ts), light and dark. Run `npm run media --prefix frontend` from the repository root to rebuild them and the share picture in [docs/media](../media/). See [Contributing](../../CONTRIBUTING.md#tests-and-documentation) for browser and ffmpeg requirements.

## Technical references

- [REST server configuration](rest-server-config.md)
- [REST server operations](rest-server-operations.md)
- [PostgreSQL store](postgres-store.md)
- [Experimental Worker-local A2A Pi adapter](a2a-pi.md) - opt-in A2A 1.0 protocol bridge with native Pi supervision.
- [REST worker processes](rest-worker.md) — standalone HTTP Worker API, its projects folder, and legacy direct-PostgreSQL Worker modes.
- [Standalone Workers with Nix](nix-worker.md) — flake package, NixOS and nix-darwin service modules for bare-metal Workers.
- [Notebooks](notebooks.md) — Markdown pages in a projects folder notebook, saved with conflict checks and kept in version control.
- [REST job client](rest-client.md)
- [Supervised systemd deployment](rest-server-systemd.md)

## Optional integrations and intake

- [Autonomous GitHub issue poller](issue-poller.md)
- [GitHub issue webhook](github-issue-webhook.md)
- [GitHub issue intake ownership](intake-owner.md)
- [Manual GitHub App live-provider test](github-app-live-test.md)

## Separate local CLI workflows

- [Primary Factory-to-Pi workflow](primary-workflow.md)
- [Implementation workflow](implementation.md)
- [Tidy workflow](tidy.md)
- [PR monitor](monitor.md)
- [Detached jobs](jobs.md)
- [Issue work intake and tracking](work.md)
