# Competitive review council

## Goal

Decide, with reviewers who did not build the change, whether Factory is a better product than [Orca](https://github.com/stablyai/orca) and [T3 Code](https://github.com/pingdotgg/t3code) for its target user: a person who wants software work done but is not necessarily a developer. This complements the [marketability evaluation](marketability-evaluation.md), which scores Factory alone.

From run 7 the field also includes Linear and Asana, and a sixth viewpoint; see the run 7 paragraph under Verdict.

## Council

Run at least five reviewers. Each works alone, sees no other reviewer's output, and is not the agent or person who built the change under review. Give each a different viewpoint:

1. A non-developer who runs a small business and wants a website change made.
2. A product manager who files tasks for an engineering team.
3. A senior engineer who reviews the pull requests an agent opens.
4. A UX and accessibility designer.
5. A skeptical technology reviewer who has used both competitors.

Give every reviewer the same evidence and nothing that argues for a verdict:

- Factory: this repository's `README.md`, `docs/features/`, the screenshots from `make e2e-tour`, and an example pull request Factory opened.
- Competitors: their public READMEs, documentation sites, and issue trackers, which reviewers read themselves.

Reviewers judge shipped behavior only. Roadmap items do not count. A claim without evidence scores as absent.

## Criteria

Score each product from 1 to 10 on each criterion, with one sentence of evidence per score.

| # | Criterion | Weight |
| --- | --- | --- |
| 1 | Time to first useful result without a terminal or prior Git knowledge | 3 |
| 2 | Plain-language task entry: no branch, worktree, or CLI vocabulary needed | 2 |
| 3 | Clear status: a person can tell what is happening and what to do next | 2 |
| 4 | Reviewable results: what changed, how it was checked, in words a non-developer follows | 3 |
| 5 | Delivery: a ready-to-review pull request with checks, linked from the task | 2 |
| 6 | Follow-up: continuing the same piece of work in conversation | 2 |
| 7 | Away from the desk: phone use and notifications | 1 |
| 8 | Recurring and unattended work | 1 |
| 9 | Reliability: work survives restarts; failures explain themselves | 2 |
| 10 | Trust and safety: credentials, permissions, honest claims about agent output | 2 |
| 11 | Visual quality and accessibility | 2 |
| 12 | Breadth: agents, models, and integrations supported | 1 |

## Verdict

Each reviewer gives a weighted score per product, which is the weighted mean of the criterion scores: the sum of score × weight divided by 23, the total weight, so it runs from 1 to 10. The reviewer also answers: "For the target user, is Factory better than Orca? Than T3 Code?" with yes or no and the top three reasons.

The council agrees Factory is better when every reviewer answers yes for both competitors, Factory's weighted score is higher than each competitor's for every reviewer, and no reviewer names an unresolved blocker in Factory (data loss, a misleading outcome, a credential leak, or a core journey that fails). Anything less is a no, and the reasons become the next work items.

From run 6, the owner set a higher bar: Factory should be a clear choice to switch to, not a narrow win. Each reviewer also answers "Would you tell a current Orca or T3 Code user to switch to Factory?" with yes or no and the top three reasons. The council agrees switching is a clear choice when every reviewer answers yes to that question, Factory's weighted score is at least 1.0 higher than each competitor's for every reviewer, and no reviewer names an unresolved blocker. The earlier "better" verdict is still recorded for each run.

From run 7, the owner widened the field: Factory is also compared with project tools that have AI, [Linear](https://linear.app) and [Asana](https://asana.com), because a team may plan work there instead. Reviewers score all four competitors on the same 12 criteria and weights. A criterion with no shipped feature scores 1 or 2 with the word "absent", and is never skipped. Reviewers also note what each product gives a small team without paying. Each reviewer answers "Is Factory better than X?" for all four, and "Would you tell a current user of X to switch to Factory?" for all four. Results are recorded by class, "AI coding apps" (Orca, T3 Code) and "project tools with AI" (Linear, Asana), so a run can pass one class and fail the other. A sixth viewpoint, a team lead who runs weekly planning for four to ten people, is added and reported on its own row; the original five stay so runs remain comparable. Verdicts from run 7 onward are not directly comparable with runs 1 to 6, but Orca and T3 Code scores are.

Keep the criteria and weights fixed between runs. Do not change them to reach a verdict. Only the owner changes the panel or criteria, as on 2026-12-19 and 2026-12-21. On 2026-12-24 the owner asked for an update to the new vision: see [Council from run 27](#council-from-run-27), a draft whose details the owner has not confirmed yet.

## Council from run 22

On 2026-12-19 the owner restated the product as "an opinionated Obsidian with a heavy accent of Linear, plus multi-player with agents as teammates" for note taking, project management and building together, and made live editing and delegating to agents the real focus of development (see the [product brief](roadmap/product-brief.md)). Runs 22 to 26 used the panel, rivals and criteria in this section. Runs 1 to 21 used the earlier panel and the 12 criteria above, so their scores are not comparable with run 22 onward.

On 2026-12-21 the owner named two audiences, hobbyists who host the whole stack themselves and average users, with starting as easy as Discord. The owner approved two new seats (1 and 7, which were a startup team lead and a security-minded IT lead) and a higher weight for getting started (3, was 2). Later that day the owner put the self-hosted version first, with no managed service in the first release. The panel, criteria and weights stay the same; until a managed service exists, this review reads the average user as someone invited to a self-hosted Factory.

On 2026-12-23 the owner said: "i expect hobbyist to be the ones who already have a homelab at home ready to deploy containers in docker or kubernetes". Seat 7 follows this from the round after run 25.

### Panel

Seat all seven. Each reviewer works alone, uses the real app, and states which rivals they have used.

1. **Invited friend.** An average person who gets a link from a friend and has never run a server. Uses Discord every day, and Notion or a notes app now and then. Wants to open the link, choose a name and be useful in the shared space within minutes. Rejects setup steps, technical words, and any screen that does not say what to do next.
2. **Obsidian power user.** Writes Markdown every day and owns their files. Wants agents to edit notes without losing control. Rejects a slow editor, a locked file format, or agent changes they cannot review line by line.
3. **Product manager.** Writes specs and splits work between teammates and agents. Wants to hand a section of a spec, or a card, to an agent and see progress without asking. Rejects having to explain the same context twice.
4. **Senior engineer.** Delegates coding tasks to agents and reviews the pull requests they open. Has used Orca or T3 Code. Rejects results without checks, and agents that cannot be steered or sent back.
5. **Two people editing one plan.** A couple planning a home renovation in one shared page with an agent that researches quotes. Not developers. Wants to see each other and the agent in the page and to keep or drop the agent's changes. Rejects jargon and anything that loses what they typed.
6. **Design and accessibility lead.** Holds the product to Linear's standard of craft: calm, fast, keyboard-first, readable on a phone, in both themes. Rejects clutter, slop styling, small text and unclear status.
7. **Self-hosting hobbyist.** Already runs containers at home with Docker Compose or Kubernetes, and expects to deploy ready images with a file they can paste. Does not build from source. Wants one clear install, simple updates and backups, their own AI keys, sandboxed agents, and an invite link that works for friends. Rejects long configuration, hidden cloud needs, and any claim the product does not show.

### Rivals

Obsidian (core app and official Sync and Publish), Linear (including its agent features), Notion (including Notion AI and its agents), and the coding-agent apps Orca and T3 Code. Each reviewer scores the rivals that fit their viewpoint, at least two, and always includes Notion or Linear. Reviewers count shipped behavior only.

### Criteria

| # | Criterion | Weight |
| --- | --- | --- |
| 1 | Live editing together: people and agents in the same page at once, who is here and where, agent work arriving live, nothing typed is lost | 3 |
| 2 | Delegating to agents: hand off from a page passage, a section or a card as to a teammate; the agent's name and status; steer and send back | 3 |
| 3 | Reviewing agent changes: tracked changes in the page, keep or drop each change or all, pull requests with checks, attribution | 3 |
| 4 | Notes as the base: a fast Markdown editor that reads like a document, plain files you own, history | 2 |
| 5 | Running projects: board, owners, due dates, what is waiting on whom, this week | 2 |
| 6 | Building: code and document work delivered and checked without a terminal | 2 |
| 7 | Craft: calm and opinionated, keyboard-first, fast, accessible, both themes, phone | 2 |
| 8 | Getting started: time from first open to a first shared, approved result, including inviting a teammate | 3 |
| 9 | Your own servers and any agent: self-hosting, sandboxed agents, choice of models | 1 |

The weighted score is the sum of score × weight divided by 21. The verdict and switching questions are the same as from run 6, asked about each rival the reviewer scored: Factory's weighted score is at least 1.0 higher than each rival's, the reviewer says yes to "Would you tell a current user of this rival to switch to Factory?", and no reviewer names a blocker. Each reviewer also answers the two product-brief questions: what Factory does that the others do not, in one sentence, and whether they reached the hero moment and how long it took.

## Council from run 27

On 2026-12-24 the owner restated the vision: Factory is the home of all your projects, where notes are the team's memory, agents are teammates and everything is live (see the [product brief](roadmap/product-brief.md)). The owner then asked to "update council with the new product vision". The agents drafted the panel, criteria and weights below from that direction. The owner has not confirmed these details yet, so any run before that says it used the draft. Runs 22 to 26 used the section above, so their scores are not comparable with run 27 onward.

The question changes too. It was "is Factory better than this rival, feature by feature?", which rewards matching the rivals. It is now "would you move your projects here, and which of your tools could you close?"

### Panel

Seat all seven. Each reviewer works alone, uses the real app, and says which tools they use today.

1. **Solo founder with several projects.** Keeps notes in one app, tasks in another and code on GitHub, and runs agents in a third place. Wants one place that shows every project and what needs them today. Rejects one more tool to keep up to date, and explaining the same thing to every agent.
2. **Obsidian power user.** Writes Markdown every day and owns their files. Would move only if writing, linking and finding notes is as good as at home. Rejects a slow editor, a locked file format, and notes that agents cannot use.
3. **Product manager in a small team.** Plans in Linear or Notion while the code is elsewhere. Wants people and agents to work from the same notes and tickets, and to see who does what without asking. Rejects context that is lost between tools.
4. **Developer with a web app and a desktop app.** Gives coding work to agents and reviews the lines on the code host. Has used Orca or T3 Code. Wants to know what changed, whether the checks passed, and one link to open the app or the pull request. Rejects results without checks, and agents that cannot be steered or sent back.
5. **Two people with one plan.** A couple planning a home renovation with an agent that researches quotes. One hosts nothing and joins by a link from the other. Not developers. Wants to see each other and the agent at work. Rejects setup steps, technical words and anything that loses what they typed.
6. **Design and accessibility lead.** Wants a calm, visual product with its own character: fast, keyboard-first, readable on a phone, in both themes. Rejects walls of text, clutter, unclear status, and screens that feel borrowed from another product.
7. **Self-hosting hobbyist.** Already runs containers at home with Docker Compose or Kubernetes, and expects to deploy ready images with a file they can paste. Does not build from source. Wants one clear install, simple updates and backups, their own AI keys, sandboxed agents, and an invite link that works for friends. Rejects long configuration, hidden cloud needs, and any claim the product does not show.

### What Factory is compared with

- **The reviewer's tools of today, used together,** such as Obsidian with Linear and GitHub. This is the main comparison, because Factory wants to replace the spread, not one app.
- **Single rivals:** Notion (with its agents), Linear (with its agent features), Obsidian (core app, Sync and Publish), and for seat 4 Orca or T3 Code. Each reviewer scores at least two, and always Notion or Linear.

Reviewers count shipped behaviour only, for Factory and for the others.

### Criteria

| # | Criterion | Weight |
| --- | --- | --- |
| 1 | One home: a project shows all that belongs to it, such as notes, tickets, schedules, files and links to code; several projects stay clear side by side; anything is quick to find | 3 |
| 2 | Team memory: agents use the project's notes without being told, and say which ones they used; the next person or agent starts with the same context | 3 |
| 3 | Agents as teammates: tag, mention or assign them; they answer in the open on the note or ticket; steer them and send work back | 3 |
| 4 | Live: people see each other and the agents at work on notes and tickets; nothing typed is lost; no side channel is needed to keep up | 3 |
| 5 | Notes: a fast Markdown editor, pictures, links, order in many notes, history, plain files you own; good enough to leave Obsidian | 2 |
| 6 | Moving work along: tickets, owners, due dates, goals, schedules, what is waiting on whom | 2 |
| 7 | Results: in a few words what changed, whether the checks passed, links to open the app, download it or see the pull request; a person approves | 2 |
| 8 | Craft: visual with few words, its own character, keyboard-first, fast, accessible, both themes, phone | 2 |
| 9 | Getting started: from install or invite to a first shared, approved result | 3 |
| 10 | Your own servers and any agent: self-hosting, sandboxed agents, choice of models | 1 |

The weighted score is the sum of score × weight divided by 24. Getting started keeps the weight of 3 that the owner approved on 2026-12-21. The tools of today are scored as one set.

### Choices that are not gaps

The owner decided that Factory has no chat window, no channels, no code review line by line and no Obsidian import. Reviewers do not lower a criterion only because one of these is absent. If one would stop them from moving, they say so in their answer to question 1 below, and the run records how many said so for the owner.

### Questions and verdict

1. Would you move your projects to Factory? If not, what stops you?
2. Which of your tools could you close, and which must stay open?
3. What does Factory do that your tools do not, in one sentence?
4. Did you reach the hero moment, "I assigned it, I watched it work, I approved it", and how long did it take?
5. Does any screen feel like a copy of another product, or not belong here? Name it.

The council agrees when every reviewer says yes to question 1, Factory scores at least 1.0 higher than the reviewer's tools of today and than each single rival they scored, and no reviewer names a blocker. Record questions 2 and 5 for every run, because they show whether Factory is becoming one home or a mixture again.

## Results

Record each run here: date, Factory commit, reviewer verdicts, weighted scores, and the blocking reasons.

### 2026-12-08, baseline, Factory commit 650916e

Five reviewers, evidence as above. Factory has not yet opened a pull request with the new description format, so reviewers saw a sample body. Verdict: **no**. Two reviewers rated Factory above Orca and none above T3 Code. No reviewer named a blocker.

| Reviewer | Factory | Orca | T3 Code | Better than Orca? | Better than T3 Code? |
| --- | --- | --- | --- | --- | --- |
| Non-developer | 4.9 | 4.7 | 5.4 | yes | no |
| Senior engineer | 4.7 | 4.9 | 4.7 | no | yes |
| Product manager | 5.6 | 5.7 | 6.0 | no | no |
| Technology reviewer | 4.9 | 5.6 | 5.7 | no | no |
| UX and accessibility | 5.0 | 4.8 | 5.7 | yes | no |

The senior engineer answered yes against T3 Code, but both products scored 4.7, so the score condition still fails.

Shared reasons, most cited first, become the next work items:

1. Results do not show what changed: no list of changed files, and checks are not named on the Thread (all five reviewers).
2. First run needs a terminal: a setup token, and repositories connected outside the UI.
3. Developer words: a free-text "Repository alias", visible job and Thread IDs, "Submitted specification", "WORK ITEM / THREAD", and "Stages shown here are recorded history".
4. The Thread does not link its pull request.
5. No notification when work finishes or needs input.
6. Model setup shows raw values such as an empty provider ID, and shows advanced fields by default.
7. Status is not live enough to trust at a glance.
8. Accessibility: the disabled Queue button gives no reason, the file drop area works only by dragging, and small grey text needs a contrast check.

### 2026-12-08, run 2, Factory commit 1bd0a3b

Five new reviewers, the same evidence rules, 14 tour screenshots, and a sample pull request body, because the tour has no GitHub connection. Verdict: **no**. Factory scored higher than T3 Code for every reviewer and higher than Orca for three of five. No reviewer named a blocker.

| Reviewer | Factory | Orca | T3 Code | Better than Orca? | Better than T3 Code? |
| --- | --- | --- | --- | --- | --- |
| Product manager | 6.1 | 6.0 | 5.5 | yes | yes |
| Non-developer | 5.3 | 5.7 | 4.4 | no | yes |
| Senior engineer | 6.2 | 5.5 | 4.5 | yes | yes |
| UX and accessibility | 5.7 | 6.4 | 4.8 | no | yes |
| Technology reviewer | 6.3 | 5.0 | 5.3 | yes | yes |

Since the baseline, the changed-file list and named checks, the pull request link, plain words, model setup in the browser, the Queue reason, and browser setup without a token shipped. Shared reasons, most cited first, become the next work items:

1. No notification when work finishes or needs input (all five reviewers).
2. Results list changed files and line counts but not the change itself (four reviewers).
3. The finished card does not say whether a pull request was opened, or why not, and shows no named checks there.
4. "No steps recorded yet" says nothing useful while work runs.
5. First run still needs a terminal to start Docker.
6. A "Queued" notice stays after the request finishes.
7. Schedules are hidden from submitters and use UTC cron syntax.
8. Breadth: only two agents, Claude Code and Pi.

### 2026-12-08, run 3, Factory commit 2d2d328

Five new reviewers, the same brief and evidence rules as run 2, 14 tour screenshots from this commit, and the same sample pull request body. Verdict: **no**. Factory scored higher than T3 Code for every reviewer and higher than Orca for three of five. No reviewer named a blocker. Competitor scores rest mostly on public READMEs, so each reviewer marked them as lower confidence.

| Reviewer | Factory | Orca | T3 Code | Better than Orca? | Better than T3 Code? |
| --- | --- | --- | --- | --- | --- |
| Non-developer | 6.0 | 6.4 | 4.8 | no | yes |
| Product manager | 5.8 | 5.7 | 5.3 | no | yes |
| Senior engineer | 6.0 | 5.7 | 4.8 | yes | yes |
| UX and accessibility | 6.1 | 5.6 | 4.9 | yes | yes |
| Technology reviewer | 6.3 | 6.0 | 5.1 | yes | yes |

Since run 2, these shipped: notifications while a Factory tab is open, the change itself under "What changed", a note saying why no pull request was opened, a plain progress line, clearing of sent notices, and schedules in plain words and local time. The product manager scored Factory above Orca but answered no because the margin was within their uncertainty. Shared reasons, most cited first, become the next work items:

1. Away from the desk: notifications reach only an open Factory tab, never a closed browser or a phone (all five reviewers).
2. Delivery without GitHub ends with no pull request and nothing to take away; connecting GitHub is not offered from the browser (all five).
3. First run still needs Docker, `make up`, and a terminal (all five).
4. Breadth: only Claude Code and Pi (all five).
5. "No automatic checks are set up" on the first result, with no guided way to add checks (two reviewers).
6. Model settings show placeholder values such as "missing" and "nothing" before setup (two reviewers).
7. Sign-in is off by default for browsers on the same Linux computer, a trust risk on shared computers (three reviewers, noted as documented and not a blocker).

### 2026-12-09, run 4, Factory commit 79c09ac

Five new reviewers, the same brief and evidence rules as run 3, 17 tour screenshots from this commit, six screenshots of the double-click launcher's status page (each state forced, not captured from live runs), and the same sample pull request body. The brief told reviewers that the double-click downloads are built only by the release workflow and that no release exists yet; every reviewer counted the launcher as code, not as something a person can install today. Verdict: **no**. Factory scored higher than T3 Code for every reviewer and higher than Orca for four of five. No reviewer named a blocker. Competitor scores again rest mostly on public READMEs, so each reviewer marked them as lower confidence.

| Reviewer | Factory | Orca | T3 Code | Better than Orca? | Better than T3 Code? |
| --- | --- | --- | --- | --- | --- |
| Non-developer | 6.4 | 5.7 | 5.1 | yes | yes |
| Product manager | 6.0 | 6.2 | 5.5 | no | yes |
| Senior engineer | 6.1 | 5.5 | 4.6 | yes | yes |
| UX and accessibility | 6.6 | 5.5 | 4.3 | yes | yes |
| Technology reviewer | 6.1 | 5.6 | 5.8 | yes | yes |

Since run 3, these shipped: phone alerts through ntfy, Slack, or Discord; connecting GitHub from the browser; a one-command launcher with a status page and double-click downloads (unreleased); project checks Factory detects when none are configured; and Codex as a third agent. The product manager scored Orca higher on phones, schedules, and breadth, partly because an outdated docs section listed notifications as not yet shipped and no screenshot showed schedules. Shared reasons, most cited first, become the next work items:

1. First run: Docker, a terminal sign-in or `make up`, and an unreleased launcher (all five). A published release is the owner's decision.
2. Phone alerts named an internal address ("172.24.0.3") instead of where the alert goes (all five).
3. Breadth: three agents and GitHub only (all five).
4. "Result: Done" leads "How it was checked" even when nothing was checked, which reads as a pass when skimmed (three reviewers).
5. Model setup: a free-text AI service name that accepts typos, and separate test and use steps (three reviewers).
6. Schedules are documented but not shown in the tour (three reviewers).
7. GitHub needs a hand-made token (two reviewers); drafts are lost on reload (one reviewer); sign-in is off by default on Linux (three reviewers, noted as documented and not a blocker).

### 2026-12-09, run 5, Factory commit 636d203

Five new reviewers, the same brief and evidence rules as run 4, 18 tour screenshots from this commit (the tour now includes creating and pausing a schedule), the same six launcher status-page screenshots, and the same sample pull request body. The brief again said that no release of the double-click downloads exists yet; every reviewer noted that the launcher is not yet something a person can install, and it held down the first-run score. Verdict: **yes**. Every reviewer answered yes for both competitors, Factory's weighted score was higher than each competitor's for every reviewer, and no reviewer named a blocker. Competitor scores rest on public READMEs only, so every reviewer marked them as lower confidence; the Orca margin is narrow for the senior engineer (0.5) and the product manager (0.5).

| Reviewer | Factory | Orca | T3 Code | Better than Orca? | Better than T3 Code? |
| --- | --- | --- | --- | --- | --- |
| Non-developer | 7.1 | 5.9 | 4.7 | yes | yes |
| Product manager | 6.7 | 6.2 | 4.8 | yes | yes |
| Senior engineer | 6.4 | 5.9 | 5.7 | yes | yes |
| UX and accessibility | 6.2 | 5.3 | 4.8 | yes | yes |
| Technology reviewer | 6.7 | 5.6 | 5.7 | yes | yes |

Since run 4, these shipped: phone alerts that name where the alert goes; a plain "Finished, but not checked" result when nothing was checked; one-step model setup that catches AI service name typos; schedules in plain words and in the tour; and unsent text kept per tab across reloads. Reviewers most often credited plain task entry, clear status, and honest check results; two also credited follow-up in the same request. The verdict is reached, but these shared reasons still hold Factory's scores down and remain the next work items, most cited first:

1. First run: Docker and an unreleased launcher (all five). A published release is the owner's decision.
2. Breadth: three agents and GitHub only (all five).
3. Phone alerts need a separate ntfy setup that the page does not explain, and the phone layout is the desktop layout narrowed (four reviewers).
4. Schedules show "No runs yet"; no completed scheduled run is shown (three reviewers).
5. GitHub needs a hand-made token in four steps, and the pull request link does not show its check results (three reviewers).
6. Mixed nouns for one piece of work ("Request", "Job", "Thread"), small low-contrast helper text, and sign-in off by default on Linux (one or two reviewers each; the sign-in default was noted as documented and not a blocker).

### 2026-12-09, run 6, Factory commit c427010

Five new reviewers and the run 5 brief, with the switch question added. Verdict: **no** for the switch bar. Every reviewer still rated Factory better than both competitors for the target user, and no reviewer named a blocker.

| Reviewer | Factory | Orca | T3 Code | Lead of 1.0 over both? | Tell a current Orca or T3 Code user to switch? |
| --- | --- | --- | --- | --- | --- |
| 1 | 6.7 | 5.5 | 5.1 | yes | no |
| 2 | 7.2 | 5.4 | 5.3 | yes | no |
| 3 | 6.5 | 5.2 | 4.7 | yes | no |
| 4 | 6.3 | 5.8 | 4.9 | no (0.5 over Orca) | no |
| 5 | 7.0 | 5.2 | 5.0 | yes | no |

Since run 5, these shipped: a real phone layout and plain ntfy steps; plain-word change summaries and an offered check for unchecked results; readable small text and "request" as the one noun for a piece of work; Run now for schedules; and OpenCode as a fourth agent. All five reviewers gave the same two reasons for no:

1. Current Orca and T3 Code users are developers, and they would lose things Factory lacks: many agents, running agents in parallel, phone apps that can steer work, and work arriving from Slack or Linear.
2. The launcher is unreleased, so switching today means Docker plus a terminal command. Four of the five ranked a published release as their top change; a release is the owner's decision.

Smaller items raised: the launcher failure screen points to a log file instead of naming the failed step and its fix; the project shows only as "local" and the five-minute limit is not shown; the "Finished" column and badge do not say when work was not checked; and the AI model is typed rather than picked from a list.

### 2026-12-23 and 2026-12-24, runs 22 to 26

These runs used the section "Council from run 22". Only the averages are kept here. Factory scored 6.54 in run 23, 6.39 in run 24, 6.67 in run 25 and 6.99 in run 26. In run 26 Notion averaged 6.12, Linear 6.14, Orca 5.76, T3 Code 4.69 and Obsidian 3.79, and 2 of 17 answers to "would you switch?" were yes. Five seats of run 26 got a second look at Factory only; their first reports averaged 6.65. The question changed after run 26, so do not compare these numbers with run 27.

### 2026-12-25, run 27, Factory commit 16e5966

Seven reviewers, using the draft panel, criteria and weights above; the owner had not confirmed them. Verdict: **no**. Nobody would move all their projects yet. Factory scored higher than the reviewer's tools of today for six of seven reviewers, and at least 1.0 higher for five. It scored above every single rival for six of seven, but the lead of 1.0 over every rival was reached by one, the developer.

| Reviewer | Factory | Tools of today | Notion | Linear | Other rival | Would you move? | Blocker |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1. Solo founder | 6.33 | 4.63 | 5.67 | 6.00 | | no | none |
| 2. Obsidian power user | 6.13 | 4.83 | | 5.96 | Obsidian 4.42 | no | none |
| 3. Product manager | 6.71 | 5.83 | 6.46 | 6.13 | | no | none |
| 4. Developer | 6.58 | 5.50 | | 5.58 | Orca 3.79 | no | none for their own work |
| 5. Two people, one plan | 6.92 | 4.13 | 6.54 | | Obsidian 4.67 | no | none |
| 6. Design and accessibility | 6.88 | 5.79 | 6.08 | 6.29 | | no | none for their own work; no published images for anyone who hosts it |
| 7. Self-hosting hobbyist | 5.33 | 5.58 | 6.79 | 6.21 | | no | no published images; the first request could not start on an empty server |
| **Average** | **6.41** | **5.18** | **6.31** | **6.03** | | 0 of 7 | |

Factory's average per criterion: one home 6.0, team memory 5.6, agents as teammates 7.3, live 7.4, notes 6.6, moving work along 6.4, results 6.3, craft 7.1, getting started 5.7, own servers and any agent 5.0.

**What they could close** (question 2). Linear (three reviewers), Notion (three), and one each: Todoist, Obsidian Sync, Google Docs, a chat with an AI in the browser, a paper notebook, a separate agent app, a self-hosted chat agent, Orca and a task board. **What must stay open:** GitHub (six reviewers), Obsidian or its Sync (four), and one each: Linear, WhatsApp with Google Sheets, Figma, Claude Code in a terminal.

**Screens that feel like a copy** (question 5). All seven said the Board looks like Linear's. Two each said that the slash menu and the one-by-one review of changes look like Notion's, and that the canvas looks like Obsidian's. Several called these shared patterns rather than copies, but the Board is the first screen people see.

**Hero moment** (question 4). All seven reached it on the prepared copy, in about 25 seconds to 2 minutes. The hobbyist did not reach it on an empty server, because the AI model was not in use yet.

Shared reasons, most cited first, become the next work items:

1. Factory does not show which notes an agent was given for a run. The agent sometimes says so in its own words, and sometimes does not (all seven).
2. The left bar listed only six projects, so a seventh could not be seen (four reviewers). Fixed in #902.
3. A result does not say enough: no file names beside a pull request, no word on where a result was saved, no link to open the app, and passed checks shown as "did not finish" when the run itself failed (four reviewers).
4. No published images, so an install with Compose or Kubernetes starts with a build from source (five reviewers). A release is the owner's decision.
5. History shows saved versions that all look alike, and its view of changes is slow and easy to miss (three reviewers touched on this).
6. Schedules are for the admin only, and nothing in the app explains that to others (four reviewers).
7. On an empty server the test of the AI model said "Passed", but the setup list still said "Not done" and the first request could not start (one reviewer, who thought it could be the test copy). Our own check found a real cause: a person who leaves the page during the test has a tested model that is never put to use.
8. No search inside a long note, and requests and goals are missing from the global search (one reviewer each).
9. By default members cannot invite others, and little tells them whom to ask (three reviewers).

How the run was done, and its limits:

- The reviewers were agents that used the real app in a browser, on a copy with example data and a scripted model. They did not use the rivals: those scores come from public pages, sometimes read as a summary, and in part from what the reviewer already knew. The "tools of today" are the set we gave each reviewer, also not used in this run.
- Only two reviewers made a fresh install; the others read the guides. The agents in the copy ran without a sandbox, so nobody tested that.
- One first report, for the product manager, broke the brief and was thrown away; a new reviewer took that seat. Reviewers were then sent back to look again at what they had marked "not found" or "not tested", for Factory and for the others, and the hobbyist a third time. Factory's score rose for five reviewers in these extra looks, by 0.1 to 0.5, so a single look would have given a lower score.
- The hobbyist first got a server that already had an owner. That was our mistake. They repeated the first run on an empty server, which raised Factory's score for getting started from 2 to 3.
- We checked claims against the app before listing them. Three did not hold: that there is no picker for links between notes, that "Linked from" does not show, and that there is no step to create the first owner. The scores were not changed for these.
- The founder found that a line in a shared note that starts with an agent's name, such as `@Claude Code Add one line`, did not open the form to hand it over. They were right, and the guide promises it. A fix is in progress.
