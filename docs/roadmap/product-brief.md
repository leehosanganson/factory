# Product brief: what makes Factory special

Status: partly built. Last checked: 2 January 2027.

Product direction, not shipped behavior: see the [documentation index](../README.md) for what works and the [roadmap](roadmap.md) for the order of work. An idea that does not strengthen the promise below waits. "The owner" marks the owner's decisions; "the agents" marks choices made by agents, which the owner may still change.

## The promise

Motto: **"Where great things start"**. The owner calls it "the core message of factory" and chose this wording on 2026-12-28. Use them exactly, as the only tagline, in few places. The agents read it as being about what people begin here, not about AI.

> Factory is the home of your projects. Notes, tickets, schedules and links to code live in one place, always live, and people and AI agents work on them as one team, on your own servers.

The owner's words on 2026-12-24: "I want one place to manage all of my projects", "an opinionated Obsidian with strong Linear", and "a layer to move both product and development together in one place for multiple users".

- **Replaces Obsidian for the owner.** The notes must be good enough for that.
- **Does not replace the code host.** GitHub, GitLab and Bitbucket hold the code and the review of its lines. Factory links to them.
- **Hero moment.** Every screen serves **"I assigned it, I watched it work, I approved it."** A new user reaches it in the first session, on desktop or phone.
- **Productivity first.** People decide what they want and run their days in Factory, as a process set up in sight and in mind. Agents then help them reach it.

## Who it is for

The owner named two groups on 2026-12-21: self-hosting hobbyists (Docker Compose, Kubernetes, bare metal) and average users. Starting must be as easy as on Discord. Self-hosting comes first. The first release has no managed service, and there may never be one; see [hosting and LLM model](hosting-and-llm-model.md).

The agents read this as follows: average users join someone's self-hosted server. The host installs Factory without a long setup. An invited friend opens a link, chooses a name and works with the team.

## What Factory combines

Assigning work to an agent on a board is not special by itself. This combination is the aim:

1. **Notes, projects and building in one place,** in one flow: assign, watch, approve.
2. **Shared work.** People edit a page together and keep or drop what agents propose.
3. **Your own servers,** with the [isolation mode](../reference/worker.md) you choose.
4. **Any agent, no lock-in.** Claude Code, Codex, OpenCode, Gemini CLI and Pi run behind the same board.
5. **Nothing changes without a person saying yes.** Every agent result comes back for approval, with how it was checked.

[Competitive review](../competitive-review.md#rivals) says what each rival lacks.

## Product model

- **A project is the home of its assets.** Notes, tickets, schedules, goals, files and code belong to a project. There is no separate notebooks area.
- **Fixed types, no folders to make** (owner, 2026-12-24). People find an asset by type, links and search. The agents proposed note, decision, research, ticket, schedule, file, code and app; the owner called them "good for now". How goals fit is open. A written page keeps its type in its own Markdown file (the agents' choice).
- **Canvas or lists.** The owner asked for a canvas that shows how assets are linked. A project opens in the view the person last used or prefers (owner, 2026-12-24).
- **Notes are the team's memory.** People write them. Agents add to them and can use them in every ticket of the project, also about code. Safety rule, chosen by the agents: never carry a private note to people who may not open it.
- **Everything is live, without side channels.** People see each other type in a note, and comments on a ticket should appear as they are written. The owner calls having no channels "a pattern we differentiate from others". What is said stays on its note or ticket.
- **Agents are teammates.** Each has a name, a face and a status. People assign, tag and mention an agent as they do a person, and send its work back. Admins set its responsibility, instructions and project access.
- **Bring your own agent.** The [Worker](../reference/worker.md) connects the programs you run. The program and its local tools belong on the Worker, not in a ticket.
- **Results at the level of the product** (owner, 2026-12-24). A finished ticket says what changed and whether the checks passed, and links to the app, the download or the pull request.
- **A person approves.** Approve and Send back are on every result; in a note, Keep and Drop work on each change.

## Design principles

- **Opinionated.** One obvious way for each thing, sensible defaults, few settings. The look follows Linear: calm, compact, keyboard-first, one blue accent. See the [style direction](../ux/taste.md).
- **The page is a document, not a form.** Always ready to type, with Markdown marks hidden except at the cursor.
- **No chatbot, and nothing to "ask"** (owner, 2026-12-23: "an anti pattern to how ai gets integrated to the app"). No chat window, assistant panel, question box or "Ask the agent" button. People assign a ticket, select text and say what should change, or comment on a ticket. An agent that needs a decision shows **Needs your answer**, and an agent named in a comment replies there. Avoid words such as "summon" or "Ask Factory".
- **Show, do not explain** (owner, 2026-12-23, about "a giant wall of text"). Icons, faces, pictures, position and movement carry the meaning.
- **Show the work, calmly.** Show real progress and suggestions when they arrive. Never simulate typing.
- **Work is never lost.** Work lives on a git branch of a code project, or in an asset with earlier versions. Overwriting or deleting without a way back is a defect. A download is a copy, not where the work lives.
- **Make trust visible.** The product itself shows that work ran on your servers, and which checks passed, failed or did not run.
- **One obvious next action per screen.** Other options sit behind Filter, Display or More. Light and dark themes and phone layouts are designed; the phone is a place to approve and assign, not a small desktop.

## What Factory will not do

- Copy a rival's screen, or add a feature only because a rival has it. The owner said the code review screen "feels like it's a GitHub PR review clone".
- Show code changes file by file or line by line.
- Have channels, message threads or any conversation that is not on a note or ticket.
- Have a chat with an agent, or a feature whose main step is asking an agent a question.
- Add settings that do not help the hero moment, such as an accent color picker.
- Manage a harness's own skills, tools and settings. The Worker runs each harness as its owner set it up. An agent is not its harness: Factory keeps the agent's name, instructions and compute, and agent settings may grow.

## Evaluation

The [review council](../competitive-review.md#how-the-council-works-today) tests this brief. One home, team memory, agents as teammates, live work and getting started weigh most. If reviewers cannot name what makes Factory different, the product has not made it visible yet.

Judge each change by whether it helps people find context, follow work and make a decision.
