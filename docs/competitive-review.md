# Competitive review

Status: living benchmark (latest council run: Run 27, 2026-12-25, commit `16e5966`). Last checked: 2 January 2027.

Seven independent AI agents each play a user, try Factory, and say whether that user would move their projects here and close their tools of today. They are not surveyed customers. The [product brief](roadmap/product-brief.md) sets what they test.

## Latest verdict (Run 27)

**Verdict: no** (0 of 7 reviewers would move all projects). Average weighted scores (out of 10): **Factory 6.41**, Tools of today together 5.18, Notion 6.31 (5 seats), Linear 6.03 (6 seats). Pass bar: every reviewer says yes, zero blockers, and Factory beats both the reviewer's combined tools and every individually scored rival by at least **1.0**.

Per-criterion Factory averages: live 7.4, agents as teammates 7.3, craft 7.1, notes 6.6, moving work along 6.4, results 6.3, one home 6.0, getting started 5.7, team memory 5.6, own servers and any agent 5.0. All seven reached the hero moment on a pre-seeded copy (25s–2m); the self-hosting hobbyist failed on an empty server.

**Limits of this run.** Reviewers used Factory in a real browser, with example data and a scripted model. They did not use the rivals: those scores come from public pages and what the reviewer already knew. Two reviewers made a fresh install, and nobody tested sandboxing. Reviewers looked twice at what they first missed, which raised Factory's score by 0.1 to 0.5 for five of them.

## Rivals

The comparison that counts most is with the reviewer's tools of today, used together, such as Obsidian with Linear and GitHub. "Lacks" is the agents' reading of each product, not a tested fact.

| Rival | What it is | What it lacks compared with Factory |
| --- | --- | --- |
| **Obsidian** | Fast, private Markdown notes on your own files. Four of seven reviewers kept it or its Sync open. | Live editing with others, agents as teammates, project tracking |
| **Linear** | Fast, calm tracker for software teams; can assign an issue to an outside agent. All seven said Factory's Board looks like it. | Self-hosting, documents edited together, agents that do and check the work inside the product |
| **Notion AI** | Shared pages and databases with an AI writer and agents. Strongest rival in Run 27. | Self-hosting, Markdown files you own, code changes with checks |
| **Orca, T3 Code** | Cockpit for one developer with coding agents on a laptop. | A shared team space, notes and planning, review for non-developers |
| **[OpenBot](https://github.com/openbot-hub/openbot)** | Desktop app for a team of AI agents, through chats and shared channels. | Notes written together as the home of the work, work that starts from a ticket |
| **[Leafen](https://github.com/leafen-org/leafen)** | Free, self-hosted alternative to Notion, with apps for chat and files. An outside agent can connect. | Agents with their own name, tickets that start an agent with checks and approval, pull requests |

The owner added OpenBot and Leafen on 2027-01-01; no run has scored them. **Licence rule:** OpenBot is PolyForm Noncommercial and Leafen is AGPL-3.0. Use ideas only, never their code, pictures or exact screens.

## How the council works today

Run 27 used this set-up before the owner had confirmed it; the owner has since said it sounds fair. Only the owner changes the panel, criteria or weights, never to reach a verdict.

Reviewers did not build what they review and do not see each other's work. All get the same neutral evidence, use the real app, and name the tools they use today.

- **7 independent seats:** (1) Solo founder, (2) Obsidian power user, (3) Product manager, (4) Web/desktop developer, (5) Two non-developers sharing a plan, (6) Design & accessibility lead, (7) Self-hosting hobbyist running Compose/Kubernetes.
- **Comparison:** each seat scores its tools of today as one set, and at least two rivals, always Notion or Linear. Seat 4 scores Orca or T3 Code and may score OpenBot. Seats 2, 3 and 7 may score Leafen.
- **10 criteria (total weight 24):** One home (3), Team memory (3), Agents as teammates (3), Live (3), Getting started (3), Notes (2), Moving work along (2), Results (2), Craft (2), Own servers & any agent (1). Each is scored from 1 to 10 on evidence of shipped behavior; a claim without evidence counts as absent. The result is the sum of score × weight, divided by 24.
- **Choices that are not gaps:** the owner ruled out a chat window, channels, line-by-line code review and Obsidian import. Reviewers deduct no points only because one is absent. They say when one would stop them from moving, and the run records how many said so.
- **5 required questions:** (1) Would you move (and blockers)? (2) Which tools close vs stay open? (3) One-sentence differentiator? (4) Reached hero moment and time? (5) Does any screen feel like a copy?

## Remaining gaps from Run 27

Landed since Run 27 (unscored by a new council): showing notes given to an agent (#907), listing >6 projects in sidebar (#902), saving tested model on empty server (#909), in-note search (#906), and agent-name handoff in shared notes (#904).

Also reported in Run 27, and not yet judged again by a council:

- **Published release images** (5 reviewers; hobbyist blocker) — release workflow exists (`.github/workflows/images.yml`), publishing a release is an owner decision.
- **Richer result cards** (4 reviewers) — show changed files beside PR, save location, link to open app, and distinguish passed checks on failed runs.
- **Note version history** (3 reviewers) — distinguish versions and make diff view faster/clearer.
- **Permissions clarity** (4 / 3 reviewers) — explain admin-only schedules and default member-invite limits in UI.
- **Global search** (1 reviewer) — include requests and goals.

Scores of runs 1 to 26 (other rubrics, not comparable) and the detailed results of Run 27 are in Git history: `git show 0958c8e:docs/competitive-review.md`.
