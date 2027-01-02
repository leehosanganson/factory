# Agent guidance

This file is for AI agents. People who want to know or try Factory read the [README](README.md).

Factory is a self-hosted home for all of someone's projects, where people and AI agents work as one team. A Controller keeps the projects, tickets, notes and schedules in a database and serves the web app. Workers run the agents on their own compute and send the results back.

## Where to look

Read only what your task needs.

| You want to know | Read |
| --- | --- |
| What Factory is for, for whom, and what it will not do | [Product brief](docs/roadmap/product-brief.md) |
| What works today | [Documentation index](docs/README.md), then the page of your subject |
| What is planned; not proof that it exists | [Roadmap](docs/roadmap/roadmap.md) |
| How each screen behaves | The page of that screen under [Use](docs/README.md#use) or [Operate](docs/README.md#operate); rules for building one: [Web app code](docs/development/web-app.md#shared-screen-behavior) |
| How people use Factory, step by step | [User journeys](frontend/journeys), as plain-language `.feature` files that run as tests |
| How a screen must look | [Style direction](docs/ux/taste.md) and the [UI design skill](.agents/skills/ui-design/SKILL.md) |
| The HTTP API | [OpenAPI file](docs/openapi/rest-api-v1.json); rules of [tickets](docs/reference/ticket-api.md) and [jobs](docs/reference/job-api.md) |
| How to manage tickets, projects and goals for someone | [Connect an agent](docs/guides/connected-agents.md) |
| How to start with Factory: install a server, then add compute | [Start with Factory](docs/guides/start.md), then [Add compute](docs/guides/add-compute.md) |
| How to change or update a server | [Docker Compose](docs/guides/docker-compose.md), [Kubernetes](docs/guides/kubernetes.md), [NixOS](docs/guides/nixos-server.md) |
| How to upgrade a Worker, or go back | [Upgrade a Worker](docs/guides/worker-upgrade.md) |
| Which Workers there are, and what is in each | [Workers](workers/README.md), then the [contract](workers/CONTRACT.md) between a Worker and the server |
| The settings of a Worker and its agents | [Worker reference](docs/reference/worker.md), [Workers with Nix](docs/guides/nix-worker.md) |
| What uses a function, before you change it | `make code-users NAME=…` (refresh after edits with `make code-map`): see [Who uses a function](docs/development/checks.md#who-uses-a-function) |
| How to change the code and open a pull request | [Contributing](CONTRIBUTING.md), then the rules below |

When something does not work:

| Problem | Read |
| --- | --- |
| The server does not start | [If it does not start](docs/guides/docker-compose.md#if-it-does-not-start) with Docker, or [If something is wrong](docs/guides/kubernetes.md#if-something-is-wrong) on a cluster |
| The server runs, but says it is not ready | [Health and readiness](docs/reference/server-health.md#health-and-readiness) |
| Sign-in fails, or the page names a wrong address or proxy | [Behind your reverse proxy](docs/guides/docker-compose.md#behind-your-reverse-proxy), or for a cluster [If something is wrong](docs/guides/kubernetes.md#if-something-is-wrong) |
| An agent is not ready or cannot sign in | [Keys for the service](docs/guides/agent-keys.md) |
| The Worker stops with `host sandbox is not ready` | [Turn on the host sandbox](docs/guides/host-sandbox.md) |
| Work stopped halfway | [Restart and interrupted work](docs/guides/interrupted-work.md) |
| A project's check failed | [What a check printed](docs/reference/project-checks.md#what-a-check-printed) |
| Data must come back from a copy | The restore part of the guide for [Docker Compose](docs/guides/docker-compose.md#restore), [a checkout stack](docs/guides/compose-backup-restore.md#restore), [Kubernetes](docs/guides/kubernetes-backup.md#restore) or [NixOS](docs/guides/nixos-backup.md#restore) |
| Something looks like a bug in Factory | [Open issues](https://github.com/leehosanganson/factory/issues) |

Never print or copy passwords, keys or tokens while you look for a cause. If a page and the code disagree, the code is right: correct the page in the same change. Replace or shorten; do not append. Follow the [writing rules](CONTRIBUTING.md#writing-documentation).

## Working in this repository

- Before substantive changes, read the feature's page from the map above and the nearby code.
- Preserve user changes. Keep changes focused, avoid speculative abstractions/dependencies, and do not reformat or alter unrelated files.
- Keep auxiliary scripts few and small. Prefer existing Make targets or short shell commands for orchestration. Do not build a parallel setup or operational framework in Python or Bash; substantial reusable behavior belongs in a deliberately scoped Factory feature with behavioral tests. Keep necessary test fixtures distinct from product functionality.
- Implement changes directly by default. Use Factory's [`implement` workflow](.agents/skills/factory/SKILL.md) only when requested. If already inside an active Factory workflow, continue there rather than starting a nested Factory workflow. Use a focused direct edit for small isolated fixes, questions, research, and review-only work; consult the skill for `tidy` and `monitor` limits.
- For a feature, follow [Making a feature](CONTRIBUTING.md#making-a-feature) through the authorized stopping point. Keep one requirement-to-evidence record in the task, issue or PR. Resume at the first missing or stale result. These rules apply to the main agent and its contributors even outside a Factory run.
- Before you change what people see or do in the web app, its design must be written down in an issue, or for a small change in the plan: see [Issues](CONTRIBUTING.md#issues). When writing a pull request, follow [Pull requests](CONTRIBUTING.md#pull-requests) and use the single **End-to-end test evidence** table. Every requirement then needs [proof in the pull request](CONTRIBUTING.md#pull-requests) and [a test that stays](CONTRIBUTING.md#every-requirement-keeps-a-test), or the reason why no test can check it.
- Clarify user goals, constraints, and acceptance criteria before consequential choices. Keep the user in control; request explicit approval for proposed usability fixes before implementation. Approval gates are opt-in unless requested.
- Treat successful agent exit as process success, not an independent correctness verdict. Inspect the resulting diff and run relevant checks.
- Commit authorship/co-authorship must identify human contributors only. Never set an agent/tool as author or committer and never add agent `Co-authored-by` trailers; Factory assistance is not authorship.
- Do not make changes in `main` branch directly, start a feature branch ideally with a worktree and raise a PR against `main`.

## Positive feedback loop

Use Factory to build Factory: make regular, focused usability audits with a local development build, not only in response to user reports. Run `make build`, then exercise `./bin/factory` through realistic workflows. Record reproducible product friction as a focused [GitHub issue](https://github.com/leehosanganson/factory/issues), separating user reports from verified observations and capturing reproduction steps, impact, evidence, and current status. Reuse existing issues where appropriate; do not create one issue per observation or duplicate completed work. Propose one bounded issue at a time with a desired outcome and acceptance criteria; get explicit user approval before fixing it. Approval in the current conversation is sufficient; do not require a second approval in the CLI. If already in an active Factory run, do not nest another workflow. After approval, inspect the diff, run relevant Make targets, rebuild and validate with `./bin/factory`, then update the relevant GitHub issue. Keep audits focused; do not treat `./bin/factory` as a versioned artifact.

At the end of each task, record concise session feedback in the relevant PR or task notes. Note what worked or caused friction, including bad surprises, and concrete ideas for improvement. Keep observations factual, distinguish them from user-reported findings, and do not infer causes without evidence.

Actionable code-review findings belong in `docs/to-fix.md` only when a code review is requested or produced and that workflow applies. Usability audits do not go there.

## Coding and verification standards

- Match existing Go style and architecture; avoid unnecessary dependencies and unrelated refactors.
- Add behavioral tests for changed logic, and integration tests for user-facing behavior when feasible.
- Standing user authorization: run smoke tests whenever changes are made, including real-model tests using the existing Worker Pi provider/model and credentials; no separate per-run approval is needed. Keep runs bounded (five-minute job limit), use disposable fixtures and native Docker Compose, Bash, curl, and Make targets, verify the result, and clean up owned resources. Keep credentials private and existing stacks unchanged. This does not authorize GitHub writes, publication, production deployment, or unbounded automatic retries.
- Use the Makefile targets `make test`, `make vet`, and `make build` as relevant. `make fmt` formats Go files; pull request CI checks formatting and runs build, tests, and vet on Linux; macOS is tested only when a release tag is pushed, before the release is published.
- Do not stage, commit, push, or merge unless the user explicitly authorizes it.

## Repository structure

- `cmd/factory/` — CLI entry point and terminal-specific helpers.
- `internal/factory/` — CLI orchestration, detached local jobs, monitor, CLI-local issue work, and related local state.
- `internal/workflow/` — shared workflow implementation, configuration, execution/state, and embedded prompts.
- `internal/issue/` — provider-neutral issue snapshots and issue-tracker integrations; `internal/issue/poller/` admits issues to REST jobs.
- `internal/{api,client,jobs,provider,server,web,worker,workspace}/` — current REST service responsibilities, split by package. `internal/server/runtime/` starts the Controller; `internal/worker/runtime/` is what a Worker does on its own compute.
- `frontend/` — the web app (React and TypeScript), with its browser tests in `frontend/e2e/` and user journeys in `frontend/journeys/`.
- `desktop/` — the desktop client.
- `deploy/`, `nix/`, `packaging/` — Compose, Kubernetes and Nix setup, and packages.
- `e2e/` — tests of the whole system in Docker.
- `workers/` — descriptions of the Workers that Factory offers, which `internal/workerfolder` compares with the files and images.
- `.agents/skills/` — agent procedures and workflow guidance.
- `docs/README.md` — the index of all pages. `docs/guides/` holds steps, `docs/features/` what works today, `docs/reference/` exact values, `docs/development/` how to work on the code.
- `docs/ux/` — the style direction.
- GitHub Issues — categorized usability findings and actionable follow-up tracking.
- `docs/roadmap/` — future direction and design notes; aspirational items are not claims of current behavior.
- `.github/workflows/` — CI and release automation.

The project has a local REST job server and CLI. The server operator selects memory (the default), SQLite, or PostgreSQL persistence in strict server JSON; configured SQLite/PostgreSQL fails closed when unavailable. PostgreSQL can be shared by a workers-disabled API control plane and separately launched `factory worker` processes; all-in-one server workers remain the default, and there is no fleet coordinator. After listener readiness, the runtime logs the selected persistence backend; it does not expose database paths, DSN credentials, provider secrets, or API secrets. After restart, queued durable-store jobs resume; interrupted running jobs require operator investigation and are not replayed. When GitHub is configured, PR publication is required for job success. Explicit authenticated reconciliation is limited to eligible failed SQLite/PostgreSQL jobs with a persisted provider attempt and retained workspace; it only confirms provider state read-only and does not run the harness or write to the provider. Backup and portable recovery-bundle CLI commands remain SQLite-only. These are current server behaviors, distinct from the target contract's provider requirements. Do not describe a fleet coordinator, issue scheduler, generic arbitrary `run`, or chained jobs as implemented. Current behavior is in the [documentation](docs/README.md); intended product direction is in the [roadmap](docs/roadmap/roadmap.md) and [REST job contract](docs/roadmap/rest-api-contract.md).
