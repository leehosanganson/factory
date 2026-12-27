# Controller Thread model

## Status

The current API already supports direct-request Threads, ordered Job membership, explicit completion, and an owner-filtered in-product notification inbox. It also has an optional GitHub issue webhook, but issue poller/webhook intake is deferred from the agreed Worker MVP. Current routes and ownership details are documented in [REST server operations](../features/rest-server-operations.md) and the [GitHub webhook guide](../features/github-issue-webhook.md).

The target Controller/Worker placement and harness boundary are in [Factory Worker MVP architecture](factory-unit-mvp.md). This contract focuses on the concepts and invariants to preserve, not route syntax.

## Threads, Jobs, and schedules

A Thread is a user-facing work context, not an operating-system thread. It groups one or more Jobs from a user's request and presents their derived status. It does not create a second queue or change Job lifecycle authority. Users can inspect Thread Jobs and results, append work while the Thread is open, and explicitly complete the Thread.

A recurring schedule is a plan: what, who and when. Each of its runs creates one new [ticket](#tickets), the work of that run. A schedule for any agent, or for a named one, creates the ticket with its first Job through the same admission, assignment, execution, and outcome path as a direct request, and its result is reviewed in the same way. A schedule for a teammate creates a ticket assigned to them and no Job. The Controller owns schedules, firing, and operator management through the required browser UI. The current API implements durable five-field cron in a time zone and revision-guarded mutations; detailed current behavior is in the [REST server guide](../features/rest-server.md) and [server configuration reference](../features/rest-server-config.md). The target MVP does not yet settle recurrence syntax or missed-run policy.

## Status, completion, and notifications

Thread status is derived deterministically from its member Jobs. It is **In Progress** while work is queued or running, **Need Attention** when a Job has unresolved recovery or needs a human decision, and **Done** when all member Jobs have outcomes and none needs attention. A Thread summary cannot change Job state or authorize cancellation, retry, or recovery.

Done is not closure. The owner explicitly completes a Thread; completion does not rewrite or cancel Jobs, and a completed Thread rejects new work. When an unclosed Thread becomes Done, the Controller creates one in-product notification for its owner. Notification reads do not change Job or Thread state. The inbox is not email, chat, or push delivery.

Access must preserve user ownership: users see and manage their own Threads; operator permissions do not make a Thread a shared queue. Admission and member appends use idempotency so retries do not duplicate work. Exact route, role, pagination, and transaction semantics are in the current REST operations guide.

## Tickets

A ticket is a Thread created without a run. `POST /v1/threads` with `"start": false` creates a Thread with `task` (required, with the same size limits as a request), `repository`, and an optional `owner`, and admits no Job. The response has the usual shape with `job` set to null. `start` defaults to true. Naming a non-empty `agent` with `"start": false` is `invalid_request`, because assigning an agent is what starts the work.

A Thread with no Jobs has the derived status `todo`. It is not completed, and the owner can still complete it. Once a Thread has a Job, its status is derived from its Jobs as before. Summaries and lists carry `task`, `agent`, and the `todo` status.

A Thread's `agent` is a configured agent name, `automatic`, or empty when no agent is assigned. `owner` keeps its meaning: it names a person and is a label only.

`PUT /v1/threads/{id}/agent` with `{"agent":"<name>|automatic|"}` sets the agent. The submitter, the current owner, or an operator may set it; anyone else gets 404. An unknown agent is 400 `invalid_request`, a known agent that is not ready is 409 `agent_not_ready`, and a completed Thread is 409 `thread_closed`. The `Idempotency-Key` header is optional: a replay with the same key and body returns the same answer with `replayed: true`, and the same key with a different body is 409 `idempotency_conflict`.

On a `todo` Thread, setting an agent atomically admits the first Job with the ticket's task, as the Thread's submitter, through the same admission path as a Thread created with a run. Concurrent assignments start at most one Job. On a Thread that already has Jobs, it only pins the agent, and later follow-ups that name no agent use it. Setting `""` clears the agent and never cancels a Job. The response is `{thread, job, replayed}`, where `job` is the Job the assignment started, or null.

## Boundaries

- Threads group work; Jobs remain the units of admission, assignment, execution, cancellation, and outcomes.
- The Controller assigns Jobs. Users cannot select a Worker or one of its locally configured harnesses in a request.
- Each run of a schedule creates a new ticket, for an agent as for a teammate. Schedules do not add work to an existing Thread.
- The MVP does not require issue poller or webhook intake, automatic Thread closure, external notification delivery, or multi-harness collaboration within a Job.
- Factory makes no sandbox or security-isolation guarantee. Operators own repository, harness, credential, and deployment risk; bounds and cancellation do not contain hostile code.

This is target guidance, not a claim that the Controller-mediated Worker architecture or its browser workbench has shipped.
