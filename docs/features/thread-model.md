# Tickets and runs

A ticket is a Thread in the API. The Thread keeps the task, assignment, [discussion](ticket-comments.md) and ordered runs together. Each run is a Job. A person can complete the ticket without running an agent, and a successful run does not itself approve the change. Project access and the caller's role determine what the caller may read or do. See the [web app](rest-web-ui.md) and [API](../openapi/rest-api-v1.json).

## Tickets

To plan work before assigning an agent, create a ticket without a run. `POST /v1/threads` with `"start": false` creates a Thread with `task` (required, with the same size limits as a request), `repository`, optional `criteria` and an optional `owner`, and admits no Job. The response has the usual shape with `job` set to null. `start` defaults to true. Naming a non-empty `agent` with `"start": false` is `invalid_request`; assign the agent separately to choose whether to start work.

A Thread with no Jobs has the derived status `todo`. It is not completed, and the owner can still complete it. Once a Thread has a Job, its status reflects the work and the review decision. Summaries and lists carry `task`, `agent`, and the `todo` status.

A Thread's `agent` is a configured agent name, `automatic`, or empty when no agent is assigned. `owner` identifies the user responsible for the ticket.

`PUT /v1/threads/{id}/agent` with `{"agent":"<name>|automatic|"}` sets the agent. The submitter, the current owner, or an operator may set it; anyone else gets 404. Unknown or removed agents get 400 `invalid_request`. Assignment checks project eligibility, not agent readiness. A completed Thread gets 409 `thread_closed`. The `Idempotency-Key` header is optional: a replay with the same key, agent and start choice returns the current Thread and the original Job, if any, with `replayed: true`, and the same key with a different agent or start choice is 409 `idempotency_conflict`.

**Assigning an agent can start another run.** On an idle, open ticket, a non-empty assignment starts a Job as the person making the assignment, even after earlier runs. It uses the first run’s task, or the ticket task if there are no runs. Without a key, repeating the current assignment when it matches the last run does not start another Job. During a run or an outstanding question, assignment only selects the next agent. A person can send `"start": false` to change the assignment without starting work. Setting `""` clears the agent and never cancels a Job. The response is `{thread, job, replayed}`, where `job` is the Job the assignment started, or null.
