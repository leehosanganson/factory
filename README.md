# Factory

Factory lets you hand work to an AI agent from your browser and get back a result you can check. You describe a change in plain words, such as a fix to your code, an update to your website, or research for your notes. Factory runs a coding agent on it, checks the result, and shows you what changed and how it was checked. You then keep the result or send it back with a reply. It runs on your own computer or server, with the AI service you choose.

- **Tickets:** write one in plain words, reply in its thread, and get an alert on your phone when it finishes. Schedules repeat a ticket, and a GitHub issue with a chosen label can become one.
- **Results:** each finished ticket says what changed and how it was checked. With GitHub connected it opens a pull request; without GitHub it is saved as a branch in a projects-folder project, or offered as a download of the changed files for a linked public repository. Read documents and preview downloadable web pages in the ticket. Review code on the host or in the download.
- **Notes:** keep plans and research as pages, hand any part of a page to an agent, and review the changes before they are saved.
- **Goals:** group related tickets and see their progress together.

## Quick start

### For teammates

If someone on your team already runs Factory, you need only a browser. Open the address your admin gives you, sign in with the account they made for you, and install Factory from the browser: choose **Install Factory** on the sign-in screen or in the top bar when your browser offers it, or on iPhone and iPad tap Share, then Add to Home Screen. The AI agent runs on your team's Factory server, not on your device. See [Install the web app](docs/features/rest-web-ui.md#install-the-web-app).

Prefer a separate window? [Factory Desktop](docs/features/desktop-client.md) connects to the same server. Linux builds are tested; macOS builds are not yet.

### For the person who runs the server

You already run containers? Pick one. No images are published yet, so [build them](docs/features/docker-compose.md#build-the-images) first.

- **[Docker Compose](docs/features/docker-compose.md):** copy [`compose.yaml`](deploy/compose/compose.yaml) and [`.env.example`](deploy/compose/.env.example) into a folder, save the second as `.env`, set your host name in it, and run `docker compose up -d`. It works behind your own reverse proxy.
- **[Kubernetes](docs/features/kubernetes.md):** copy one folder, fill in a few values, and run `kubectl apply -k .`. It works from your own GitOps repository, with your own Secrets.

Other ways: [`factory install`](docs/features/server-install.md#install-with-the-factory-binary) for a server with its own upgrade, rollback and backup commands, [NixOS](docs/features/nixos-server.md) without Docker, or a checkout, as below.

#### From a checkout

You need Docker with the Compose plugin, `make`, and an Anthropic API key for [Claude Code](https://docs.anthropic.com/en/docs/claude-code).

```sh
make up
```

Each task's coding agent runs in its own Docker sandbox, with the Anthropic API key that you paste into **AI model settings** in the browser; your Claude Code login is not used there. `make up SANDBOX=off` runs agents inside the Worker instead, where Claude Code uses your login from `~/.claude/.credentials.json`. Only Docker on Linux was tested with the sandbox. To use [Pi](https://github.com/badlogic/pi-mono) instead, run `make up HARNESS=pi PI_DIR=~/.pi/agent`. To use the [Gemini CLI](https://github.com/google-gemini/gemini-cli), run `make up HARNESS=gemini` and paste a Google AI Studio API key into **AI model settings**; Gemini has been tested only against a fake model. To use [OpenAI Codex](https://github.com/openai/codex), run `make up HARNESS=codex` and paste an OpenAI API key (created at platform.openai.com) into **AI model settings**; Codex has been tested only against a fake model, not the live OpenAI API. To use [OpenCode](https://opencode.ai), run `make up HARNESS=opencode` and paste an Anthropic or OpenAI API key into **AI model settings**; OpenCode has been tested only against a fake model, not the live APIs.

Open the printed address (default `https://localhost:8443/ui`) and accept the local certificate. On Linux, Factory opens straight away: browsers on this computer need no password, so other people and programs on this computer can use it too; on a shared computer, set `FACTORY_SIGN_IN=required`. On Docker Desktop (macOS, Windows), or when you set `FACTORY_SIGN_IN=required`, you create an account first; no token or terminal step is needed. Then choose a model in **AI model settings** and queue your first task on the board. GitHub is not required. `make down` stops the stack and keeps its data.

Assign work to an agent: it runs on your own servers, and nothing changes until you approve it. An empty Board shows the way a request goes: Todo, Working, Ready to review, Done. On first run, **Get started** on the Board leads you to an AI model and your first project. Open **Drafts (N)** to see saved drafts.

The [local Compose guide](docs/features/compose-local-control-plane.md) explains what `make up` creates, how to point the Worker at your own repository, and the everyday commands.

## How it works

The browser talks to a **Controller**, which keeps Threads, Jobs, schedules, Workers, and outcomes, and stores durable state in PostgreSQL. Separate **Workers** run assigned Jobs with their locally configured coding agent (the harness).

```text
Browser → Controller ↔ PostgreSQL
                    ↕
                  Workers → configured harness
```

## Run Factory's local CLI

Factory also contains a separate local developer CLI for agent-assisted repository workflows. This is not the target user-facing workflow for the Controller/Worker MVP. To use the existing CLI, install and configure its agent (Pi by default), then run from a named branch in the repository you want to change:

```sh
factory doctor
factory implement "Add input validation; test empty and malformed values"
```

The CLI can run requirements, implementation, review, documentation, and configured checks in a separate worktree. Depending on configuration, it can commit, push, and open a pull request. A pull request is a human-review handoff, not proof of correctness or permission to merge. See the [primary workflow guide](docs/features/primary-workflow.md) for setup and current behavior.

## Build and test

Factory is a Go CLI. Go 1.26.12 or later and Node.js 24 (for the dashboard) are required; Linux and macOS are supported.

```sh
make build
make test
make vet
make lint  # staticcheck, pinned in the Makefile
make frontend-check  # dashboard lint (ESLint), type checks and build
make e2e   # browser tests against a disposable Compose stack with a fake model
```

The binary is written to `./bin/factory`. `make e2e` needs only Docker; see [the end-to-end suite](e2e/README.md). See [Contributing](CONTRIBUTING.md).

## Documentation

- [Three-service architecture and Factory dogfood decision](docs/roadmap/dogfood-three-service-decision.md) — target Kanban/spec workflow, A2A harness visibility, and opt-in independent-review/CI merge policy; not shipped behavior.

- [Factory Worker MVP](docs/roadmap/factory-unit-mvp.md) — target product, architecture, and scope.
- [Local Compose setup](docs/features/compose-local-control-plane.md) — start, first task, everyday commands.
- [NixOS server](docs/features/nixos-server.md) — run the whole server on one machine without Docker.
- [Docker Compose](docs/features/docker-compose.md) — install from two files.
- [Kubernetes](docs/features/kubernetes.md) — install on your own cluster with Kustomize.
- [Operator dashboard](docs/features/rest-web-ui.md) — browser Job inspection and read-only recovery visibility.
- [REST server operations](docs/features/rest-server-operations.md) — current API, persistence, and recovery behavior.
- [Implemented features](docs/features/README.md) — index of current CLI and service capabilities.
- [Roadmap](docs/roadmap/roadmap.md) — short index separating current behavior from target direction.
