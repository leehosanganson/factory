# Build and check

One agent builds and another checks the result against the ticket's success criteria. A good check never approves, merges or completes the ticket.

## Requirements

- A server with PostgreSQL and [separate Workers](worker.md).
- A ticket that is open, idle and not waiting for another ticket, with at least one success criterion and no [tasks](ticket-assignment.md#tasks).
- Two different agents. They may be on different Workers only when the change is published; unpublished files stay on the computer that made them.

## Start

Create the ticket with `"start": false`, then send both names. `Idempotency-Key` is required; use the same key for a retry, also after the pair has ended.

```http
PUT /v1/threads/{id}/agent
Idempotency-Key: <unique key>

{"agent": "builder", "checker": "tester"}
```

Only a person can start or change steps. Connected agents and agents that hand on work get 403 or a refusal.

## What happens after each step

| Event | Next |
| --- | --- |
| Build succeeds | The checker starts |
| Check says `needs_changes` | The builder corrects it; a person who builds gets it back |
| The correction leaves fewer problems than the best result so far | The next correction |
| The correction is no better, or changes no file | One try with a new plan, which counts as a correction |
| That try is no better, or the **fifth** correction fails | A person decides what to try next |
| Unclear answer or missing proof | The check repeats once, then a person decides |
| The run is stopped, or an agent asks a question | The handover waits for a person |
| The goal of the ticket is closed | The next step does not start; a person decides |
| The last criterion is removed | A queued check is skipped; a running one ends without a question |

Problems are the unmet criteria plus each failed required GitHub check. Sending the work back starts a new build with five new corrections. A question from an agent continues the same step once it is answered. A failed GitHub check opens no question: a plain comment starts nothing there, so send the work back.

## Required GitHub checks

After a `good` check of a pull request on GitHub, the ticket waits for the required GitHub checks of exactly that commit. Without the [token permissions](publishing.md#github-projects) it does not wait.

| Case | Result |
| --- | --- |
| Checks still run | Factory reads GitHub again, about once a minute |
| A required check fails | The builder gets it as a correction, if one is left and the pull request is open |
| A required check is cancelled | Factory waits for a rerun |
| A required check needs approval on GitHub | A person must act; no correction starts |
| Output of failed checks | The last 60 lines or 4 KiB each, from at most five GitHub Actions logs |
| A log may contain a secret | Nothing from that log is kept, only its name and link |

## Approval

Approval needs a passing check of the current criteria and, for a published change, of the current pull request commit. Otherwise `POST /v1/threads/{id}/merge` returns 409 `stale_check`. A person can avoid the check by skipping it or removing all criteria.

- A changed criterion, or a new commit on the pull request, makes the check stale.
- An automatic pull request update is not a step, but its new commit needs a new check.
- If GitHub cannot be reached, Factory cannot confirm that the check is current.
- A check never ticks or changes criteria.

## Change a step

`PUT /v1/threads/{id}/agent` changes the pair. Send [`shown`](ticket-assignment.md#assign) with the assignment you last read.

| Body | Result |
| --- | --- |
| A named agent or `automatic`, without `step` or `checker` | Ends the pair and starts ordinary work |
| `"agent": ""` | Skips the queued step |
| `"agent": ""` with `owner` | Gives the queued step to that person |
| `step` with `action` `assign`, `skip` or `take` | Changes one step and keeps the pair |

| Error (409) | Cause |
| --- | --- |
| `step_active` | A step is already queued or running |
| `step_running` | The step is running; stop it first |
| `step_changed` | The ticket changed since you read it |
| `step_partner` | Both steps would have the same agent |

## Fields

`thread.steps` has one entry for each step. The creator and the owner see it.

| Field | Value |
| --- | --- |
| `kind` | `build` or `check` |
| `round` | 1 for the first build, 2–6 for corrections |
| `new_plan` | `true` when the correction must change its approach |
| `state` | The status of the run |
| `report.answer` | `good` or `needs_changes` |
| `report.results` | `id`, `revision`, `passed` and `proof` for each criterion |
| `wait_reason` | `needs_step_worker`: update the Worker and its sandbox image. `agent_unavailable`: no ready agent. `worker_unavailable`: no Worker for this project or its files |

`thread.review` says which actions are open now, such as `send_back`, `take_over` and `restart`. With `"restart": true`, `POST /v1/threads/{id}/jobs` repeats only the check.
