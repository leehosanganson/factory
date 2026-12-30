# Tickets and runs

A ticket is a Thread in the API. The Thread keeps the task, assignment, [discussion](ticket-comments.md) and ordered runs together. Each run is a Job. A person can complete the ticket without running an agent, and a successful run does not itself approve the change. Project access and the caller's role determine what the caller may read or do. See the [web app](rest-web-ui.md) and [API](../openapi/rest-api-v1.json).

## Tickets

To plan work before assigning an agent, create a ticket without a run. `POST /v1/threads` with `"start": false` creates a Thread with `task` (required, with the same size limits as a request), `repository`, optional `criteria` and an optional `owner`, and admits no Job. The response has the usual shape with `job` set to null. `start` defaults to true. Naming a non-empty `agent` with `"start": false` is `invalid_request`; assign the agent separately to choose whether to start work.

A Thread with no Jobs has the derived status `todo`. It is not completed, and the owner can still complete it. Once a Thread has a Job, its status reflects the work and the review decision. Summaries and lists carry `task`, `agent`, and the `todo` status.

A Thread's `agent` is a configured agent name, `automatic`, or empty when no agent is assigned. `owner` identifies the user responsible for the ticket.

`PUT /v1/threads/{id}/agent` with `{"agent":"<name>|automatic|"}` sets the agent. The submitter, the current owner, or an operator may set it; anyone else gets 404. Unknown or removed agents get 400 `invalid_request`. Assignment checks project eligibility, not agent readiness. A completed Thread gets 409 `thread_closed`. The `Idempotency-Key` header is optional: a replay with the same key, agent and start choice returns the current Thread and the original Job, if any, with `replayed: true`, and the same key with a different agent or start choice is 409 `idempotency_conflict`.

**Assigning an agent can start another run.** On an idle, unblocked open ticket, a non-empty assignment starts a Job as the person making the assignment, even after earlier runs. It uses the first run’s task, or the ticket task if there are no runs. Without a key, repeating the current assignment when it matches the last run does not start another Job. During a run or an outstanding question, assignment only selects the next agent. A person can send `"start": false` to change the assignment without starting work. Setting `""` clears the agent and never cancels a Job. The response is `{thread, job, replayed, start_pending}`, where `job` is the Job the assignment started, or null.

## Build and check on one ticket

On a PostgreSQL Controller with remote Workers, create a ticket with `start: false`. A person who can assign work can then use `PUT /v1/threads/{id}/agent` with `{"agent":"builder","checker":"tester"}`. Choose two different configured names. A pair requires an `Idempotency-Key` header. Reuse it when retrying Start, even if the pair has finished. The ticket must be open, idle, unblocked and use Worker sessions. Leave out `checker` for an ordinary assignment. The agents can run on different [Workers](rest-worker.md#host-sandbox) for published changes. Unpublished files still need the computer with the ticket workspace.

The Controller admits each step as a normal run on the same ticket. It records the result and queues the next run in one transaction. The next run waits its turn. Stopping, assigning a different agent, completing the ticket or asking a question interrupts the automatic handover. Closing a goal does not close its tickets. A person can start another pair with a new key after a question or a dispute. Ordinary follow-ups are single runs.

The submitter and owner get `thread.steps` in the dashboard detail and assignment response. Each admitted step gives `job_id`, `kind` (`build` or `check`), `agent`, `builder`, `checker`, `state` (the run status) and `round` (1 or 2). A queued step can report `wait_reason: needs_step_worker` (update the Worker), `agent_unavailable` (no ready agent) or `worker_unavailable` (no eligible computer for this project or workspace). The assigned agent follows the active step. Approval stays with a person.

A check returns `report.answer` (`good` or `needs_changes`) and `report.results`, one `{id, revision, passed, proof}` for each success criterion, or an empty list if there are none. The check does not tick or change the criteria. Changed criteria make the proof `stale`. For a published change the report records the commit. Dashboard detail also marks the proof stale when the provider reports a different head during review. An unavailable provider does not confirm freshness.

An unclear answer, missing proof or changed criteria during a check asks the person what to do. The first request for changes goes to the builder, then back to the checker. A second request for changes or a return without file changes asks the person. A good check never merges or completes the ticket.

## Waiting for other tickets

Use `PUT /v1/threads/{id}/blockers/{blocker_id}` to make an unstarted ticket wait for another unfinished ticket in the same project. You must be able to edit the first ticket and open the second. Tickets cannot wait for themselves or form a cycle. One ticket can wait for at most 20 unfinished tickets; one more gets 409 `blocker_limit`. Use `DELETE` on the same path to remove the link. Both changes are safe to repeat. The ticket history records additions, removals and when the last blocker clears, as `status` entries.

`GET /v1/threads/{id}/blockers` returns `blockers` (what must finish first) and `blocks` (tickets waiting for this one). Each visible ticket has an ID, asset ID and title. All blockers you cannot open appear as one entry with only an opaque `relation_id` and count as one. An editor can use that value instead of a blocker ID to remove them all at once. If the links keep changing, the server returns 409 `thread_changed`. Lists and details give `blocked_count` and, for one visible blocker, `blocked_by_title`.

The waiting ticket stays in Todo. A start, move to Working or completion gets 409 `thread_blocked`. Assigning an agent instead saves the start and returns `job: null` and `start_pending: true`. Changing the agent replaces the request. Clearing it, changing the owner or using `start: false` cancels the pending start. So does an agent handing the ticket over when a person must start it. A hand-over that is refused changes nothing.

Explicitly completing or removing the last blocker releases the ticket. A successful run awaiting review, a failed or stopped run and closing a goal do not release it. A person must start their own work. The Controller queues a requested agent as the person who requested it, shortly after the release, retrying when the queue is full and after a database restart. A project or agent that no Worker has reported since the Controller started keeps the start waiting until one does. If `start_reason` is `needs_assignment`, choose an available agent. For `cannot_start`, check the project and the user's access, then assign again. Factory checks the access and account of the person who asked again at the moment the work starts.

If you undo the completion of a blocker, a ticket that has not started waits for it again, together with its saved start. A ticket keeps at most 20 links: a new one drops the link to the oldest finished blocker when there is no room, and undoing that completion no longer holds the ticket. A ticket that has already started stays as it is: its links are removed when it starts, moves to Working or is completed.
