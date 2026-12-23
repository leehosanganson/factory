# Product brief: what makes Factory special

This brief is product direction, not a description of shipped behavior. Current behavior is in the [feature documentation](../features/README.md). It guides design choices and review rounds; when a feature idea does not make the promise below stronger, it waits.

## The promise

> Factory is an opinionated Obsidian with a strong Linear accent, made multi-player: people and AI agents work in the same pages and on the same board as one team — taking notes, running projects and building things together — on your own servers, and every agent change comes back for a person to approve.

## Where development focuses

Two capabilities come first. Other work waits unless it makes one of them stronger.

1. **Live editing.** Several people and agents edit one page at the same time, like a multi-player Markdown editor. Each person sees who is on the page and where they are typing, and sees an agent's work arrive live. Agent edits appear in the text as tracked changes, the way Word's edit mode shows them: inserted text underlined in the accent colour, removed text struck through in grey. A person keeps or drops each change, or all of them, and can keep typing around changes that still wait.
2. **Delegating to agents.** A person hands work to an agent the way they hand it to a teammate: from a selected passage or section of a page, or from a card on the board. The agent has a name and a status, shows on the page while it works, and returns its result as tracked changes in the page or as a pull request with checks. A person can send it back with a note.

## Who it is for

On 2026-12-21 the owner named two groups, **self-hosting hobbyists** who run the whole stack with Docker Compose, Kubernetes or bare metal, and **average users**, and asked for starting to be as easy as Discord. The owner then put the self-hosted version first: the first release has no managed service, and there may never be one unless there is demand (see [hosting and LLM model](hosting-and-llm-model.md)). This brief reads that as follows: until a managed service exists, average users reach Factory through an invite to someone's self-hosted server. So the host should be able to install Factory without a long setup, and an invited friend should open a link, choose a name, and be working with the team and its agents.

## Why the others are not this

| Product | What it is | What it lacks |
|---|---|---|
| Obsidian | A fast, private Markdown notes app on your own files. | Live editing with other people; agents as teammates; project tracking. |
| Linear | A fast, calm tracker for software teams. It can assign an issue to an outside agent. | Self-hosting; documents edited together; agents that do and check the work inside the product. |
| Notion AI | Shared pages and databases with an AI writer and agents. | Self-hosting; Markdown files you own; agent edits you approve change by change; checked code changes. |
| Orca, T3 Code | A cockpit for one developer running coding agents on a laptop. | A shared team space; notes and planning; review for non-developers. |

Assigning work to an agent on a board is not special by itself. The combination below is.

## What only Factory combines

No rival offers all of these together. Some are partly in place today; the rest is the direction this brief sets.

1. **Notes, projects and building in one place.** Pages are plain Markdown files you own, the board tracks the work, and code changes come back as pull requests, all in one "assign, watch, approve" flow.
2. **Multi-player with agents.** People and agents edit the same page live and appear on the same board as teammates.
3. **Your own servers.** Code, documents and model keys can stay on servers you run. The goal is for agents to run in locked-down sandboxes on your hardware.
4. **Any agent, no lock-in.** Claude Code, Codex, OpenCode, Gemini CLI and Pi can already run behind the same board, so you can change models without changing tools.
5. **Nothing changes without a person saying yes.** Every agent result should come back as a change to review — a pull request, or tracked changes inside a page — with how it was checked.

## The hero moment

Every screen serves one moment: "I assigned it, I watched it work, I approved it." A new user should reach that moment in their first session, on desktop or phone.

## Design principles

- **Opinionated.** One obvious way to do each thing, sensible defaults, few settings. The look follows Linear: calm, compact, keyboard-first, one indigo accent (see the taste rules in `docs/ux/taste.md` once they land).
- **The page is a document, not a form.** Pages read like a document and are always ready to type: no view and edit modes, Markdown marks hidden except where the cursor is.
- **Agents are teammates.** Each agent has a name, a face and a status. People assign work to an agent ("Assign to Research agent") the way they assign it to a person, and send it back when it is not right. Avoid magic or chatbot words such as "summon" or "Ask Factory".
- **No chatbot, and nothing to "ask".** On 2026-12-23 the owner said: "the product do not want any 'ask the agent' type or chatbot interface / feature". Factory has no chat window, no assistant panel, no question box for an agent and no "Ask the agent" button. People give an agent work through the work itself: they assign it a ticket, select a passage and say what should change, or leave a comment on the ticket. The answer is a result to approve, not a chat reply. When an agent needs a decision, its ticket shows [**Needs your answer**](../features/rest-web-ui.md) and a person settles it there. Agents still do things and comment on things, like any teammate: an agent named in a ticket comment [replies in that discussion](../features/ticket-comments.md#agent-replies). What the app must not have is a special "ask" action for people; the owner called it "an anti pattern to how ai gets integrated to the app" (2026-12-23).
- **Show, do not explain.** On 2026-12-23 the owner called a mock-up "a giant wall of text" and asked for more icons and "a 9.5/10 ui that expects human to use their brains to interpret the ui". Icons, faces, small pictures, position and movement carry the meaning, not sentences about how the screen works.
- **Show the work, calmly.** Agent work is visible where it happens — on the card, or live in the page as the agent types and as tracked changes — without alerts for every step.
- **Make trust visible.** The product, not only the docs, shows that work ran on your servers and was checked before you saw it.
- **One obvious next action per screen.** Secondary options sit behind Filter, Display or More. Light and dark themes, and phone layouts, are designed, not afterthoughts.
- **Review is the product.** Keep, Drop and Send back are first-class on every result, for each change and for all of them.

## What we stop doing

- Adding a feature only because one rival has it.
- Building any chat with an agent, or any feature whose main step is asking an agent a question.
- Adding settings or choices that do not help the hero moment (for example, an accent colour picker).
- Treating the phone as a smaller desktop instead of a place to approve and assign.

## How review rounds test it

Independent review rounds use the panel, rivals and criteria in the [competitive review council](../competitive-review.md#council-from-run-22). Live editing and delegating to agents carry the most weight. Besides scores, each reviewer answers two questions: "Can you say in one sentence what Factory does that the others do not?" and "Did you reach the hero moment, and how long did it take?" If reviewers cannot name the difference, the product has not yet made it visible.
