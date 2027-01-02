<h1><img src="frontend/public/icon-192.png" width="40" height="40" align="top" alt=""> Factory</h1>

**Where great things start**

Your notes are in one app, your tasks in another, and your AI agents in a terminal that only you can see. Factory brings them together: one home for all your projects, where you, your people and your AI agents work side by side.

Give an agent a ticket the way you give one to a teammate. Follow its work and review the result. Factory is free, open source and runs on your own server.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/hero-dark.webp">
  <img src="docs/media/hero-light.webp" alt="Film: Nora writes a ticket, assigns it to Claude Code, watches it move from Working to Ready to review, and approves the result.">
</picture>

<sub>Write a ticket, assign an agent, approve the result. The film shortens the agent's work. All pictures show the real app with sample data.</sub>

[Try it](#try-it) · [Questions](#questions) · [Documentation](#documentation)

## A home for every project

A kitchen, a newsletter, a shop or an app: see the notes, pictures and tickets together. Switch from a list to the canvas to see how they connect.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/canvas-dark.webp">
  <img src="docs/media/canvas-light.webp" alt="The canvas of the project Pottery studio: notes, a picture, a decision and a code folder as cards, with lines between the ones that belong together, and the open tickets below.">
</picture>

## Agents work like teammates

Assign a ticket to an agent to start work. Mention one in a comment to ask a question. The ticket keeps what counts as finished, what was made, the conversation and each result with its checks. Approve the work or send it back. Select a name to see what that person or agent is working on.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/ticket-dark.webp">
  <img src="docs/media/ticket-light.webp" alt="A ticket that is ready to review: a checklist with two of three success criteria done, the pull request and the note it made, a passed check, a question from Theo that Pi answers, and the buttons Send back and Approve wait for Nora.">
</picture>

## Notes are the team's memory

Write together on the same page. Highlight a sentence and tell an agent how to change it. See the new words before you keep them. You can restore an earlier version of the note.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/note-dark.webp">
  <img src="docs/media/note-light.webp" alt="Film: Theo types in a shared note while Nora highlights a sentence and tells Claude Code to make it warmer. The new words appear as a marked change, and Nora keeps it.">
</picture>

## Plan a goal together

Ask a teammate or an agent to plan a [goal](docs/features/goals.md). Pick the tickets you want from the agent's suggestions. Adding a ticket does not start work. The goal shows how much is done. Planning by an agent needs PostgreSQL, which the setup below includes.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/goal-dark.webp">
  <img src="docs/media/goal-light.webp" alt="For the goal Open the doors, Pi proposes three tickets. Nora selects Test the kiln and reads what to do before adding it.">
</picture>

## See what is coming

The calendar shows events, due dates and upcoming tasks. Schedule a task for an agent and each run gets its own ticket.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/calendar-dark.webp">
  <img src="docs/media/calendar-light.webp" alt="The calendar of May 2026 with a weekly team breakfast, a kiln delivery, two tickets with a due date, a trail walk over a weekend and a schedule that runs every Monday.">
</picture>

## Bring your own agent

Factory does not come with its own AI. Run Claude Code or Pi on your server or another computer you own, such as a Mac mini. Give each agent a name, a role and instructions on its own page. Codex, Gemini CLI and OpenCode are built in too, but have not been tried with their live services yet.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/assign-dark.webp">
  <img src="docs/media/assign-light.webp" alt="The list of who can take a ticket: the people Nora, Theo and Priya on one side, the agents Claude Code and Pi on the other.">
</picture>

## On your phone or iPad

Open Factory in your browser or [install it as an app](docs/features/rest-web-ui.md#install-the-web-app). It fits a phone and an iPad, upright or sideways. Answer a question, approve a result or write a ticket from anywhere that reaches your server.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/media/phone-dark.webp">
  <img src="docs/media/phone-light.webp" width="300" alt="The Board on a phone, with the tickets to do and two questions from agents that wait for an answer.">
</picture>

## Try it

You need a Linux computer with [Docker](https://docs.docker.com/engine/install/). For Claude Code, get an API key from Anthropic. A Claude subscription alone is not enough here. Docker Desktop on Mac or Windows has not been tried yet. These commands start Factory for this computer only. The first start takes a few minutes. If a command fails, for example because there is already a folder `factory`, the rest does not run. Run them as an ordinary user: as root, [change two numbers first](docs/features/start.md#docker).

```sh
mkdir factory && cd factory &&
curl -fsSLO https://raw.githubusercontent.com/leehosanganson/factory/main/deploy/compose/compose.yaml &&
printf 'FACTORY_UI_HOSTNAME=localhost\nFACTORY_UI_BIND=127.0.0.1\nFACTORY_VERSION=dev\n' > .env &&
printf 'FACTORY_UID=%s\nFACTORY_GID=%s\n' "$(id -u)" "$(id -g)" >> .env &&
docker compose up -d &&
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

1. Open `https://localhost:8443`. Your browser warns you, because Factory made its own certificate for this computer. You can continue.
2. Sign in as `admin` with the password that the last command printed.
3. In **Users > Agents**, open the Claude Code agent. Under **Model**, choose a model, enter your key when asked and select **Save and test**. To use another agent, set `FACTORY_HARNESS` in `.env` before starting. See [the example file](deploy/compose/.env.example).
4. Write your first ticket and assign it to the agent.

To stop Factory, run `docker compose down` in the same folder. Your projects stay for the next start.

**Ready to keep it?** [Start with Factory](docs/features/start.md) has the few steps for Docker, Kubernetes and NixOS, and for each computer you add. [Workers](workers/README.md) compares where your agents can run: the system, sandbox, agents and tools of each. Each setup also has its own full guide:

| Where | Guide |
| --- | --- |
| A server with Docker, under your own name | [Docker Compose](docs/features/docker-compose.md) |
| A Kubernetes cluster | [Kubernetes](docs/features/kubernetes.md) |
| A NixOS machine, without Docker | [NixOS](docs/guides/nixos-server.md) |
| Agents on another computer, such as a Mac mini | [Add a computer](docs/guides/add-a-computer.md) |

Does your team already run Factory? Ask for an invite link. Your team can also set up [sign-in with GitHub, Google or its own service](docs/features/rest-web-ui.md#sign-in-with-google-or-github).

## Questions

**Is it ready for daily use?** Factory is young and changes often, and there is no numbered release yet. The commands above run the newest build, `dev`. For one that changes only once a day, set `FACTORY_VERSION=nightly` in `.env`. [Back up](docs/features/docker-compose.md#back-up) anything important.

**Where does my data go?** Your server stores your projects. The computer running an agent gets a copy of the work. The agent sends task details to the AI service you chose.

**What does it cost?** Factory costs nothing. You pay your AI service for what your agents use, and for a server if you rent one.

**Is it only for code?** No. Plan a trip or write a newsletter without code. For code, [connect GitHub](docs/features/rest-web-ui.md#connecting-github-repositories-controller-api) to get pull requests. Git keeps earlier versions of the work. If GitHub refuses a change, you can try again without rerunning the agent. If a change cannot be sent or the work stops halfway, Factory tries to save a [private copy](docs/reference/publishing.md#private-copies) for you to download.

**Can agents do harm?** Yes. The setup above isolates each agent in a container, but Factory controls Docker. Invite only people you trust. Factory [checks for secrets](docs/reference/publishing.md#secret-check-before-sending) before sending changes to GitHub or GitLab. It can miss things and does not check ticket replies.

**Does my agent keep its own skills and tools?** Yes, for Claude Code and Pi when they [run directly on a computer you own](docs/reference/agent-adapters.md#use-your-own-agent-setup), without a sandbox. In a sandbox, or in the containers from the commands above, they start without them.

**Can an agent manage Factory for me?** Yes. [Connect the one on your computer](docs/guides/connected-agents.md), and it can write tickets and keep projects, goals and the calendar in order.

## Documentation

- [Documentation](docs/README.md): install, use, operate, reference and develop.
- [Where Factory is going](docs/roadmap/product-brief.md). Not everything there is built.

Found a problem or have an idea? [Open an issue](https://github.com/leehosanganson/factory/issues). To change the code, start with [Contributing](CONTRIBUTING.md). AI agents start with [AGENTS.md](AGENTS.md).

## Licence

[MIT](LICENSE). See [third-party licences](THIRD-PARTY-LICENSES.md) for the dashboard font.
