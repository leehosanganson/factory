# Product brief: what makes Factory special

Status: partly built (database notebooks, Worker project-memory copy, unified asset types, and personal productivity are still in progress). Last checked: 2 January 2027.

Product direction only; shipped behavior is in the [documentation index](../README.md). Features that do not strengthen the promise below wait.

## The promise

Motto (owner's exact words, sole tagline, used sparingly): **"Where great things start"**.

> Factory is the home of your projects. Notes, tickets, schedules and links to code live in one place, always live, and people and AI agents work on them as one team, on your own servers.

- **Replaces Obsidian for the owner.** Notes must be fast, Markdown-native, and owned as plain files.
- **Does not replace the code host.** GitHub, GitLab, and Bitbucket hold code and line-by-line review; Factory links to them.
- **Target audience.** Self-hosting hobbyists (Docker Compose, Kubernetes, NixOS, bare metal) come first, followed by average non-developer users who join a self-hosted server by invite link (easy start, comparable to Discord). No managed service in the first release; see [hosting and LLM model](hosting-and-llm-model.md).
- **Hero moment.** Every screen serves one loop in a user's first session on desktop or phone: **"I assigned it, I watched it work, I approved it."**

## Product model

- **Projects own all assets.** Notes, tickets, schedules, goals, files, and code links live inside a project, not in a separate notebooks area.
- **Fixed asset types, no user-created folders.** Opinionated flat structure; users find assets by type, links, and search. Proposed types: `note`, `decision`, `research`, `ticket`, `schedule`, `file`, `code`, `app` (how goals fit is open). Written pages store their type inside the Markdown file.
- **Canvas and list views.** A project opens in the user's preferred or last-used view: lists or a linked-asset canvas.
- **Notes are team memory.** People write them, agents read and add to them (including on code tickets). Security rule: an agent must never expose a private note to people who cannot open it.
- **Everything is live, with no side channels.** Concurrent editing in notes and live comments on tickets; no channels or message threads outside the note or ticket they belong to.
- **Agents are teammates, bring your own.** Assign, tag, and mention agents like people; [Workers](../features/rest-worker.md) run your own agents (Claude Code, Codex, OpenCode, Gemini CLI, Pi) on your servers with your chosen isolation mode. Local tools stay on the Worker, not in tickets.
- **Product-level results, human approval.** Finished tickets summarize what changed, report check results, and link to the pull request, app, or download. Every agent change requires human approval (Keep/Drop per note change; Approve/Send back per ticket result).

## Design principles

- **Opinionated and calm.** One obvious way per task, sensible defaults, few settings, keyboard-first, light/dark themes, and phone layouts designed for approving and assigning; see [style direction](../ux/taste.md).
- **Document, not form.** Always-editable Markdown pages with syntax hidden outside the cursor; no view/edit toggle.
- **No chatbot and no "ask the agent" action.** Owner's rule: no chat window, assistant panel, question box, or "Ask the agent" button. Users work with agents by assigning a ticket, selecting text to change, or commenting on a ticket; agents request decisions via **Needs your answer** and reply in ticket discussions when mentioned. Avoid chatbot terms such as "summon" or "Ask Factory".
- **Show, do not explain.** Carry meaning with icons, faces, thumbnails, layout, and motion rather than explanatory prose.
- **Calm, visible trust.** Show live progress and arriving suggestions without fake typing animations. Surface directly in the UI that work ran on the user's servers and passed checks.
- **One primary next action per screen.** Hide secondary controls behind Filter, Display, or More.

## Explicit non-goals

- Copying a rival's screen (such as a GitHub PR diff clone) or adding a feature solely because a rival has it.
- Line-by-line or file-by-file code review inside Factory.
- Channels, side threads, or any conversation detached from a note or ticket.
- Any chat interface or "ask the agent" workflow.
- Non-essential customization settings (such as accent-color pickers).
- Treating mobile as a shrunk desktop instead of an assign-and-approve surface.

## Evaluation

See [competitive review](../competitive-review.md#how-the-council-works-today) for rival comparisons and review-round criteria. Evaluate changes by whether they help people find context, follow work, reach the hero moment, and close other tools.
