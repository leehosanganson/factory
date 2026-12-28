# Product brief: what makes Factory special

This brief is product direction, not a description of shipped behavior. Current behavior is in the [feature documentation](../features/README.md). It guides design choices and review rounds; when a feature idea does not make the promise below stronger, it waits.

## The promise

**Motto: "Where great things start".** The owner calls the motto "the core message of factory" and chose this wording on 2026-12-28. The agents read it as being about what people begin here, not about AI. Use these exact words as the only tagline, in few places.

> Factory is the home of your projects. Notes, tickets, schedules and links to code live in one place, always live, and people and AI agents work on them as one team, on your own servers.

On 2026-12-24 the owner put it this way: "I want one place to manage all of my projects", because "my resources are everywhere at the moment, Obsidian, Git, GitHub, Hermes jobs memory etc." It is still "an opinionated Obsidian with strong Linear", and "a layer to move both product and development together in one place for multiple users".

Two goals follow from this. **Factory replaces Obsidian for its owner**, so Factory's notes must be good enough to replace it. **Factory does not replace the place where code lives.** GitHub, GitLab and Bitbucket keep the code and the review of its lines, and Factory links to them.

## How it fits together

- **A project is the home of its assets.** Notes, tickets, schedules, goals, files and code all belong to a project. A person opens a project and sees them together. Notebooks are not a place of their own beside projects.
- **Every asset has a type, and there are no folders to make.** On 2026-12-24 the owner asked for "a bit more structure - or flatter hierarchy of assets instead of letting users to create directories / folders by their will", because "it's an opinionated product rather than a giant file reader". Factory fixes the types. People find an asset by its type, its links and search. The agents proposed these types, and on 2026-12-24 the owner said they sound "good for now": note, decision, research, ticket, schedule, file, code and app. A written page keeps its type in its own file (the agents' choice), so an agent and a download see it too. How goals fit into this list is open.
- **A project can be seen as a canvas.** Its assets lie on an open surface, with lines between the ones that are linked. The owner asked for this view on 2026-12-24, to "see how things are linked together". A project opens in the view the person last used or prefers, canvas or lists, as the owner decided on 2026-12-24.
- **Notes are the team's memory.** People write them, agents add to them, and every agent that works in a project can use that project's notes, also when its ticket is about code. An agent must not carry a private note to people who may not open it (a safety rule chosen by the agents, not by the owner).
- **Everything is live.** A note or a ticket is always open to everyone who may see it. People see each other type in a note, and comments on a ticket should appear as they are written. There are no channels, message threads or conversations beside the work, which the owner calls "a pattern we differentiate from others". What people and agents say stays on the note or ticket it is about, so the next person or agent finds it there.
- **Agents are teammates.** People assign, tag and mention an agent as they do a person. It answers and shows its work in the same place, where everyone can see it.
- **Bring your own agent.** On 2026-12-26 the owner described Factory as "a productivity app that seamlessly add AI agents just like another human teammates", with the Worker as "a thin layer of interfaces and adapters to help with bringing in harnesses like claude and pi". Factory manages the agent at the front of a Worker: its name, the projects it may open, its tickets and its results. The agent's skills, sub-agents, tools, instructions and memory belong to the person who runs the Worker, and Factory has no screens for them. In a managed service, whoever runs the service could curate that setup. For Claude Code and Pi on a Worker without a sandbox this is [shipped](../features/rest-worker.md#use-your-own-agent-setup). In a sandbox the owner's setup is still left out, and so it is for Codex, OpenCode and Gemini CLI.
- **Results stay at the level of the product.** A finished ticket says in a few words what changed, shows whether the checks passed, and links onward: open the app, download it, or see the pull request. Factory does not show code line by line, because that belongs to the code host and because many projects are not web pages.

## Where development focuses

Other work waits unless it makes one of these stronger. The agents proposed this order on 2026-12-24 from the owner's direction.

1. **Notes that agents can use.** An agent gets its project's notes with every ticket.
2. **Notes good enough to replace Obsidian.** Pictures in notes, types and links to keep many notes in order, free choice of names, and comments. There is no import feature for Obsidian: the owner said on 2026-12-24 "i don't need an import feature for obsidian".
3. **The project page.** One page shows all of a project's assets, as a canvas and as lists by type, and replaces the separate Notebooks section.
4. **Live everywhere.** Live editing of notes is in place; ticket comments and comments on notes become live too. Agent edits in a note appear as tracked changes that a person keeps or drops.
5. **Simple results.** The file by file view of code changes goes, and links take its place.

## Who it is for

On 2026-12-21 the owner named two groups, **self-hosting hobbyists** who run the whole stack with Docker Compose, Kubernetes or bare metal, and **average users**, and asked for starting to be as easy as Discord. The owner then put the self-hosted version first: the first release has no managed service, and there may never be one unless there is demand (see [hosting and LLM model](hosting-and-llm-model.md)). This brief reads that as follows: until a managed service exists, average users reach Factory through an invite to someone's self-hosted server. So the host should be able to install Factory without a long setup, and an invited friend should open a link, choose a name, and be working with the team and its agents.

## Why the others are not this

| Product | What it is | What it lacks |
|---|---|---|
| Obsidian | A fast, private Markdown notes app on your own files. | Live editing with other people; agents as teammates; project tracking. Factory should replace it for its owner. |
| Linear | A fast, calm tracker for software teams. It can assign an issue to an outside agent. | Self-hosting; documents edited together; agents that do and check the work inside the product. |
| Notion AI | Shared pages and databases with an AI writer and agents. | Self-hosting; Markdown files you own; agent edits you approve change by change; checked code changes. |
| Orca, T3 Code | A cockpit for one developer running coding agents on a laptop. | A shared team space; notes and planning; review for non-developers. |

Assigning work to an agent on a board is not special by itself. The combination below is.

## What only Factory combines

No rival offers all of these together. Some are partly in place today; the rest is the direction this brief sets.

1. **Notes, projects and building in one place.** Pages are plain Markdown files you own, the board tracks the work, and code changes come back as links to pull requests, all in one "assign, watch, approve" flow.
2. **Multi-player with agents.** People and agents edit the same page live and appear on the same board as teammates. They share one memory, the project's notes.
3. **Your own servers.** Code, documents and model keys can stay on servers you run. The goal is for agents to run in locked-down sandboxes on your hardware.
4. **Any agent, no lock-in.** Claude Code, Codex, OpenCode, Gemini CLI and Pi can already run behind the same board, so you can change models without changing tools.
5. **Nothing changes without a person saying yes.** Every agent result comes back for a person to approve, with how it was checked: tracked changes inside a note, or a short result with a link to the pull request, the app or a download.

## The hero moment

Every screen serves one moment: "I assigned it, I watched it work, I approved it." A new user should reach that moment in their first session, on desktop or phone.

## Design principles

- **Opinionated.** One obvious way to do each thing, sensible defaults, few settings. The look follows Linear: calm, compact, keyboard-first, one blue accent (see the taste rules in `docs/ux/taste.md` once they land).
- **The page is a document, not a form.** Pages read like a document and are always ready to type: no view and edit modes, Markdown marks hidden except where the cursor is.
- **Agents are teammates.** Each agent has a name, a face and a status. People assign work to an agent ("Assign to Research agent") the way they assign it to a person, and send it back when it is not right. Avoid magic or chatbot words such as "summon" or "Ask Factory".
- **No chatbot, and nothing to "ask".** On 2026-12-23 the owner said: "the product do not want any 'ask the agent' type or chatbot interface / feature". Factory has no chat window, no assistant panel, no question box for an agent and no "Ask the agent" button. People give an agent work through the work itself: they assign it a ticket, select a passage and say what should change, or leave a comment on the ticket. The answer is a result to approve, not a chat reply. When an agent needs a decision, its ticket shows [**Needs your answer**](../features/rest-web-ui.md) and a person settles it there. Agents still do things and comment on things, like any teammate: an agent named in a ticket comment [replies in that discussion](../features/ticket-comments.md#agent-replies). What the app must not have is a special "ask" action for people; the owner called it "an anti pattern to how ai gets integrated to the app" (2026-12-23).
- **Show, do not explain.** On 2026-12-23 the owner called a mock-up "a giant wall of text" and asked for more icons and "a 9.5/10 ui that expects human to use their brains to interpret the ui". Icons, faces, small pictures, position and movement carry the meaning, not sentences about how the screen works.
- **Show the work, calmly.** Agent work is visible where it happens — on the card, or live in the page as the agent types and as tracked changes — without alerts for every step.
- **Make trust visible.** The product, not only the docs, shows that work ran on your servers and was checked before you saw it.
- **One obvious next action per screen.** Secondary options sit behind Filter, Display or More. Light and dark themes, and phone layouts, are designed, not afterthoughts.
- **A person approves, at the right level.** Approve and Send back are on every result. In a note, Keep and Drop work on each change. For code, a person judges the result, and the lines are reviewed on the code host.

## What we stop doing

- Adding a feature only because one rival has it, or copying a rival's screen. On 2026-12-24 the owner said of the code review screen that it "feels like it's a GitHub PR review clone" and that "we're making it look like a mixture of lots of things".
- Showing code changes file by file or line by line.
- Building channels, message threads or any conversation that is not on a note or a ticket.
- Building any chat with an agent, or any feature whose main step is asking an agent a question.
- Adding settings or choices that do not help the hero moment (for example, an accent colour picker).
- Treating the phone as a smaller desktop instead of a place to approve and assign.

## How review rounds test it

Independent review rounds use the panel, criteria and questions in the [competitive review council](../competitive-review.md#how-the-council-works-today), which follow this brief. One home, team memory, agents as teammates, live work and getting started carry the most weight. Each reviewer compares Factory with the set of tools they use today, and answers whether they would move their projects here, which tools they could close, what Factory does that the others do not, whether they reached the hero moment, and whether any screen feels like a copy. If reviewers cannot name the difference, the product has not yet made it visible.
