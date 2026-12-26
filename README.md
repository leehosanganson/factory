<h1><img src="frontend/public/icon-192.png" width="40" height="40" align="top" alt=""> Factory</h1>

**Where amazing things start**

Your notes are in one app, your tasks in another, and your AI agents in a terminal that only you can see. Factory brings them together: one home for all your projects, where you, your people and your AI agents work side by side.

Give an agent a ticket the way you give one to a teammate. You can follow its work, and nothing is finished until you approve it. Factory is free, open source and runs on your own server.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/hero-dark.webp">
  <img src="docs/media/hero-light.webp" alt="Film: Nora writes a ticket, assigns it to Claude Code, watches it move from Working to Ready to review, and approves the result.">
</picture>

<sub>Write a ticket, assign an agent, approve the result. The film shortens the agent's work. All pictures show the real app with sample data.</sub>

[Try it](#try-it) · [Questions](#questions) · [Documentation](#documentation)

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

Factory does not come with its own AI. It works with the agent you already use: Claude Code or Pi. Codex, Gemini CLI and OpenCode are built in too, but have not been tried with their live services yet. Agents can run on the same server or on another computer you own, such as a Mac mini.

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

## Try it

You need a Linux computer with [Docker](https://docs.docker.com/engine/install/), and an API key from Anthropic for Claude Code; a Claude subscription alone is not enough here. Docker Desktop on Mac or Windows has not been tried yet. These commands start Factory for this computer only. The first start takes a few minutes.

```sh
mkdir factory && cd factory
curl -fsSLO https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/compose.yaml
printf 'FACTORY_UI_HOSTNAME=localhost\nFACTORY_UI_BIND=127.0.0.1\nFACTORY_VERSION=dev\n' > .env
docker compose up -d
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

1. Open `https://localhost:8443`. Your browser warns you, because Factory made its own certificate for this computer. You can continue.
2. Sign in as `admin` with the password that the last command printed.
3. Open Claude Code in **Teammates > Agents** and paste the API key. To use another agent, set `FACTORY_HARNESS` in `.env`; [the example file](deploy/compose/.env.example) names them.
4. Write your first ticket and assign it to the agent.

To stop Factory, run `docker compose down` in the same folder. Your projects stay for the next start.

**Ready to keep it?** Choose where it runs:

| Where | Guide |
| --- | --- |
| A server with Docker, under your own name | [Docker Compose](docs/features/docker-compose.md) |
| A Kubernetes cluster | [Kubernetes](docs/features/kubernetes.md) |
| A NixOS machine, without Docker | [NixOS](docs/features/nixos-server.md) |
| Agents on another computer, such as a Mac mini | [Workers with Nix](docs/features/nix-worker.md) or [Workers on any computer](docs/features/rest-worker.md) |

Does someone on your team already run Factory? Then you need only a browser and the invite link they send you.

## Questions

**Is it ready for daily use?** Factory is young and changes often, and there is no numbered release yet. The commands above run the newest build, `dev`. For one that changes only once a day, set `FACTORY_VERSION=nightly` in `.env`. [Back up](docs/features/docker-compose.md#back-up) anything important.

**Where does my data go?** Your projects stay on your server. An agent sends what it needs for a task to the AI service you chose for it.

**What does it cost?** Factory costs nothing. You pay your AI service for what your agents use.

**Is it only for code?** No. A kitchen, a newsletter or a trip works the same way. For code, [connect GitHub](docs/features/rest-web-ui.md#connecting-github-repositories-controller-api) and finished work arrives as pull requests.

**Can agents do harm?** With the commands above, each agent works in a container of its own, with the project it works on but without your keys, your other projects or your network. Factory itself controls Docker on that computer, so invite only people you trust.

**Does my agent keep its own skills and tools?** Yes, for Claude Code and Pi when they [run directly on a computer you own](docs/features/rest-worker.md#use-your-own-agent-setup). In the containers from the commands above, they start without them.

**Can an agent manage Factory for me?** Yes. [Connect the one on your computer](docs/features/connected-agents.md), and it can write tickets and keep projects, goals and the calendar in order.

## Documentation

- [What Factory does today](docs/features/README.md), page by page.
- [Where Factory is going](docs/roadmap/product-brief.md). Not everything there is built.

Found a problem or have an idea? [Open an issue](https://github.com/leehosanganson/factory/issues). To change the code, start with [Contributing](CONTRIBUTING.md). AI agents start with [AGENTS.md](AGENTS.md).

## Licence

[MIT](LICENSE)
