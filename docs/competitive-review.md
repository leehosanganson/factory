# Competitive review

Status: living benchmark (latest council run: Run 27, 2026-12-25, commit `16e5966`). Last checked: 2 January 2027.

Independent seven-seat review council evaluating whether users would move their projects to Factory and close existing tools, guided by the [product brief](roadmap/product-brief.md).

## Latest verdict (Run 27)

**Verdict: no** (0 of 7 reviewers would move all projects). Average weighted scores (out of 10): **Factory 6.41**, Tools of today together 5.18, Notion 6.31 (5 seats), Linear 6.03 (6 seats). Pass bar: every reviewer says yes, zero blockers, and Factory beats both the reviewer's combined tools and every individually scored rival by at least **1.0**.

Per-criterion Factory averages: live 7.4, agents as teammates 7.3, craft 7.1, notes 6.6, moving work along 6.4, results 6.3, one home 6.0, getting started 5.7, team memory 5.6, own servers and any agent 5.0. All seven reached the hero moment on a pre-seeded copy (25s–2m); the self-hosting hobbyist failed on an empty server.

## Rivals, advantages, and feature decisions

| Rival | What it does better | Features picked or refused (and why) |
| --- | --- | --- |
| **Tools of today together** (e.g. Obsidian + Linear + GitHub + chat) | Mature specialized tools; code stays on GitHub; no single-product migration risk. | **Picked:** single home uniting notes, tickets, schedules, files, and code links so users can close Linear/Notion/separate agent apps. **Refused:** replacing GitHub/GitLab for code hosting or line-by-line diff review (owner decision: stay at product-result level). |
| **Obsidian** (core, Sync, Publish) | Fast local Markdown editor, mature file/vault workflows, local sync without running a server (4 of 7 kept it open). | **Picked:** plain Markdown files users own, fast editor, backlinks/canvas, file history, in-note search (#906). **Refused:** Obsidian vault importer (owner decision: not a gap). |
| **Linear** | Calm, fast, keyboard-first software tracker; polished board UX (6.03 avg; all 7 said Factory's board resembles Linear). | **Picked:** compact, keyboard-first workflow, clear ticket ownership, due dates, goals. **Refused:** SaaS-only lock-in and copying Linear screens wholesale (board must develop Factory's own identity). |
| **Notion** (with Notion AI) | Strongest single rival (6.31 avg, 0.1 behind Factory); mature docs + databases + collaboration + onboarding. | **Picked:** live collaborative editing, slash commands, structured project assets. **Refused:** proprietary non-Markdown storage, "Ask AI" chatbot/assistant panels (owner explicitly bans chat/ask features), and cloud-only hosting. |
| **Orca / T3 Code** | Focused single-developer local coding-agent cockpit; low friction for one laptop (Orca 3.79 in Run 27). | **Picked:** multi-agent execution, live steering, check results, PR links. **Refused:** single-user laptop-only scope without shared team memory or non-developer review. |
| **OpenBot** (added 2027-01-01; unscored in Run 27) | Desktop multi-agent orchestration on a local machine. | **Picked:** multi-agent teammate ideas only. **Refused:** chat windows and shared channels (owner bans side channels). **Licence rule:** PolyForm Noncommercial — ideas only; never copy code, images, or screens. |
| **Leafen** (added 2027-01-01; unscored in Run 27) | Free self-hosted Notion alternative with pages, databases, inline comments, and external agent connections. | **Picked:** self-hosted collaborative workspace ideas only. **Refused:** side chat apps and agents without named teammate identity, checks, or human approval. **Licence rule:** AGPL-3.0 — ideas only; never copy code, images, or screens. |

## How the council works today

Owner-approved setup (only the owner alters seats, criteria, or weights; never adjusted to force a pass):

- **7 independent seats:** (1) Solo founder, (2) Obsidian power user, (3) Product manager, (4) Web/desktop developer, (5) Two non-developers sharing a plan, (6) Design & accessibility lead, (7) Self-hosting hobbyist running Compose/Kubernetes.
- **10 criteria (total weight 24):** One home (3), Team memory (3), Agents as teammates (3), Live (3), Getting started (3), Notes (2), Moving work along (2), Results (2), Craft (2), Own servers & any agent (1). Score shipped behavior only; unverified claims score 0.
- **Choices that are not gaps:** no chat window, no channels, no line-by-line code review, no Obsidian import. Reviewers do not deduct criterion points for these, but report if any blocks adoption.
- **5 required questions:** (1) Would you move (and blockers)? (2) Which tools close vs stay open? (3) One-sentence differentiator? (4) Reached hero moment and time? (5) Does any screen feel like a copy?

## Remaining gaps from Run 27

Landed since Run 27 (unscored by a new council): showing notes given to an agent (#907), listing >6 projects in sidebar (#902), saving tested model on empty server (#909), in-note search (#906), and agent-name handoff in shared notes (#904).

Still open:

- **Published release images** (5 reviewers; hobbyist blocker) — release workflow exists (`.github/workflows/images.yml`), publishing a release is an owner decision.
- **Richer result cards** (4 reviewers) — show changed files beside PR, save location, link to open app, and distinguish passed checks on failed runs.
- **Note version history** (3 reviewers) — distinguish versions and make diff view faster/clearer.
- **Permissions clarity** (4 / 3 reviewers) — explain admin-only schedules and default member-invite limits in UI.
- **Global search** (1 reviewer) — include requests and goals.

Earlier runs (1–26, non-comparable rubrics) and full per-seat transcripts are preserved in Git history at `git show 0958c8e:docs/competitive-review.md`.
