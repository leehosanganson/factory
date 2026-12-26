<h1><img src="frontend/public/icon-192.png" width="40" height="40" align="top" alt=""> Factory</h1>

**Where amazing things start**

Factory is the home of all your projects: notes, tickets, schedules, goals, a calendar and links to code in one place. People and AI agents work there as one team, on a server you own.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/hero-dark.webp">
  <img src="docs/media/hero-light.webp" alt="Film: Nora writes a ticket, assigns it to Claude Code, watches it move from Working to Ready to review, and approves the result.">
</picture>

<sub>Write a ticket, assign an agent, approve the result. The agent's work is shortened in this film. All pictures show the real app with sample data.</sub>

[Quick start](#quick-start) · [How it works](#how-it-works) · [Documentation](#documentation)

## A home for every project

A new kitchen, a newsletter, a shop, an app: everything about a project stays together, and the canvas shows how it connects. Open the same project as lists when you prefer them.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/canvas-dark.webp">
  <img src="docs/media/canvas-light.webp" alt="The canvas of the project Pottery studio: notes, a picture, a decision and a code folder as cards, with lines between the ones that belong together, and the open tickets below.">
</picture>

## Agents work like teammates

Assign a ticket to an agent, or mention one in a comment. What it did, how it was checked and what everyone said stand in one thread, and you approve the result or send it back.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/ticket-dark.webp">
  <img src="docs/media/ticket-light.webp" alt="A ticket that is ready to review: Claude Code says what it changed, the check passed, Theo asks Pi a question and gets a reply, and the buttons Send back and Approve wait for Nora.">
</picture>

## Notes are the team's memory

Write together on the same live page, and give agents the notes they need for their work. Highlight a sentence and tell an agent what to do with it: you see the change before you keep it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/note-dark.webp">
  <img src="docs/media/note-light.webp" alt="Film: Theo types in a shared note while Nora highlights a sentence and tells Claude Code to make it warmer. The new words appear as a marked change, and Nora keeps it.">
</picture>

## See what is coming

The calendar shows events, tickets with a date and the next runs of your schedules. A schedule repeats a task by itself, and a goal shows how far a group of tickets has come.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/calendar-dark.webp">
  <img src="docs/media/calendar-light.webp" alt="The calendar of May 2026 with a weekly team breakfast, a kiln delivery, two tickets with a due date, a trail walk over a weekend and a schedule that runs every Monday.">
</picture>

## Bring your own agent

A Worker is a small program on a computer you own that connects Factory to the coding agent you already use: Claude Code or Pi, and also Codex, Gemini CLI and OpenCode, which are less tested. Without a sandbox, [Claude Code and Pi work with your own skills and tools](docs/features/rest-worker.md#use-your-own-agent-setup), which stay on that computer and stay yours.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/assign-dark.webp">
  <img src="docs/media/assign-light.webp" alt="The list of who can take a ticket: the people Nora, Theo and Priya on one side, the agents Claude Code and Pi on the other.">
</picture>

## Also on your phone

Open Factory in the browser of your phone, or [install it as an app](docs/features/rest-web-ui.md#install-the-web-app). Answer a question, approve a result or write a ticket from anywhere that reaches your server.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/phone-dark.webp">
  <img src="docs/media/phone-light.webp" width="300" alt="The Board on a phone, with the tickets to do and two questions from agents that wait for an answer.">
</picture>

## Quick start

Factory is young. There is no versioned release yet, so you run a build of the newest code: `dev` moves with every change that passes the checks, and `nightly` moves once a day.

You need Linux with Docker and Compose, and an API key for your agent, such as one from Anthropic for Claude Code. This starts Factory for this computer only:

```sh
mkdir factory && cd factory
curl -fsSLO https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/compose.yaml
curl -fsSL https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/.env.example \
  | sed 's/^FACTORY_UI_HOSTNAME=$/FACTORY_UI_HOSTNAME=localhost/' > .env
docker compose up -d
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

Open `https://localhost:8443`, accept the certificate that Factory made for itself, and sign in as `admin` with the password from the last command. Paste your key in **Settings > AI model**, and write your first ticket. You do not need GitHub to start; [connect it](docs/features/rest-web-ui.md#connecting-github-repositories-controller-api) when results should become pull requests.

Each agent runs in a container of its own, but the Worker controls Docker, so let in only people you trust. The [Docker Compose guide](docs/features/docker-compose.md) has your own host name, a reverse proxy, updates and backups.

| Where | Guide |
| --- | --- |
| Your own cluster | [Kubernetes](docs/features/kubernetes.md) |
| One machine without Docker | [NixOS](docs/features/nixos-server.md) |
| A Docker server with commands to upgrade, roll back and back up | [`factory install`](docs/features/server-install.md) |
| A checkout of this repository | [`make up`](docs/features/compose-local-control-plane.md) |
| Agents on another machine, such as a Mac mini | [Workers with Nix](docs/features/nix-worker.md), [any other Worker](docs/features/rest-worker.md) |

Does someone on your team already run Factory? Then you need only a browser and the invite link they send you.

## How it works

```text
Browser → Controller ↔ PostgreSQL
              ↕
           Workers → your coding agent
```

The **Controller** keeps the projects, tickets, schedules and results, and stores them in PostgreSQL. A **Worker** takes the work assigned to an agent, runs that agent on its own machine and sends the result back; you can run one Worker or several.

An agent can also manage Factory for you. [Connect the one on your computer](docs/features/connected-agents.md), and it can write tickets and keep projects, goals and the calendar in order.

## Documentation

- [All features](docs/features/README.md): what Factory does today, page by page.
- [Product brief](docs/roadmap/product-brief.md) and [roadmap](docs/roadmap/roadmap.md): where Factory is going. Not everything there is built.
- [Server operations](docs/features/rest-server-operations.md): the API, storage and recovery.
- [Factory's local CLI](docs/features/primary-workflow.md): a separate command, `factory implement`, that takes a code change through checks and review in a repository on your computer.

## Contributing

Read [Contributing](CONTRIBUTING.md) first. You need Go 1.26.12 or later and Node.js 24, on Linux or macOS.

```sh
make build  # writes ./bin/factory
make check  # every quick check
make test
make e2e    # browser tests against a throwaway stack; needs only Docker
```

Found a problem or have an idea? [Open an issue](https://github.com/leehosanganson/factory/issues).

## Licence

[MIT](LICENSE)
