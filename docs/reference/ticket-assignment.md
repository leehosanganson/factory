# Create and assign tickets

Requests that create a ticket, give it to someone, or split it into tasks, and their error codes. [Ticket API](ticket-api.md) has states, permissions and merge.

## Create

`POST /v1/threads` creates a ticket and answers 202. By default it starts a run. With `"start": false` it starts nothing and returns `"job": null`.

To create the ticket and its tasks together, send `tasks` and an explicit `start`. Use `true` to start the list (requires an agent task) or `false` to save it. Both return `"job": null`. Do not send `owner`, `agent`, `no_publish`, `sources` or `web_research`. Connected agents cannot create a list this way. A task for an agent needs PostgreSQL and remote Workers; otherwise 409 `agent_tasks_unavailable`.

| Field with `"start": false` | Rule |
| --- | --- |
| `repository`, `task` | Required; the size limits of a Job apply |
| `criteria` | Up to 30 lines |
| `tasks` | 1–30 objects with `text`, optionally `person` or `agent`, and optionally `waits_for` (task numbers starting at 1; `[]` means no wait) |
| `owner` | An enabled person who can open the project, or `""` for nobody; otherwise 400 `invalid_owner` |
| `backlog` | `true` keeps the ticket out of Todo |
| Non-empty `agent`, or any `sources` or `web_research` | 400 `invalid_request` |

Send an `Idempotency-Key` of at most 256 bytes: the same key and body return the first result, another body gets 409 `idempotency_conflict`.

`owner` and `backlog` are refused when a run starts. A ticket leaves the backlog when work starts.

## Assign

**Assigning an agent starts work** on an idle ticket that waits for nothing. If nobody chose an owner, the person who starts the agent becomes the owner. An unknown agent, or one that may not work in the project, gets 400. `GET /v1/people` lists possible owners.

`PUT /v1/threads/{id}/agent` takes `{"agent": "<name>"}`, `"automatic"` or `""`. It returns `thread`, `job` (the started run or null), `replayed` and `start_pending`.

| Field | Rule |
| --- | --- |
| `start` | `false` sets the agent only; not for connected agents |
| `no_publish` | Code projects only; not with `checker`, `step`, `owner` or `"start": false` |
| `checker` | Starts a [build and check](ticket-build-check.md) |
| `owner` | Sets the owner in the same change; needs `shown` |
| `shown` | The assignment you last read; see below |

`Idempotency-Key` is optional for ordinary assignments, required with `checker` and forbidden with `step`. The same key and body return the original run with `"replayed": true`; another body gets 409 `idempotency_conflict`. Without a key, repeating the assignment of the last run starts nothing.

`shown` prevents overwriting someone else's change. Copy the four values from the ticket's `assigned_agent`, `owner`, `active_step` and `owner_revision`, with `""` and `0` for missing ones. A mismatch gets 409 and saves nothing.

```json
{"agent": "", "owner": "sam", "shown": {"agent": "builder", "owner": "", "step": "", "revision": 0}}
```

## Wait for other tickets

| Request | Result |
| --- | --- |
| `PUT /v1/threads/{id}/blockers/{blocker_id}` | `{id}` waits for the other ticket; safe to repeat |
| `DELETE` on the same path | Removes the link; safe to repeat |
| `GET /v1/threads/{id}/blockers` | `blockers` (must finish first) and `blocks` (wait for this one) |

You must be able to change the first ticket and open the second. Blockers you cannot open appear as one entry with only a `relation_id`; use it in place of `{blocker_id}` to remove them all.

Lists and tickets return `blocked_count`, `blocked_by_title` (one visible blocker), `start_pending` and `start_reason`:

| `start_reason` | Do this |
| --- | --- |
| `needs_assignment` | Assign an available agent |
| `cannot_start` | Check the project and the person's access, then assign again |

A ticket keeps at most 20 links. A new one replaces the link to the oldest finished blocker, so reopening that blocker no longer holds the ticket. Links end when the ticket starts or completes.

## Tasks

| Request | Result |
| --- | --- |
| `GET /v1/threads/{id}/tasks` | The tasks in order. For a [build and check](ticket-build-check.md), the submitter and current owner get two read-only tasks with their runs and reports instead |
| `POST /v1/threads/{id}/tasks` | Adds one. Set `person` or `agent`, not both |
| `POST .../tasks/start`, `/stop` | Start in order or cancel queued and running tasks |
| `POST .../tasks/{task}/retry` | Try an unsuccessful task again |
| `PATCH /v1/threads/{id}/tasks/{task}` | Changes text, assignee, place or dependencies |
| `DELETE /v1/threads/{id}/tasks/{task}` | Removes it if it has no runs |
| `POST …/{task}/complete`, `/skip`, `/reopen` | Finishes it, skips it or opens it again |

| Limit | Value |
| --- | --- |
| Tasks in a ticket | 30 |
| Text | One line, 1–500 characters |
| `result` of a task | 2,000 characters |

Every change needs an `Idempotency-Key`. A change to an existing task also needs its `revision` in `If-Match`. Moving a task does not change its `revision`: the last move wins.

Tasks wait for all earlier tasks unless specified. Skipping or removing one passes on its waits. Reopening also reopens completed dependents and keeps results.

Agent tasks need PostgreSQL and a remote Worker with `Factory-Ticket-Tasks: 1`. Runs use the starter's rights. Check `wait_reason` if nothing starts, for example after a reader completes a task.

For a changed GitHub issue, read the current issue and send its `issue_version` with Start. Retry also accepts this field. Only a person who may change the ticket can review the issue; without a body, both routes use the stored review.

**Who may change tasks:** whoever may change the ticket. The person of a task, if they can open the project, may complete it and reopen it after completing it themselves. With an API key, that person can read the task list but not the ticket.

**Merges and open tasks:** Factory checks for open tasks just before the merge.

| A task is added | Result |
| --- | --- |
| While GitHub merges | The pull request is merged, the ticket stays open and the approval gets 409 `merged_not_done`; complete the ticket after its last task |
| Before the Worker takes an approved folder change | Nothing is applied; approve again |
| While the Worker applies it | The change is applied and the ticket stays open |

## Error codes

All are 409 unless the table says otherwise.

| Code | Cause |
| --- | --- |
| `thread_closed` | The ticket is complete |
| `issue_changed`, `issue_unavailable` | The issue changed or GitHub could not confirm it. Read it again before starting work |
| `thread_blocked` | It waits for another ticket |
| `thread_changed` | The links changed during the request; read them again |
| `blocker_cycle`, `blocker_limit` | A circle, or more than 20 unfinished blockers |
| `blocker_state` | The ticket has started, or the blocker is finished or in another project |
| `tasks_open` | An open task stops completion or approval |
| `task_cycle`, `task_limit` | A circle, or more than 30 tasks |
| `task_waiting`, `task_finished`, `task_open` | The task is not in a state that allows the change |
| `task_forbidden` (403) | Someone else finished the task |
| `unknown_task` (400) | The named task is not in this ticket |
| `revision_conflict` | The task changed; the answer has the current list |
| `build_and_check` | A ticket cannot have both editable tasks and a build and check |
| `step_active`, `step_running`, `step_changed`, `step_partner` | See [build and check](ticket-build-check.md#change-a-step) |
| `not_plain`, `owned_by_other` | You cannot start working on it yourself: it has runs, is completed or has another owner |
| `merged_not_done` | The pull request is merged, but tasks are still open |
