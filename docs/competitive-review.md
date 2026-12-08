# Competitive review council

## Goal

Decide, with reviewers who did not build the change, whether Factory is a better product than [Orca](https://github.com/stablyai/orca) and [T3 Code](https://github.com/pingdotgg/t3code) for its target user: a person who wants software work done but is not necessarily a developer. This complements the [marketability evaluation](marketability-evaluation.md), which scores Factory alone.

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

Each reviewer gives a weighted score per product and answers: "For the target user, is Factory better than Orca? Than T3 Code?" with yes or no and the top three reasons.

The council agrees Factory is better when every reviewer answers yes for both competitors, Factory's weighted score is higher than each competitor's for every reviewer, and no reviewer names an unresolved blocker in Factory (data loss, a misleading outcome, a credential leak, or a core journey that fails). Anything less is a no, and the reasons become the next work items.

Keep the criteria and weights fixed between runs. Do not change them to reach a verdict.

## Results

Record each run here: date, Factory commit, reviewer verdicts, weighted scores, and the blocking reasons.
