# Competitive review council

## Summary

The council judges whether people would move their projects to Factory. Seven independent reviewers, who are agents, each play one kind of user, try the real app, and score it beside the tools that person uses today. (The [marketability evaluation](marketability-evaluation.md) scores Factory alone.)

**Where Factory stands** (run 27, 2026-12-25, commit 16e5966): the verdict is **no**. None of the seven reviewers would move all their projects yet, although Factory has the highest average. Its lead over Notion is only 0.1, and the self-hosting hobbyist scored it below everything else they compared.

| Average score, from 1 to 10 | Factory | Tools of today, together | Notion | Linear |
| --- | --- | --- | --- | --- |
| Run 27 | **6.41** | 5.18 | 6.31 | 6.03 |
| Reviewers who scored it | 7 | 7 | 5 | 6 |

The bar is a lead of at least 1.0 over everything a reviewer scored. Factory had that lead over the tools of today for five of seven reviewers, and over every single rival for one.

**What holds Factory back most:**

- It did not show which notes an agent was given (all seven reviewers). #907 has added this since, but no council has judged it yet.
- There are no published images, so an install starts with a build from source (five reviewers). The hobbyist called this a blocker, and also that the first request could not start on an empty server.
- A result does not say enough: which files, where it was saved, how to open the app (four reviewers).
- It does not replace enough: six reviewers must keep GitHub open, and four Obsidian or its Sync.

