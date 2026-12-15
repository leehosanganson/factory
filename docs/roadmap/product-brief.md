# Product brief: what makes Factory special

This brief is product direction, not a description of shipped behavior. Current behavior is in the [feature documentation](../features/README.md). It guides design choices and review rounds; when a feature idea does not make the promise below stronger, it waits.

## The promise

> Factory is your team's own workplace where AI agents are teammates: you assign them work on a board or in a page, they work in sandboxes on your servers, and everything comes back as a change you approve.

## Who it is for

The first audience is an enterprise that hosts its own tools: an operator runs Factory on company infrastructure, and the team uses it from a browser or phone. Hobbyists can run the same thing with Docker. Managed hosting may come later (see [hosting and LLM model](hosting-and-llm-model.md)).

## Why the others are not this

| Product | What it is | What it lacks |
|---|---|---|
| Orca, T3 Code | A cockpit for one developer running agents on their own laptop. | A shared team space; non-code work; review for non-developers. |
| Linear, Asana | A tracker for human work, with AI added. Linear can already assign an issue to an outside agent. | Self-hosting; agents that do and check the work inside the product; documents. |
| Notion AI, ChatGPT Projects | An assistant that writes for you in a page or a chat. | Checked work, code changes, approval before anything changes, self-hosting. |

Assigning work to an agent on a board is not special by itself. The combination below is.

## What only Factory combines

No rival offers all five together. Some are partly in place today; the rest is the direction this brief sets.

1. **Your own servers.** Code, documents and model keys stay inside the company. The goal is for agents to run in locked-down sandboxes on your hardware.
2. **Any agent, no lock-in.** Claude Code, Codex, OpenCode, Gemini CLI and Pi can already run behind the same board, so a company can change models without changing tools.
3. **Code and documents in one place.** The aim is one "assign, watch, approve" flow for both a pull request and a notebook page.
4. **Nothing changes without a person saying yes.** Every agent result should come back as a change to review — a pull request, or a suggestion inside a page — with how it was checked.
5. **A shared team space.** Teammates should see who owns each request and which agent is working on it.

## The hero moment

Every screen serves one moment: "I assigned it, I watched it work, I approved it." A new user should reach that moment in their first session, on desktop or phone.

## Design principles

- **Agents are teammates.** Each agent has a name, a face and a status. People assign work to an agent ("Assign to Research agent") the way they assign it to a person, and send it back when it is not right. Avoid magic or chatbot words such as "summon" or "Ask Factory".
- **Show the work, calmly.** Background agent work is visible where it happens — on the card, or as a soft highlight on the page part being changed — without alerts for every step.
- **Make trust visible.** The product, not only the docs, shows that work ran on your servers and was checked before you saw it.
- **One obvious next action per screen.** Secondary options sit behind Filter, Display or More. Light and dark themes, and phone layouts, are designed, not afterthoughts.
- **Review is the product.** Accept, Reject and Send back are first-class on every result.

## What we stop doing

- Adding a feature only because one rival has it.
- Adding settings or choices that do not help the hero moment (for example, an accent colour picker).
- Treating the phone as a smaller desktop instead of a place to approve and assign.

## How review rounds test it

Independent review rounds compare Factory with Orca, T3 Code, Linear, Asana, Notion AI and ChatGPT Projects. Besides scores, each reviewer answers two questions: "Can you say in one sentence what Factory does that the others do not?" and "Did you reach the hero moment, and how long did it take?" If reviewers cannot name the difference, the product has not yet made it visible.