**What comes next:** the [reasons from run 27](#run-27-2026-12-25-commit-16e5966) are the next work items. Publishing images is a release, which is the owner's decision.

## How the council works today

This set-up follows the [product brief](roadmap/product-brief.md). Run 27 was the first to use it, before the owner had confirmed it; the owner has since reviewed it and said it sounds fair. Only the owner changes the panel, criteria or weights. They stay fixed between runs and are never changed to reach a verdict. The question is "would you move your projects here, and which of your tools could you close?", not "is Factory better than this rival, feature by feature?", which rewards matching the rivals.

Reviewers did not build what they review and see no other reviewer's work. All get the same evidence, and nothing that argues for a verdict. They score each product from 1 to 10 on each criterion, with evidence. A claim without evidence scores as absent.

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
- **Single rivals:** Notion (with its agents), Linear (with its agent features), Obsidian (core app, Sync and Publish), and for seat 4 Orca or T3 Code. Seat 4 may also score OpenBot, and seats 2, 3 and 7 Leafen. Each reviewer scores at least two, and always Notion or Linear.

The owner added OpenBot and Leafen on 2027-01-01, so no run up to 27 has scored them. Their licences matter when we learn from them: OpenBot's is for noncommercial use only (PolyForm Noncommercial) and Leafen's is AGPL-3.0. Use ideas, never their code, pictures or exact screens.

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

## History

Newest first. **Compare scores only inside one group of runs:** the groups had different reviewers, criteria, weights and rivals, so 6.41 in run 27 is not a fall from 6.99 in run 26.

| Runs | Set-up | Can be compared with |
| --- | --- | --- |
| 27 | The one above: 7 seats, 10 criteria | nothing earlier |
| 22 to 26 | 7 seats, 9 criteria, for live editing and handing work to agents; rivals Notion, Linear, Obsidian, Orca and T3 Code; seat 7 changed after run 25 | each other |
| 7 to 21 | The set-up of runs 1 to 6, plus a team lead as a sixth viewpoint, and Linear and Asana as rivals | runs 1 to 6 for the Orca and T3 Code scores only, not for the verdict |
| 1 to 6 | 5 reviewers, 12 criteria, rivals Orca and T3 Code; run 6 added the question "would you tell their users to switch?" and the lead of 1.0 | each other |

The older set-ups in full, and the long notes of each run, are in this file's Git history. The last commit that held them is 0958c8e: `git show 0958c8e:docs/competitive-review.md`.

### All runs

Scores are averages over the reviewers. For runs 1 to 6 they are worked out from the [scores of each reviewer](#runs-1-to-6-2026-12-08-and-2026-12-09).

| Run | Date | Commit | Factory | Others | Verdict | Lesson |
| --- | --- | --- | --- | --- | --- | --- |
| 27 | 2026-12-25 | 16e5966 | 6.41 | Tools of today 5.18, Notion 6.31, Linear 6.03 | no | Ahead on average, but nobody would move all their projects |
| 26 | 2026-12-23 and 24 | not recorded | 6.99 | Notion 6.12, Linear 6.14, Orca 5.76, T3 Code 4.69, Obsidian 3.79 | not recorded | A higher score did not make people switch: 2 of 17 answers were yes |
| 22 to 25 | 2026-12-23 and 24 | not recorded | Run 25: 6.67, run 24: 6.39, run 23: 6.54, run 22: not recorded | not recorded | not recorded | Only these averages were kept |
| 7 to 21 | not recorded | not recorded | not recorded | not recorded | not recorded | No results were written on this page |
| 6 | 2026-12-09 | c427010 | 6.74 | Orca 5.42, T3 Code 5.00 | no | Better for all five, but nobody would tell an Orca or T3 Code user to switch |
| 5 | 2026-12-09 | 636d203 | 6.62 | Orca 5.78, T3 Code 5.14 | yes | Plain task entry, clear status and honest check results helped most; the lead over Orca was narrow for two reviewers |
| 4 | 2026-12-09 | 79c09ac | 6.24 | Orca 5.70, T3 Code 5.06 | no | "Done" on work that nobody checked reads as a pass |
| 3 | 2026-12-08 | 2d2d328 | 6.04 | Orca 5.88, T3 Code 4.98 | no | Alerts must reach a phone or a closed browser |
| 2 | 2026-12-08 | 1bd0a3b | 5.92 | Orca 5.72, T3 Code 4.90 | no | Tell people when work finishes, and show the change itself |
| 1 | 2026-12-08 | 650916e | 5.02 | Orca 5.14, T3 Code 5.50 | no | Results did not show what changed |

The verdict of runs 1 to 5 was "is Factory better than both rivals?". In run 6 it was "is switching a clear choice?", and in run 27 "would you move your projects?". Runs 22 to 26 were recorded together, with the same two dates for all five. Five seats of run 26 got a second look at Factory only; their first reports averaged 6.65. The hobbyist became someone who already runs containers at home from the round after run 25.

### Run 27, 2026-12-25, commit 16e5966

Factory scored higher than the reviewer's tools of today for six of seven reviewers, and at least 1.0 higher for five. It scored above every single rival for six of seven, but only the developer gave it a lead of 1.0 over every rival. A blank cell means the reviewer did not score that rival.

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

- **Could close** (question 2): Linear (three reviewers), Notion (three), and one each: Todoist, Obsidian Sync, Google Docs, a chat with an AI in the browser, a paper notebook, a separate agent app, a self-hosted chat agent, Orca and a task board. **Must stay open:** GitHub (six), Obsidian or its Sync (four), and one each: Linear, WhatsApp with Google Sheets, Figma, Claude Code in a terminal.
- **Hero moment** (question 4): all seven reached it on the prepared copy, in about 25 seconds to 2 minutes. The hobbyist did not reach it on an empty server.
- **Feels like a copy** (question 5): all seven said the Board looks like Linear's. Two each said that the slash menu and the one-by-one review of changes look like Notion's, and that the canvas looks like Obsidian's. Several called these shared patterns rather than copies, but the Board is the first screen people see.

The main reasons, which become the next work items. Some have a fix since the run, but no council has judged those fixes yet.

1. Factory does not show which notes an agent was given for a run (all seven). Since the run: #907.
2. The left bar listed only six projects (four reviewers). Since the run: #902.
3. A result does not say enough: no file names beside a pull request, no word on where a result was saved, no link to open the app, and passed checks shown as "did not finish" when the run itself failed (four reviewers).
4. No published images, so an install with Compose or Kubernetes starts with a build from source (five reviewers). A release is the owner's decision.
5. Saved versions in History all look alike, and its view of changes is slow and easy to miss (three reviewers touched on this).
6. Schedules are for the admin only, and nothing in the app explains that to others (four reviewers).
7. On an empty server the test of the AI model said "Passed", but the model was not in use and the first request could not start (one reviewer). A person who leaves the page during the test has a tested model that is never put to use. Since the run: #909.
8. No search inside a long note, and requests and goals are missing from the global search (one reviewer each). Since the run, for the note only: #906.
9. By default members cannot invite others, and little tells them whom to ask (three reviewers).
10. A line in a shared note that starts with an agent's name did not open the form to hand it over, although the guide promises it (one reviewer). Since the run: #904.

Limits of this run, and what the next one should know:

- The reviewers were agents using the real app in a browser, on a copy with example data and a scripted model. They did not use the rivals or the tools of today: those scores come from public pages, sometimes read as a summary, and from what the reviewer already knew.
- Only two reviewers made a fresh install; the others read the guides. The agents in the copy ran without a sandbox, so nobody tested that.
- Reviewers were sent back to look again at what they had marked "not found" or "not tested", for Factory and for the others, and the hobbyist a third time. This raised Factory's score for five reviewers, by 0.1 to 0.5, so a single look would have given a lower score.
- The first report for the product manager broke the brief, so a new reviewer took that seat. By our mistake, the hobbyist first got a server that already had an owner. On an empty server, their score for getting started rose from 2 to 3.
- Three claims did not hold when we checked them: that there is no picker for links between notes, that "Linked from" does not show, and that there is no step to create the first owner. The scores were not changed for these.

### Runs 1 to 6, 2026-12-08 and 2026-12-09

Reviewers judged Factory from its documentation and screenshots, and the rivals from public pages, so the rivals' scores are less certain. No reviewer named a blocker. In all six runs a first start needed a terminal, Docker or an unreleased launcher. Each cell reads Factory / Orca / T3 Code.

| Run | Non-developer | Product manager | Senior engineer | UX and accessibility | Technology reviewer |
| --- | --- | --- | --- | --- | --- |
| 5 | 7.1 / 5.9 / 4.7 | 6.7 / 6.2 / 4.8 | 6.4 / 5.9 / 5.7 | 6.2 / 5.3 / 4.8 | 6.7 / 5.6 / 5.7 |
| 4 | 6.4 / 5.7 / 5.1 | 6.0 / 6.2 / 5.5 | 6.1 / 5.5 / 4.6 | 6.6 / 5.5 / 4.3 | 6.1 / 5.6 / 5.8 |
| 3 | 6.0 / 6.4 / 4.8 | 5.8 / 5.7 / 5.3 | 6.0 / 5.7 / 4.8 | 6.1 / 5.6 / 4.9 | 6.3 / 6.0 / 5.1 |
| 2 | 5.3 / 5.7 / 4.4 | 6.1 / 6.0 / 5.5 | 6.2 / 5.5 / 4.5 | 5.7 / 6.4 / 4.8 | 6.3 / 5.0 / 5.3 |
| 1 | 4.9 / 4.7 / 5.4 | 5.6 / 5.7 / 6.0 | 4.7 / 4.9 / 4.7 | 5.0 / 4.8 / 5.7 | 4.9 / 5.6 / 5.7 |

Run 6 numbered its reviewers without naming the viewpoint: 6.7 / 5.5 / 5.1, 7.2 / 5.4 / 5.3, 6.5 / 5.2 / 4.7, 6.3 / 5.8 / 4.9 and 7.0 / 5.2 / 5.0. Four of five gave Factory a lead of 1.0 over both rivals. All five gave the same two reasons not to switch: developers would lose things Factory lacked, such as many agents, parallel agents and phone apps that can steer work, and the launcher was unreleased.
