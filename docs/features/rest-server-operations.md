# REST server operations

This guide applies to a local REST job-service instance; PostgreSQL-backed instances may share job storage. See [REST server setup and configuration](rest-server-config.md) for the current schema, [REST job server](../reference/rest-server.md) for shipped limits and trust boundaries, and the [REST API contract](../roadmap/rest-api-contract.md) for the target lifecycle. The published definition is the [OpenAPI specification](../openapi/rest-api-v1.json). Compatible API changes update the spec and info.version; incompatible API changes publish a new versioned document. For a single-host systemd deployment, see the [supervised deployment recipe](../guides/rest-server-systemd.md).

## Maintainer source map (current implementation)

Use this map to trace the shipped Job lifecycle; the target contract is not a source of current-behavior claims.

- **Admission → claim → execution:** [`Handler.createJob`](../../internal/api/handler.go) validates and admits through `AdmitAs`. `internal/jobs/manager.go` defines the shared [`Store` contract](../../internal/jobs/manager.go) and in-memory `LocalManager`; [`SQLiteStore.AdmitAs` / `ClaimNextAttempt`](../../internal/jobs/sqlite_store.go) and [`PostgresStore.AdmitAs` / `ClaimNextAttempt`](../../internal/jobs/postgres_store.go) implement durable admission and claims. [`Coordinator.worker` / `Coordinator.execute`](../../internal/worker/worker.go) run the claimed attempt. [`FactoryExecutor.executeWithAttemptResult`](../../internal/worker/factory_executor.go) creates a generation-specific workspace through `restworkspace.Manager.CreateAttemptRevisionContext` ([`internal/workspace/manager.go`](../../internal/workspace/manager.go)), runs [`Workflow.RunContext`](../../internal/workflow/workflow.go) with configured checks, and, when a provider is configured, publishes a GitHub pull request or GitLab merge request. The coordinator records the provider outcome before marking a provider-required Job successful.
- **Outcome and inspection:** [`Handler.getJob` and `Handler.getHistory`](../../internal/api/handler.go) serve detail and bounded history from [`LocalManager.Get` / `History`](../../internal/jobs/manager.go), [`SQLiteStore.Get` / `History`](../../internal/jobs/sqlite_store.go), or [`PostgresStore.Get` / `History`](../../internal/jobs/postgres_store.go). The process-level SQLite lifecycle coverage is `TestRESTServerProcessRunsConcurrentSQLiteJobsThroughProvider` in [`internal/server/runtime/runtime_e2e_test.go`](../../internal/server/runtime/runtime_e2e_test.go); workflow/check behavior is also covered by `TestFactoryExecutorRunsStagesAndChecksBeforeMarkingSuccessWithoutPublishing` in [`internal/worker/factory_executor_test.go`](../../internal/worker/factory_executor_test.go).
- **Separate recovery path:** `Handler.reconcileProvider` calls the runtime's explicit reconciliation callback, which uses [`FactoryExecutor.ReconcileInterruptedProvider`](../../internal/worker/factory_executor.go) and the read-only lookup of [`GitHubPublisher.Reconcile`](../../internal/provider/github.go) or [`GitLabPublisher.Reconcile`](../../internal/provider/gitlab.go) before recording a separate observation. It does not run the workflow or retry a provider write, and an observation does not change the failed/interrupted status or establish success. Startup resumes queued durable Jobs but classifies interrupted running Jobs for inspection; it does not replay them. See `TestRESTServerProcessReconcilesInterruptedJobsWithoutReplay` and `TestRESTServerProcessRecoversQueuedAndRetainsInterruptedRunningSQLiteJobs` in [`internal/server/runtime/runtime_e2e_test.go`](../../internal/server/runtime/runtime_e2e_test.go).
- **Worker topology:** [`runtime.Run`](../../internal/server/runtime/runtime.go) keeps all-in-one server workers enabled by default. PostgreSQL can instead use a workers-disabled API control plane with separate [`runtime.RunWorker`](../../internal/worker/runtime/worker.go) processes sharing the Store; this is not a fleet coordinator. `TestPostgresControlPlaneAndSeparateWorkerProcess` in [`internal/server/runtime/postgres_integration_test.go`](../../internal/server/runtime/postgres_integration_test.go) covers that topology.

## Health and readiness

- `GET /healthz` is a liveness probe. It returns `200` while the HTTP process can answer; it does not promise that job admission can succeed.
- `GET /readyz` is an unauthenticated readiness probe. It returns `200` only after startup initialization and successful health checks of configured dependencies. During startup, store/provider failure, or shutdown it returns `503`.
- Job API routes check readiness before processing requests. For SQLite, the store probe must acquire and roll back a write transaction, so an external write lock makes readiness return `503`; SQLite's configured five-second busy timeout can bound how long that probe waits. PostgreSQL readiness probes the configured database connection. A `503 not_ready` response means the request was not admitted; retry with the same `Idempotency-Key` after readiness returns.
- The handler admits at most four readiness checks at once across `/readyz` and all other API routes. This fixed process-local limit is not configurable. When all four slots are occupied, additional requests immediately receive the same sanitized `503` response rather than waiting for a slot. An admitted check uses a two-second request-derived context; the SQLite driver can remain in its configured five-second busy wait before returning from lock contention, after which the slot is released. Cancellation is passed to the dependency probe, but do not assume the SQLite driver's lock wait ends immediately on client disconnect. `/healthz` does not use readiness checks and remains a liveness-only response.

Keep probes on a trusted network boundary. They expose only bounded status—not credentials, filesystem paths, job contents, or provider diagnostics.

## Direct-request Threads

Authenticated clients may list bounded Thread summaries with `GET /v1/threads`, then create a direct-request Thread and its initial Job atomically with `POST /v1/threads` and inspect it and its stable ordered member Jobs with `GET /v1/threads/{id}`. List order is the board order, highest `position` first, which starts newest-first (see [Board fields and order](#board-fields-and-order)); operators use `before_sequence` and `snapshot_sequence`, while submitters are filtered to the Threads they created or are the current owner of (see [Who can use a Thread](#who-can-use-a-thread)) and use principal-bound opaque cursors. A submitter may add `scope=project` to list every Thread in the projects it may submit to; those rows carry `project` and `mine` (false for a Thread the caller neither created nor owns). `scope` is accepted only for submitters, and every other query parameter is unchanged. Every submitter can submit to every configured project, so every submitter sees every request in those projects. `scope=project`, the `read_only` detail and the smaller set of fields for other people's requests are dashboard projections, like the other dashboard-only views, and the OpenAPI description is intentionally unchanged for them. Someone else sees a request whose owner's agent is waiting on an answer as `in_progress`, never as `needs_answer`. The summary exposes Thread ID/status/timestamps/completion time; everyone who may open a Thread also gets a derived `title`, the first non-empty line of the first Job's task capped at 80 characters, so a task of one short line is readable in full by them. The creation and member-addition bodies accept only the same operator-configured repository alias and bounded task text; they do not accept issue metadata or additional policy. Thread creation also takes optional `sources` for a hand-off on a notebook; see [Notebooks](../reference/note-sources.md). The bodyless action `POST /v1/threads/{id}/complete`, for the Thread's creator, its owner or an operator, explicitly closes a Thread in any aggregate status and returns its inspectable snapshot; `completed_at` and `completed_by` identify the first completion. The bodyless action `POST /v1/threads/{id}/merge` approves a Thread for its submitter, current owner or an operator. The dashboard sends the quoted run ID in `If-Match` to reject a stale review; the server selects the latest run and project. A caller who sends no `If-Match` approves whatever change is newest when the request arrives. For successful work awaiting review with neither a pull request nor a folder change, approval records the approver and completes the Thread without changing files (HTTP 200, `merged: false`). An unavailable folder or unknown pull request state does not fall back to this action. Notebook changes keep their own review. For a projects-folder change Factory queues the latest successful run’s change for the Worker (HTTP 202). The Worker must confirm success before Factory closes that same request. The queue is in memory: after a Controller restart Factory does not replay or assume success. A durable store keeps the approval request in the discussion. Check the folder before retrying, because a Worker may already have copied the change. Only operators can use the direct folder actions, including Undo. For an answer without file changes, approval leaves any earlier pull request linked and untouched. For a GitHub change, approval merges the GitHub pull request of the latest succeeded Job with the server's GitHub access, and records one "Merged pull request #N" entry. When all delivered requests have merged at the recorded commits, Factory saves the approved merge and completes the Thread in one transaction. If the save fails, `merged_not_done` confirms that GitHub merged the change. Read the Thread again with GitHub connected to recover the review. It reads the review fresh, refuses while a reviewer asks for changes, runs one approval per Thread at a time and converges when repeated; each refusal has a stable `error.code` and a plain message (see the [OpenAPI document](../openapi/rest-api-v1.json)). `POST /v1/threads/{id}/jobs` atomically appends the next ordered Job, scopes `Idempotency-Key` to that Thread and authenticated principal, and replays a retained identical request without adding duplicate membership. Adding a Job to an open Done Thread reopens its derived status as In Progress; completed Threads reject new members. Thread-creation `Idempotency-Key` values are scoped to the authenticated principal and a Thread-specific namespace separate from `/v1/jobs`: same-key retries with the same normalized request replay the retained Thread and initial Job, a changed request conflicts, and a distinct key creates a distinct Thread. Both records use the existing Job admission capacity. A Thread uses the same store retention as its initial Job; replay is guaranteed only while the record and key remain retained. The separate allowlisted `factory issue-poller` path also admits each new eligible issue as a one-Job Thread in one PostgreSQL transaction, using retained issue provenance for dedupe and its bounded label ledger only for label-removal retries; it adds no HTTP/webhook route of its own. Separately, an optional GitHub `issues.labeled` webhook is available at `POST /v1/webhooks/github/issues`; it requires PostgreSQL storage and a current database-registered webhook owner for the exact source/trigger-label pair, verifies the raw-byte HMAC, configured repository (case-insensitive) and exact trigger label, and atomically admits one Thread with its initial Job. Both adapters check for an existing ticket by repository and issue number in that transaction. Neither starts another job when the issue has a ticket. SQLite webhook admission is unavailable, including direct store/API calls. It shares the PostgreSQL intake-owner registry with the poller, which prevents both adapters from owning the same exact source/label pair in the same database. See [GitHub issue webhook](../reference/github-issue-webhook.md) for its configuration and limits.
A new agent run makes the person starting it the ticket owner if nobody has chosen or cleared one. This includes the first Job, an agent assignment that starts work and a later run. A connected agent acts for its user. Factory records the person and time with the run and sends no self-assignment notice. Saving for later, replaying a request and importing a GitHub issue do not set a default owner. Existing tickets are not backfilled. Once one is assigned, summaries and details expose `owner` (a principal ID), `owner_name` (the public name, falling back to Admin for an operator or the ID for a submitter), and `owner_mine`; with no owner, `owner` and `owner_name` are omitted and `owner_mine` is false. Other people's rows carry the owner label but never the submitter, so an unassigned request shows other people no owner and no submitter. `GET /v1/people` lists the enabled submitters and operators a request may be given to, sorted by name, without tokens or roles. `PUT /v1/threads/{id}/owner` with `{"owner":"<id>"}` sets the label, and `{"owner":""}` clears it back to unassigned; the submitter, the current owner, or an operator may change it, a non-empty target must be an enabled submitter or operator, and repeating the same value changes nothing. The answer has the `revision` of the last owner change and the `earlier` choice. To take the change back, send the fields of `earlier` with `If-Match: "<revision>"`. While a build or check is queued or running, include `shown` in every owner write, including Undo. Copy `assigned_agent`, `owner`, `active_step` and `owner_revision` from the ticket you acted on as `agent`, `owner`, `step` and `revision`. A missing assignment during a step or a mismatch returns `409 revision_conflict`. Taking a step through `/agent` also requires `shown` and returns `409 step_changed` on a missing or stale assignment. This also restores that nobody had chosen yet, `{"owner":"","chosen":false}`, so the next person to start an agent becomes the owner. If the owner changed or work started since, the answer is `409 revision_conflict` and nothing changes. Being the owner gives access to that one Thread, as described in [Who can use a Thread](#who-can-use-a-thread), until the owner changes. Unauthorized and missing Threads both return 404.

Thread summaries and details also carry card fields from the latest Job. `outcome` is `failed` or `stopped` when that Job failed or was canceled, and anyone who can see the Thread sees it. Only the submitter and the current owner also get `project` (the repository alias), `agent` (the agent that claimed or was requested for the Job) and `failure_reason`, a fixed short text that appears only when Factory recognizes a safe cause, such as an unavailable sandbox or AI service; diagnostic output never appears here. While an open Thread waits for an answer (`needs_answer`), only the submitter and the current owner also get `question`, a one-line preview of the agent's question with whitespace collapsed and at most 200 characters, ending in an ellipsis when cut. Answering, completing or otherwise moving the Thread on removes it; other people and other operators never receive it.

For a terminal Job, the submitter’s dashboard Job and Thread details can include `run` with `service_label` (OpenAI, Anthropic, OpenRouter, Google, or “Other AI service”), `isolation` (`sandbox` or `process`) and `model`, which is omitted for runs from before Factory recorded it. Older results without this evidence, public Job JSON, other people's views and other operators’ Thread details omit `run`. The service and model are the ones selected for this attempt, not the current settings.

The shared operator key and named operators can inspect any Thread, and explicitly complete any Thread, but can append Jobs only to Threads they created or own. Named submitters can append to and explicitly complete only the Threads they created or own. A submitter may inspect any Thread in a project it may submit to: for a Thread it neither created nor owns, `GET /v1/threads/{id}` returns `read_only: true`, the Thread's title, and each Job's `pull_request` (URL and number, after success), `changes` and `changes_truncated` (once terminal), [`notes` and `notes_total`](agent-notes.md#project-memory-for-agents) (once terminal, only from notebooks the submitter can open), and its `verification` checks, and omits replies, questions, agent fields, progress, worker details, specifications and every control. An operator who starts the first run by assigning an agent can download its change and preview its files even without holding the ticket. Later runs have no such exception. Every append, completion, cancel, answer or download by anyone else returns the same 404 as a missing ID. Missing IDs and IDs outside the submitter's projects return 404. Status is a read-only projection: `todo` for a Thread with no Jobs yet (see [Tickets](#tickets)), `need_attention` for unknown or recovery-needed Job state, `in_progress` for queued/live-running work, and `done` when every member Job is terminal (`succeeded`, `failed`, or `canceled`). Done is not closure: completion never mutates Jobs or changes derived status. Completion and member admission serialize across independent SQLite/PostgreSQL connections: an append that commits first can be followed by completion; a completion that commits first rejects later new members with `409 thread_closed`. Exact retries of previously admitted members still replay idempotently. This Thread API slice also supports the separately configured GitHub `issues.labeled` webhook described in [GitHub issue webhook](../reference/github-issue-webhook.md); it does not provide general webhook/provider event ingress. The authenticated Inbox at `GET /v1/notifications` lists only the caller's notices. Factory records `done` and `needs_answer` notices for the submitter and the current owner with the Job transition, and one `assigned` notice for a person another person assigns the Thread to. Assigning it on replaces that notice. The dashboard's notices carry the Thread's `title` while the recipient may still open the Thread, and never its task, question or comment text. It records [comment notices](ticket-comments.md#comment-notifications) with the comment. Their status is `comment` and `count` gives the group size. Reads do not mark notices as seen on the server. Standalone Jobs, and scheduled ones from before runs had tickets, continue to use `/v1/jobs`; the dashboard route proxy remains job-only.

### Ticket state

Thread lists, details, completion responses, goal requests and digest rows include `state` alongside the unchanged run-based `status`. The first matching rule wins:

1. Completion or approval sets `completed_at` and makes the ticket `done`. Only explicit closure without approval can do this with an open question or a run still ending.
2. A failed latest run means `failed`. A canceled latest run or a stop in progress means `stopped`.
3. A pending question or a run needing attention means `needs_you`. A person who cannot see the question sees `working` instead.
4. With no runs, the state is `working` if the owner has started the ticket and `todo` otherwise.
5. Run status `done` without completion means `review`.
6. A visible queue wait means `queued`; other in-progress work means `working`. An unknown status defaults to `queued`.

### Who can use a Thread

A person holds a Thread when they created it or are its current owner. Holders have it in their own list, read it, get its events, notices and digest entry, comment, change its owner, agent, start and due dates, priority, labels, position, goal and assets, add Jobs, and complete or approve it. Lists, reads, notices, events and the digest use the same rule on every store.

Both holders see the whole [discussion](ticket-comments.md), including the first task, comments and agent replies. Assignment grants no access to other Threads, projects or credentials. When the assignment ends, the former owner loses that access, even to Jobs they started on the Thread. Those Jobs leave their Job list and requests for them return 404. The creator keeps access.

The creator reads and controls every Job in the Thread. A current owner who did not create it reads and controls only the Jobs they started. For a run the creator or someone else started, the owner sees the outcome (status, pull request, changed file names, checks and any pending question), but not the Job's specification fields, progress, logs, file contents or download. They cannot cancel or steer that run.

An operator may inspect, change, complete or approve any Thread. Even without holding it, an operator can assign an agent to a ticket. On an idle open ticket this starts a run under the operator's name. Only holders can send a new task through the follow-up endpoint, including when the caller is an operator. Operator access to Jobs is independent of assignment.

People with access to the project who do not hold the Thread can read its title and read-only fields and join the discussion. This holds for connected repositories, linked repositories, and projects and notebooks of the projects folder, which stay readable from the Worker's last report while the Worker is away. They see comments, follow-ups and replies, but not the first task beyond its title. Anyone without access gets the same 404 as a missing ID.

### Tickets

A ticket is a request written down before anyone runs it, like a card on a board. It has a task, a project and an optional owner (the person responsible), but no agent and no run, so it never uses a Worker. Its status is `todo` until its first Job is admitted. Its state shows whether a person has started or finished it. Assigning an agent to a `todo` ticket starts it: the ticket's task becomes its first Job with that agent, the ticket leaves `todo`, and the response carries the started Job. Assigning an agent again on an idle open ticket starts another run with the original task. During an ordinary run or an unanswered question, a person can change the agent for later work without starting a second run. On a [paired ticket](thread-model.md#build-and-check-on-one-ticket), an assignment replaces the queued agent, and clearing the agent skips the queued step. A running step cannot change. A person can finish a ticket without a run by completing it, and a follow-up sent to a ticket becomes its first Job. The owner and the agent are separate: the owner is always a person and keeps its rules, and the agent is a configured agent name or `automatic`.

`POST /v1/threads` with `"start": false` creates a ticket: a Thread with `task`, `repository` and an optional `owner` (an enabled submitter or operator, set as if the submitter assigned it), and no Job. The response is the usual `{thread, job, replayed}` with `job` set to null; `start` defaults to true, and `owner` and `backlog` are accepted only with `"start": false`. Set `"backlog": true` to keep the ticket outside the Todo column. Otherwise the ticket starts in Todo. Assigning a person preserves the choice. Starting work or completing the ticket clears it. A ticket rejects a non-empty `agent`, `sources` and `web_research` as `invalid_request`, and replays and key conflicts follow Thread creation. A Thread with no Jobs has status `todo`; the submitter, the owner or an operator can complete it, and a `POST /v1/threads/{id}/jobs` follow-up becomes its first Job. That first Job must use the ticket's project or the server returns 400 `invalid_request`. On the memory store, tickets count toward the retained-record limit; they are listed by the position they were created at. Thread JSON carries `task`, `repository` and `agent` for a ticket; dashboard rows carry `task` for the submitter and the owner only, and `assigned_agent` (the agent's name for the submitter, its label for anyone else, or `automatic`).

`PUT /v1/threads/{id}/agent` with `{"agent":"<name>"}`, `{"agent":"automatic"}` or `{"agent":""}` sets the Thread's agent. The submitter, the current owner, or an operator may set it; unauthorized and missing Threads return 404. An unknown or removed agent is 400 `invalid_request`. A completed Thread is 409 `thread_closed`. On an idle open Thread a non-empty agent queues a Job even if that agent is not ready yet. The Job runs with the ticket's task, submitted as the person who assigned it, who must be offered the ticket's project (400 `invalid_request` otherwise); `automatic` lets the Controller pick. Concurrent assignments start at most one Job. Later follow-ups that omit `agent` use it before the latest Job's choice; `""` clears it without canceling ordinary Jobs. The response is `200` with the dashboard `{thread, job, replayed}`, where `job` is the started Job or null. `Idempotency-Key` is optional: the same key and choices replay with `replayed: true`, and the same key with different choices is 409 `idempotency_conflict`. To change the owner and agent together or replace a queued step, send the [displayed assignment](thread-model.md) in `shown`. A stale assignment returns 409. Without a key, naming the agent that the ticket already has and that ran last starts nothing.

A person starts work with `PUT /v1/threads/{id}/working` and `{"working":true}`. The owner can start, or a person who may assign an unowned ticket to themselves can take it and start in one call. Nobody gets a notification. The owner, submitter or an operator can send `{"working":false}` to return it to Todo without changing the owner. Both calls return the same owner fields as `PUT /v1/threads/{id}/owner`, without `revision` and `earlier`. Repeating the call makes no change. Agents cannot use this route.

Everyone who can open the ticket sees `started_at` and state `working` until someone stops the work, changes or clears the owner, queues a run or completes the ticket. The time is then omitted. A hidden or missing ticket returns 404. Trying to start someone else's ticket returns 409 `owned_by_other`. A completed ticket or one with any run returns 409 `not_plain` for either call.

### Start and due dates

A Thread can have a `due_date` and a `start_date`, each a calendar day (`YYYY-MM-DD`) without a time zone. Everyone who can read the Thread sees them, and each is left out while it is not set.

`PUT /v1/threads/{id}/due-date` takes `{"due_date": "2026-12-30", "start_date": "2026-12-28"}`. `due_date` is required, and null or an empty string clears it. `start_date` may be left out, and then the start date stays; null or an empty string clears it. Both are saved in one write. A start after the due date is 400 `invalid_request`, also when only an earlier due date is given and the start is already set. The submitter, the current owner, or an operator may set the dates; anyone else gets 404. The answer has the Thread's `id` and its dates.

### Success criteria on a ticket

Use `criteria` to say what must be true for the work to be good. For example, add `"criteria":["The page opens on a phone","The printout fits on one sheet"]` to `POST /v1/threads`, with or without a first run. A ticket can have up to 30 lines. Each must be one line of 1 to 500 characters after trimming spaces. A bad line gives 400 and creates nothing. A retry with the same key and input does not add the lines again.

Anyone who can open the ticket sees `criteria` in order and `criteria_summary` with `open` and `total` counts in `GET /v1/threads/{id}`. The ticket list shows only the counts. With no criteria, both fields are absent. The submitter, current owner or an operator can change the list, even after completion. Their connected agents can too. A missing ticket and one you may not change both give 404.

`POST /v1/threads/{id}/criteria` with `{"text":"The page opens on a phone"}` adds a line at the end and returns it with 201. To choose its place, add `above` or `below` with the ID of another line on the same ticket. Use `PUT /v1/threads/{id}/criteria/{cid}/position` with just `above` or `below` to move it. `DELETE /v1/threads/{id}/criteria/{cid}` removes it and returns 204.

Use `PUT /v1/threads/{id}/criteria/{cid}` to change `text`, `checked` or both. Send the line's quoted revision, for example `If-Match: "1"`. A missing header gives 428. A stale revision gives 409 with `error.code` set to `revision_conflict` and the line in `current`. Both PUT routes return the saved line with 200. A checked line shows who checked it in `checked_by` (`id`, `name`, `kind`) and when in `checked_at`. Repeating a value keeps the revision and credit. Changing the words of a checked line clears its check.

When an agent reports a line done, Factory checks it in the agent's name only if the run succeeded without a stop request or a question and the line is still open at the revision the agent saw. A missing or conflicting answer leaves the line alone.

Checking a line never completes or approves the work. Open lines do not stop completion. If any remain, the answer to `POST /v1/threads/{id}/complete` includes their count as `open_criteria`.

### Assets of a ticket

The detail of a Thread lists what belongs to it as `assets`, at most 100 lines. Each line has a `group`: `changed` first, then `mentioned`, newest first within each group. A change takes precedence over a mention. A line has the fields of the [assets list](rest-web-ui.md#asset-ids), and `by`, `at` and `removable`. An asset you may not open, or one that is gone, is left out without a sign. With nothing to show there is no `assets`.

`PUT /v1/threads/{id}/assets/{asset_id}` with an empty body puts an asset on the Thread and answers its line. `DELETE` takes it off, answers 204 and keeps the asset itself. Both may be repeated. Putting back an asset that the work changed keeps it under `changed`, with its first credit and time. A deleted page can still be taken off by someone who may open its project. The submitter, the current owner, or an operator may use them, also on a completed Thread. A missing Thread or asset, one you may not open, and a Thread you may not change all give the same 404. A malformed ID and the ID of the Thread itself are 400.

**Mentioned** includes assets added with PUT and links such as `[Plan](#asset/A-12)` in the description, follow-ups, comments and agent replies the reader sees. Each read checks up to 200 distinct IDs in the text, newest messages first. Links in code do not count. A text link gives the time and author of the newest mention and makes the row non-removable even if someone also added it by hand. DELETE removes the stored link, not the text.

**Changed** includes the pull request or download. The notes and tickets that a run [hands in](rest-worker.md#new-notes-and-tickets) go on the Thread of that run, and so do the pages a kept notebook result adds, edits or renames. The newest run gets credit. A Thread records what its runs made whoever started them, so this needs no right to change the Thread, and each reader sees only the assets they may open. A connected agent can name the Thread when it makes a page or a ticket. `by` is then the agent. What a person took off stays off, also when a request is sent again.

If an asset cannot be put on the Thread, the asset and the result stay. A hand-in tries again with the Worker's next finish, for up to two minutes, and then ends without it. After a Keep or a hand choice, `POST /v1/folder/notebooks/{notebook}/results/{job}/keep` puts the pages there, even though it answers 409 `result_kept`. A hand choice sent again does so only with its first `Idempotency-Key`, in the next 15 minutes and while the server still runs. Only pages in the recorded changes of the run count. That list holds the first 50 changed files by name, so pages beyond it are not added. The Worker reports which pages changed when it kept the result. For an older Worker, Factory checks the recorded names against the pages still in the notebook.

The list also has the current pull request of the Thread (`kind` is `pull_request`), or without one the download of its newest result (`download`). They come from the runs, so they have no asset ID and nobody can take them off. You see them only where you also see the pull request or the download of that run. While a newer run works or a question waits for an answer, the pull request is not in the list. Its `state` is left out when GitHub was not asked.

### Calendar and events

`GET /v1/calendar` reads the events, dated tickets and coming schedule runs of a range of days, and `/v1/events` keeps the events. [Calendar](calendar.md) describes both.

### Work of a person or an agent

`GET /v1/users/{kind}/{id}/work` shows what one person or agent works on. `kind` is `person` or `agent`, and `id` is the one in the saved mention of a comment. The answer has the `user`, with the name shown now, an agent's responsibility as `role`, and `me` when it is you.

It has four groups, and a ticket is in one of them at most.

- `working`: the person has started the ticket or a run is queued or going.
- `next`: assigned and in Todo, outside Backlog. The earliest due date comes first, then the tickets without one, in the order of the board.
- `waiting`: a person must act. A result waits for approval, the agent asked a question, or the latest run failed or was stopped.
- `finished`: done, newest first.

A person's tickets are those assigned to them. `waiting` also has tickets they created that wait for them: questions, and results and failed or stopped runs when nobody is assigned. Only they and operators see those there. An agent's tickets are those assigned to it, and those whose latest run is its own.

A group has at most 20 tickets, and `finished` at most 5; `more` says that there are others you may open. Each ticket is a row as in the list of tickets, with the same rules about who sees what, so a teammate reads a pending question as `working`. A ticket a person started counts as that person's work, not as the work of an agent it names for later. Tickets you may not open are left out without a sign. An unknown, removed or disabled person or agent is 404 `user_not_found`. A connected agent cannot use this route.

### Board fields and order

A Thread carries four board fields, in lists and in details, for everyone who can read it. `backlog` is true for an unstarted ticket set aside for later. `priority` is `urgent`, `high`, `medium` or `low`, and `labels` is a list of short words; both are omitted while unset. `position` is always there, and a higher one sorts first. A Thread nobody moved has its creation time in microseconds, so an untouched board is newest first, and a new Thread always starts on top. Threads that existed before these fields keep the order they were listed in.

`PUT /v1/threads/{id}/priority` takes `{"priority": "high"}`, or null to clear it. `PUT /v1/threads/{id}/labels` takes `{"labels": ["Design"]}` with at most 5 labels of 1 to 24 characters, no two the same without regard to case; an empty list clears them. The submitter, the current owner, or an operator may use these routes and the next one, as for the owner label; anyone else gets 404. Each answers with the Thread's `id` and its board fields.

`PUT /v1/threads/{id}/position` takes `{"above": "<thread id>", "below": "<thread id>"}` and puts the Thread directly under `above` and directly over `below`. One of them may be null or left out. Include `"backlog": true` to move the ticket to Backlog or `"backlog": false` to move it to Todo. With either value, you can omit both neighbours to keep the current position. The move and position change together. The same rules as for starting work apply: the ticket must be unstarted and either yours or unassigned, otherwise the move returns 409 `cannot_move` for a caller who can edit it. A neighbour the caller cannot see gives the same 404 as one that does not exist. When both are given but no longer stand beside each other, `above` decides. The order is one for the whole server, so everyone sees a move. Moves run one at a time, and when no room is left between two neighbours the same transaction moves the Threads underneath down; their order does not change.

`PUT /v1/threads/{id}/owner` also accepts `backlog` alongside `owner`. The same move rules apply before the handoff. Both changes succeed together or neither is saved. You cannot combine `backlog` with an owner restore (`chosen`).

A list page is a slice of that order. `next_sequence` (inside the opaque cursor for submitters) is the position of the last row, and the next page holds the rows under it, while `snapshot_sequence` still keeps Threads created after the first page out of the later pages. A Thread moved to the top is therefore on the first page the next time the list is read. When someone moves a Thread between two page reads, a row that went up past the cursor is missing until the list is read again, and a row that went down can appear twice, so a client keeps one row per ID.

### Places on a project's canvas

`GET`, `PUT` and `DELETE` on `/ui/api/v1/project-groups/{id}/canvas`, or on `/ui/api/v1/project-folders/{alias}/canvas` for a folder that stands alone, read, change and forget where the cards of a project stand. A card is a folder, or a page, picture or request in it. Everyone who sees the project shares the places. A person sees and moves only cards of folders they can open, sees a request's card only when they can read the request, and is told of nothing else. Only dashboard sessions can use these addresses; API tokens get `404`.

`PUT` takes `moved`, the cards a person moved, and `rest`, the cards the browser placed by itself. A move always counts, and the last one wins. A card at rest gets a place only when it has none. One request holds at most 2,000 cards. `DELETE` returns the places it forgot, so that sending them back as `moved` undoes it; more than 2,000 take several requests. A folder keeps 5,000 places on a canvas, without those of requests, and the cards moved longest ago lose theirs first. The card of a request that the person cannot read, that does not exist or that belongs to another folder is passed over; the answer does not say so. Places are stored in the database, so they are in its backups. They go when their project is deleted or their folder leaves it. A renamed page gets a new card without a place. A server without a database answers `"editable": false` and stores none.

### Board event stream

`GET /v1/threads/events` is a Server-Sent Events stream that tells an open board which Threads to read again. It sends `ready` first, once it will see every later change, and then `threads` with `{"ids": ["<thread id>"]}` when Threads the caller can read were created or changed: a field, the order, a comment, a reply, the status or the state of a run. There is no replay, so a client reads the list after each `ready`. A connection gets at most one `threads` event a second with the IDs merged, and a comment every 15 seconds as a heartbeat. The stream never carries the ID of a Thread the caller cannot read, sends nothing when only such Threads changed, and holds no Thread content. Who can read a Thread is decided again for each event, by the same rule as the lists. While the server cannot read its projects to decide this, the stream stays open and sends no IDs; the changes follow once it can.

The stream also says who else has a ticket open. While a dashboard tab shows a Thread it sends `POST /v1/threads/{id}/presence` with `{"client_id": "<new for each opening>", "state": "open"}`, or `"typing"`, again every few seconds, and `"closed"` when it leaves. People who have the same Thread open then get a `presence` event with `{"id": "<thread id>", "people": [{"id": "ben", "name": "Ben", "typing": true}]}` within about a second of opening it and of each change. The list is empty when nobody else is there, and leaves out the person who gets it. It comes only on the stream, never in the answer to the `POST`; after a reconnect the stream sends it again. A tab counts for 15 seconds after its last word, and one person has at most 8 tabs. Only dashboard sessions can say they are there and get these events, and only for a Thread they can read; a person who loses that access hears nothing more about it. Nothing is stored. With several API processes, each knows only the tabs that speak to it.

A `canvas` event says that cards moved on a project's canvas: `{"project": "<id>"}`, or `{"folder": "<alias>"}` for a folder that stands alone. It goes to every dashboard tab of the people who see one of those cards at that moment, also of the person who moved them, and never to an API token. Several moves within a second can arrive as one event. A client reads the canvas again after each event and after each `ready`. With several API processes, the event reaches only the tabs connected to the process that took the change; the others see it when they read the canvas next. Nothing is sent when a folder leaves a project or a project is deleted.

A `calendar` event, with `{}` as its data, says to read the [calendar](calendar.md) again. It comes when an event the caller could see before or after the change is made, changed or deleted, or when a schedule in a project the caller can open is made, changed, paused, resumed or deleted. It goes to dashboard tabs and API tokens, and nothing is sent when only a hidden project's calendar changed. Tickets come as `threads`. With several API processes, only the clients of the process that took the change hear of it. A schedule that the server pauses by itself sends nothing.

A stream ends after 10 minutes, when the server shuts down, and within about a second of the dashboard session ending, whether by sign-out, expiry, a removed account or a password reset. One API process holds at most 256 of these streams, 16 for each person, counted apart from live pages and job events; more get 503 `stream_capacity`.

Changes made by another process on the same database count too, such as a separate Worker. However many people are connected, one API process watches the store once, and only while someone is connected. With PostgreSQL it keeps one connection that listens for notifications sent when a change commits, so it does not poll; a proxy that pools connections per transaction does not pass notifications on, so point Factory at PostgreSQL itself or at a session-pooling port. With SQLite it reads a small table of changed Threads once a second. When the server can no longer watch, for example after a lost database connection, it ends the streams, and clients reconnect and read the list again. A run whose Worker stopped renewing its lease shows as needing attention without any write, so that alone sends no event.

### When a schedule runs

A schedule has a `cron` of five fields and a `time_zone`, an IANA name such as `Europe/London`. The cron is read on the clock of that zone, so 09:00 stays 09:00 all year. Every time the server stores or returns is UTC. A create without `time_zone` means `UTC`, which schedules from before time zones also keep, and an edit without it leaves the zone as it is. A name the server does not know is refused with 400 `invalid_time_zone`.

When the clocks change, a time that does not exist that day runs at the next moment that does: 01:30 runs at 02:00. A time that comes twice runs once, the first time, so a schedule that repeats every few minutes pauses for the repeated hour.

### Who does the repeating work

A schedule has an optional `assignee`, sent on create and edit and returned in every schedule answer. It is one of `{"kind":"automatic"}`, `{"kind":"agent","agent":"claude"}` or `{"kind":"person","owner":"<principal ID>"}`. A create without it means `automatic`, and an edit without it leaves the assignee as it is, so older clients keep working. An unknown agent, or a person who cannot be assigned, is refused with 400 `invalid_request`. Who may see and change a schedule is unchanged.

- **automatic**: each occurrence creates a ticket whose Job any ready agent may take. While no agent is ready, occurrences are not started and are counted in `skipped_occurrences`.
- **agent**: each occurrence creates a ticket whose Job is for that agent only. If the agent is not ready, the Job waits in the queue and never moves to another agent. A waiting Job uses queue capacity like any other. While an earlier Job of the same schedule is still queued, including one from **Run now**, new occurrences are counted in `skipped_occurrences`, so an agent that was away does not return to a backlog.
- **person**: each occurrence creates a [ticket](#tickets) with the schedule's task, submitted by the schedule's owner and assigned to that person, with no Job. The person gets the usual assignment notice, in the Inbox and as a push where they turned that on, also when they made the schedule themselves. Only someone who presses **Run now** for themselves is not told. No agent needs to be ready.

The schedule is the plan, and the ticket is the work of one run. The schedule’s creator submits each agent run and becomes its ticket owner if still active, so it is on the Board, its notices come to the Inbox when the work is done, has failed or has a question, and the result is kept, approved or sent back like any other. The owner gets them only while they may open the project.

The ticket, its Job, its notice, the schedule-run record and the schedule's next time are saved in one database transaction, and a schedule can have only one record for each occurrence. A crash therefore leaves either nothing or all of it, and two servers that share PostgreSQL create one ticket between them.

A schedule for an agent, also an automatic one, waits for a person: while the ticket of its last timed run is not closed, timed occurrences are counted in `skipped_occurrences`, and schedule answers name that ticket in `open_thread_id`. This also holds for a run that failed. The next occurrence after the ticket is closed runs again. **Run now** always makes a ticket, and that ticket never holds the schedule back. Pausing, resuming or editing the schedule leaves it waiting, but moving it to another project does not. A schedule for a person never waits: each occurrence gets its own ticket, and one without a Job uses no queue capacity. Occurrences missed while the server is down follow the same rule for every assignee: they are counted in `skipped_occurrences` and not created later.

If the person is removed or can no longer be assigned, the ticket is still created, with no assignee, and schedule answers carry `needs_assignee: true` until someone else is chosen.

If the schedule's owner or assigned person can no longer open its project when a run is due, the schedule makes nothing and pauses itself once. Its answers then carry `pause_reason`, a short sentence, and its history shows a pause by `factory`. It stays paused until a person resumes it. `POST /v1/schedules/{id}/run` answers `409 schedule_blocked` meanwhile.

In `GET /v1/schedules/{id}/runs` and in the answer to `POST /v1/schedules/{id}/run`, every run has `thread_id` and `thread_url`. An agent's run also has `job_id`, `job_url` and the status of that Job. A person's has the status `ticket`, which stays after work on it starts; open the Thread for its progress. A run from before agents' runs had tickets has only the Job. **Run now** is refused with 503 `execution_not_ready` while no agent is ready, as a new request is, unless the schedule is for a person.

## Bounded job listing

Authenticated clients can rediscover retained job IDs with `GET /v1/jobs`. The shared legacy key and named operator credentials receive the operator-wide listing; named submitters receive only Jobs they started, excluding runs on Threads they no longer hold. The submitter response uses `{jobs, has_more, next_cursor}` rather than the operator's `snapshot_sequence`/`next_sequence` metadata. `next_cursor` is opaque, held in process memory, bound to the authenticated principal, expires after 15 minutes, and is invalidated on restart. The client selects this response explicitly with `factory rest list --mine`; `--cursor` is allowed only with `--mine`. Submitter cursors cannot be mixed with operator `after`/`snapshot` parameters. The endpoint is read-only and returns a summary containing only `id`, `status`, `created_at`, and `updated_at`; it never returns task/request text, provider details, events, logs, or paths. It includes queued, running (including interrupted durable-store jobs), and retained terminal records. SQLite and PostgreSQL keep every record; memory records may be evicted to stay within its bounded registry. Listing does not change job state, trigger recovery, or contact a provider.

Pages default to 50 entries and accept `limit=1..100`. Results are ordered oldest admission first using an immutable store admission sequence (not timestamps, which can tie). For the operator response, the first page captures `snapshot_sequence`; while `has_more` is true, pass its `next_sequence` as `after` and repeat the same `snapshot` and `limit`:

```text
GET /v1/jobs?limit=50
GET /v1/jobs?limit=50&after=<next_sequence>&snapshot=<snapshot_sequence>
GET /v1/jobs?newest=true&limit=50
```

Operators can add `newest=true` to read the newest jobs without paging through older ones. The page is still ordered oldest first, `has_more` says whether older jobs exist, and there is no `next_sequence`; it cannot be combined with `after` or `snapshot`. The dashboard's **Recent tickets** list uses it, so it shows the newest 50 however long the history is.

The operator first page also returns `next_sequence` only when another page is available. For submitter pages, `next_cursor` is an opaque, principal-bound token returned when another page is available; it contains no client-readable sequence and becomes invalid after server restart or 15 minutes. The existing operator pagination contract is unchanged. Both `after` and `snapshot` are required together, must be positive sequence values, and `after` cannot exceed `snapshot`; only `limit`, `after`, and `snapshot` are accepted for operator pages; submitter pages accept only `limit` and `cursor`. Invalid or repeated query parameters return sanitized `400 invalid_request`. Admission after the first page is excluded from that traversal, so it cannot shift page boundaries or cause duplicates; start a new request without cursors to see newer jobs. The snapshot freezes membership only: each page reports current status and `updated_at`, and records removed by memory retention may no longer appear. This is a bounded inspection view, not a transactional snapshot of all lifecycle fields.

## Following one job's events

Clients that need lower-latency updates may open authenticated, read-only `GET /v1/jobs/{id}/events` using Server-Sent Events. The route requires a known retained job and supports only `GET`. Lifecycle frames have a decimal `id` (the per-job event sequence), an allowlisted `event` name, and JSON `data` containing only `at` and `type`. Validated `stage_progress` frames additionally expose the allowlisted `stage` and `state`; a separate unsequenced `workflow_progress` control frame can report the current bounded stage/state summary. Raw event messages are intentionally omitted: task/request text, logs/transcripts, provider details/secrets, credentials, filesystem paths, and workspaces are never sent. Authenticated job detail/history also expose safe worker/boot labels and the latest bounded progress summary.

The stream reads the job and its bounded history again when its ticket changes, at most four times a second, and every 5 seconds in any case. It shares the one watch of the database that `GET /v1/threads/events` uses, so a quiet job costs almost nothing. With SQLite a change shows after up to a second. A job without a ticket, or a server whose watch has stopped, is read every 250 ms. Every read checks the caller's access before anything is sent, so a caller who loses it gets no newer event, and the stream ends within 5 seconds. Event sequence numbers increase monotonically for each job and are never reused when old bounded-history entries are evicted. Reconnect using `Last-Event-ID: <last-id>` to replay only later retained events. Replaying a retained cursor does not duplicate delivered IDs. If the cursor is ahead of current history, the request is invalid. If the cursor predates retained history, the route returns `409 cursor_expired`; if retention expires the cursor while connected, the server sends an `event: reset` frame and closes. If history was already truncated at initial connection, the route returns `409 cursor_expired` for an active job instead of implying a complete baseline; terminal jobs expose the available retained tail without claiming it is complete. If the terminal lifecycle event is no longer retained, the stream sends a synthetic `terminal_snapshot` control frame containing only the current terminal status, then closes. Control frames have no event ID and do not advance `Last-Event-ID`; clients should close their event source when they receive `terminal_snapshot` rather than reconnecting a completed job. In either case, fetch authenticated `GET /v1/jobs/{id}` and `GET /v1/jobs/{id}/history` to reconcile current status and the truncation marker. When the HTTP response is `409 cursor_expired`, reconnect without `Last-Event-ID` to begin from available retained events; when an in-stream `reset` frame is received, do not reconnect automatically from the expired cursor—first reconcile status/history, then reconnect without it. Terminal jobs with truncated history replay the available tail and close because no future events can appear; when the terminal lifecycle event was evicted, `terminal_snapshot` reports the current terminal status without exposing audit event content.

At most 16 streams are admitted process-wide; streams over capacity fail promptly with `503 stream_capacity`. Each stream sends a comment heartbeat every 15 seconds, expires after 25 seconds, and gives each network write a two-second deadline. Client disconnect, terminal closure, timeout, or write failure releases the slot promptly. No buffering grows with the number of events or connected clients. Stream clients should reconnect as needed; ordinary polling remains the explicit fallback and is unchanged. The same semantics are exercised against memory and SQLite stores. The OpenAPI schema and route are in the [API specification](../openapi/rest-api-v1.json). Named submitters create and manage their own schedules. Named operators can create schedules owned by their own principal ID and manage schedules across owners; the legacy shared operator credential retains cross-owner list/get/mutate access but cannot create schedules. Every answer that carries an active schedule (list, read, create, edit and resume) includes `next_run_at`, the UTC time of its next run; paused and removed schedules leave it out. Schedule mutation history has separate SQL-backed, metadata-only audit records. The `/v1/schedules/{id}/history` endpoint returns up to 50 records by default, accepts a maximum `limit` of 100, and uses `after_revision`/`next_revision` for ordered pagination. Audit records are never trimmed. Schedules created before the audit migration have empty history because the original actor is unknown; history records only actions committed after upgrade.

## Model use

`GET /v1/usage?from=2026-12-01T00:00:00Z&to=2027-01-01T00:00:00Z` groups retained finished runs with run details by project alias and agent ID. An empty agent ID means no agent was named. Give two RFC 3339 times up to 366 days apart. The first includes jobs created at that instant; the second excludes them. The server checks project access before counting, including the other projects of the same ticket.

Each group in `by_project` and `by_agent` shows `runs` and how many of them `reported` counts. The optional `input`, `cached` and `output` sums cover only reporting runs. A sum is absent if no run reported counts, any reporting run lacked that count, or the sum exceeds the largest safe JSON integer. See [what the Worker reads](rest-worker.md#model-use).

## Aggregate operational status

Authenticated clients can request `GET /v1/operations` with the same bearer token used for job routes. It returns only aggregate counts and configured capacity indicators, for example:

```json
{
  "retained_records": 12,
  "record_limit": 0,
  "queue_capacity": 8,
  "queued": 2,
  "running": 3,
  "succeeded": 5,
  "failed": 1,
  "canceled": 1,
  "queue_saturated": false,
  "recovery_needed": 0
}
```

`record_limit` is the memory store's `max_records`. SQLite and PostgreSQL report `0`, which means no limit, and `factory rest operations` prints `no record limit`. The response contains no job IDs, task or repository values, event history, provider data, or credentials. When worker mapping-file reload is enabled, it also includes only `worker_mapping_generation`, `worker_mapping_count`, `worker_mapping_reload_result` (`accepted` or `rejected`), and `worker_mapping_reload_at`; it never includes mapping identities, secrets, file paths, or raw errors. `recovery_needed` counts durable-store jobs found running without an active worker lease when this store instance opened; they may have external side effects and require explicit operator handling through the eligible disposition or read-only provider-observation actions below. Startup does not replay them. It is always zero for the volatile memory store, which starts empty. This endpoint is a snapshot for operational visibility, not a health/readiness probe or a correctness verdict. A store query error returns a generic internal error without storage details.

## Persistence and backup

Memory mode is volatile: jobs, idempotency keys, and history are lost on process restart. Use it for local development and tests, not as a durable queue.

With SQLite configured, the database file is the durable job/history store. Only one local REST server process may own a configured SQLite database at a time; another server opening that same database fails before performing startup recovery, so it cannot classify the active server's running jobs as interrupted. SQLite backup and portable recovery bundles are SQLite-only operations. With PostgreSQL configured, the database can be shared by the API control plane and separately launched `factory worker` processes. Set `workers_enabled: false` on the API server to disable local execution; omission/default preserves its existing local workers. Workers share admission, capacity, job state, fenced ownership, and attempt history through PostgreSQL. `limits.workers` is a global execution cap across all processes sharing this PostgreSQL database; every worker config, local-worker-enabled server config, and workers-disabled control-plane config must agree on its value. A workers-disabled control plane still cannot perform read-only provider observation for failed provider attempts: it has no retained worker workspace or provider lookup executor callback. Shared database or workspace storage alone does not fix the missing executor. Treat the observation endpoint as unavailable in this topology, investigate provider state manually, and retain the job and workspace artifacts. Memory and SQLite worker limits are process-local; SQLite remains single-server storage. Factory does not provide a fleet coordinator. PostgreSQL schema migrations and a database health probe complete before readiness. Goals add migration `0029_goals.sql` for SQLite and `0030_goals.sql` for PostgreSQL; both apply when the store opens. Tickets add `0034_tickets.sql` for SQLite and `0035_tickets.sql` for PostgreSQL. The SQLite migration rebuilds `factory_threads` so a Thread can exist without an initial Job; it runs with foreign key enforcement off on its own connection and commits only when `PRAGMA foreign_key_check` finds no violation. Store/DSN credentials are never included in runtime logs or sanitized errors. SQLite ownership uses a private per-user lock file keyed by the database file's device and inode, so hard-link aliases resolve to the same owner lock without interfering with SQLite's own database locking or administrative inspection. Lock files are retained after shutdown; do not remove them while a server may be running. Ownership is released on orderly shutdown and automatically when the owning process exits. This does not restrict administrative online backup access. Per-attempt workspaces live separately under `results/<job-id>/attempts/<generation>` and are not included in a database backup; provider observation after restore requires both persisted provider-attempt generation and its retained workspace. Preserve workspace data separately under the same private access controls when recovery after restore is required. Attempt workspaces are retained because cleanup cannot yet prove that their processes have stopped. The sweeper's existing completion-marker cleanup applies only to legacy job-keyed workspaces. Prefer SQLite's online backup API for a live service. A filesystem snapshot is safe only after a clean shutdown; ensure it captures a consistent database state rather than copying only the main database while WAL writes are active. Store backups in access-controlled, encrypted storage and periodically verify restore by reopening a copy in a disposable directory. Do not copy a live database file alone while writes may be in progress.

SQLite and PostgreSQL keep all finished jobs, threads, tickets, comments and Inbox notifications. Factory never deletes them on its own, and their number never causes a refusal: only a full queue (`queue_full`) or a storage error stops new work. Thread and job lists are read a page at a time from an index, so they stay quick as history grows. The database file or tablespace therefore grows with use; watch free disk space with your usual host or database monitoring, and back up regularly. The memory store still keeps at most `max_records` jobs and drops the oldest finished ones.

## Local REST MVP acceptance checklist

Use this checklist to verify the documented single-host job lifecycle after a clean checkout or before a local rollout. It exercises synthetic repositories, harnesses, and fake providers; it does not require GitHub credentials or make live provider writes. It is regression evidence, not a production restore drill or a security/sandbox guarantee.

- [ ] Run the documented local-only preflight test; it verifies diagnostics without starting a listener or creating configured state:

  ```sh
  go test ./cmd/factory -run '^TestServerDoctorProcessIsLocalOnlyAndReadOnly$' -count=1
  ```

- [ ] Verify volatile memory behavior across a real server-process restart. The job and idempotency record disappear; replaying the same key is a new admission:

  ```sh
  go test ./internal/server/runtime -run '^TestRESTServerMemoryPersistenceLostOnProcessRestartE2E$' -count=1
  ```

- [ ] Verify durable SQLite behavior and its failure/recovery boundaries: queued work resumes, interrupted running work is retained without replay, unavailable configured storage fails before listening, and backup/restore preserves inspectable records. The process tests use temporary state and synthetic workspaces:

  ```sh
  go test ./internal/server/runtime -run '^(TestRESTServerProcessRecoversQueuedAndRetainsInterruptedRunningSQLiteJobs|TestRESTServerProcessRejectsUnavailableSQLiteBeforeListening|TestRESTServerBackupRestoreProcessE2E|TestRESTServerProcessSQLiteWriteLockFailsReadinessAndAdmission)$' -count=1
  ```

- [ ] Verify authenticated lifecycle inspection/cancellation, recorded verification evidence, and required provider outcome using the process-level fake-provider tests:

  ```sh
  go test ./internal/server/runtime -run '^(TestRESTServerJobListingProcessE2E|TestRESTServerPerJobCancellationProcessE2E|TestRESTServerProcessRunsConcurrentSQLiteJobsThroughProvider)$' -count=1
  ```

- [ ] Verify first-party client `watch` follows lifecycle events, falls back to status/history polling when event streaming is unavailable, reconnects without duplicate events at terminal transition, and does not cancel the remote job when the observer exits. These process tests use an in-process test server and fake executor:

  ```sh
  go test ./cmd/factory -run '^TestRESTWatchProcess(FallsBackToHistoryWithoutDuplicateEvents|ReconnectsWithoutDuplicatingEventsAtTerminalTransition|CancellationLeavesJobRunning|SanitizesAuthReadinessAndStreamErrors)$' -count=1
  ```

- [ ] Verify deterministic production GitHub adapter behavior against GitHub-shaped test endpoints, including uncertain writes without post-write lookups/retries and the separate explicit read-only provider-observation operation. These tests use no credentials and do not contact GitHub:

  ```sh
  go test ./internal/provider ./internal/livegithub -run '^(TestGitHubPublisher(DoesNotInspectOrRetryAfterFailedCreateOrUpdate|LeavesLostCreateResponseUncertainForExplicitReconciliation|ReconcileRejectsMismatchedGitHubResponsesReadOnly|DoesNotLookupAfterAmbiguousCreate|DoesNotLookupOrRetryAfterForwardedCreateResponseIsLost)|TestCreateResponseLossTransportLeavesProductionPublishUncertainForExplicitReconciliation)$' -count=1
  ```

- [ ] Run the repository-required checks:

  ```sh
  make test
  make vet
  make build
  ```

**Recorded result (2026-10-17):** all targeted checklist commands passed locally, including the doctor preflight; process tests for memory volatility, SQLite restart/fail-closed/backup behavior, lifecycle/cancellation, and verification evidence; and deterministic GitHub adapter tests. `make test`, `make vet`, and `make build` also passed. These automated tests use temporary repositories/configuration and fake providers; no production restore drill or live GitHub validation was performed.

**Recorded local smoke run (2026-10-17):** from a temporary checkout, I generated private shared-key and operator-verifier files, ran `factory server doctor`, then started the built `factory server` with SQLite, a synthetic successful agent, and one configured verification check. The doctor reported valid config and local prerequisites. `/healthz` and `/readyz` returned success; authenticated HTTP submission returned a job ID; authenticated job detail/history/list showed a terminal `succeeded` job, a passed `check-01`, history `queued → running → succeeded`, and one listed record. The runtime log reported the selected SQLite backend. The test directory, config, credentials, database, and harness were temporary and deleted after the run. This validates the HTTP lifecycle with a deterministic local substitute, not an actual Pi coding-agent run or GitHub PR publication. Client watch behavior is separately exercised by the process tests listed above; these use an in-process test server rather than the local-server smoke.

Live GitHub validation remains separately owner-gated by issue #135 and is not required for this local acceptance. Ordinary local processes, worktrees, Nix shells, and containers are not sandboxes; run only repositories and harnesses trusted with the server account's authority. SQLite backups do not include separate workspaces, and interrupted running jobs are not automatically replayed.

## Per-job cancellation

Use bodyless bearer-authenticated `POST /v1/jobs/{id}/cancel` to request cancellation of exactly one job. A queued job is canceled before claim and execution and returns `200` with the canceled snapshot. A running job returns `202` with its still-running snapshot and `cancellation_requested: true`; its worker context is canceled, but the terminal status/history event is written only after the executor exits. Repeating while cancellation is pending returns the same `202` state and does not append another request event. A terminal or otherwise ineligible job returns `409 job_not_cancelable` unchanged. Wrong methods return `405` with `Allow: POST`; nonempty bodies return `400 invalid_request`; unauthenticated requests return `401 unauthenticated` (readiness can reject first with `503 not_ready`).

Cancellation is cooperative, not process shutdown, forced termination, rollback, or restart recovery. It affects only the selected job and does not cancel other workers. Canceled and ambiguous workspaces are retained; cancellation never closes a PR or undoes provider effects. If a provider attempt may have completed, Factory does not manufacture `canceled` or `succeeded`: the job remains `failed` for inspection and may use eligible read-only SQLite or PostgreSQL provider observation as a separate explicit action. A confirmed provider outcome already persisted remains authoritative. Memory cancellation state/history are volatile across restart; SQLite and PostgreSQL persist the cancellation request and audit history. Server shutdown remains a separate manager-wide lifecycle that cancels queued work and signals active workers; durable-store restart treats still-running records as interrupted and does not replay them. Closing one PostgreSQL server instance leaves queued jobs available to other instances.

## Restart and interrupted work

After restart, SQLite and PostgreSQL resume queued jobs because they were not claimed. A job found `running` without a live worker lease is marked as needing operator handling and is never automatically replayed: its workflow or provider operation may have partially completed. A PostgreSQL instance sharing a database does not classify jobs with active leases held by another instance as interrupted. Terminal records remain inspectable. Use authenticated `GET /v1/jobs/{id}` and `GET /v1/jobs/{id}/history` before deciding what to do; these actions do not accept caller-supplied evidence or PR identity.

SQLite and PostgreSQL also keep notebook live pages across a restart: each page's text, revision, step log (up to 1,000 steps), suggestions and comments, and the agents' delegations on them. A page's session is restored when it is next opened, not at startup; delegations still queued or working are followed again at startup, and one whose job no longer exists ends as failed. A store that cannot be read at startup fails the start. See [Notebooks](notes.md). The memory store does not keep them.

SQLite and PostgreSQL keep dashboard sign-ins across a restart too, as described in [the web UI guide](rest-web-ui.md#dashboard-sessions); an expired session is deleted at the next sign-in. A restart therefore does not sign people out; [End all sign-ins](rest-web-ui.md#end-all-sign-ins) says how to do that.

The request's owner sees the interrupted attempt as one that did not finish because Factory lost track of it, and can send it again with **Start again** or a follow-up. That adds a new queued job to the same request; the interrupted job is not claimed again, does not count against worker slots, and stays `running` until an operator records a disposition or reconciles it. The request's status then follows its latest job, so the board card no longer says it needs attention while the new job is queued or running or after it ends; an interrupted job makes the request need attention only while it is the latest job. The interrupted job still counts in the operator's `recovery_needed` total until it is resolved, and resolving it does not change the request's status or send a second finished notification.

| Action | Eligible job | Effect |
| --- | --- | --- |
| `POST /v1/jobs/{id}/disposition/failed` or `/canceled` | SQLite or PostgreSQL job this store instance classified as interrupted while `running`, with no persisted provider attempt or provider outcome | Atomically records only the chosen non-success status and fixed `operator_disposition` history event. Existing verification evidence is retained. |
| `POST /v1/jobs/{id}/reconcile` | SQLite or PostgreSQL job still `running` and classified as interrupted, or terminal `failed` job; a persisted provider attempt and retained workspace are required. Unavailable in a workers-disabled API control-plane process. | When a worker-enabled server runtime has the retained workspace and provider executor, performs a read-only provider lookup. An exact matching open PR (or GitLab merge request) is atomically stored as a distinct provider observation with one `provider_observed` event. Job status and provider outcome remain unchanged because the lookup cannot prove that a prior write has stopped. |

A persisted attempt or outcome, even if not marked uncertain, rules out status-only disposition. `canceled` and other terminal statuses are not provider-observation candidates. Active `running` jobs, queued jobs, jobs without a persisted provider attempt, jobs without a configured read-only provider, and jobs whose workspace is missing or invalid are ineligible for provider observation. Memory mode has no durable startup-recovery classification and rejects these recovery actions. In a PostgreSQL deployment with `workers_enabled: false`, the API process also rejects reconciliation because only worker processes hold the workspace and provider lookup executor; sharing the database or workspace files does not provide the absent executor callback. The handler returns sanitized `409 reconciliation_unavailable`; no remote reconciliation or provider mutation is attempted. Operators must investigate the provider and retain relevant artifacts. The API cannot turn caller-supplied evidence or a claimed PR into success.

In the web app, admins can also use **Settings › Activity › Interrupted runs** to inspect a run and record **Mark as failed** or **Mark as stopped** (`canceled`). The dashboard uses the same disposition checks, with an admin session, same-origin and CSRF checks. It returns 204 without the private snapshot. If Factory cannot read its record of a provider attempt, the dashboard offers a retry instead of either action. Provider lookup stays outside the dashboard.

Both REST actions require bearer authentication and an empty request body; no `Idempotency-Key` is required or used by these action routes. The first-party remote client exposes these existing routes as `factory rest disposition --confirm <failed|canceled> <job-id>` and `factory rest reconcile <job-id>`; disposition requires an explicit outcome and separate confirmation, while reconciliation remains a single explicit request. See the [REST job client guide](../reference/rest-client.md) for usage and sanitized output behavior. These are REST-server operations and do not change or recover local `factory job` detached workflows. A nonempty body or invalid disposition returns `400 invalid_request`; missing/invalid authentication returns `401 unauthenticated`; readiness failure returns `503 not_ready` before authentication; and wrong methods return `405 method_not_allowed` with `Allow: POST`. With a configured reconciliation callback/provider, an unknown reconciliation job returns `404 not_found`; if reconciliation is not configured or available, the handler returns `409 reconciliation_unavailable` before looking up the ID. Disposition returns `409 reconciliation_not_allowed` when the ID is unknown or not in this store's recovery-needed set. Other ineligible or unresolved cases return `409 reconciliation_not_allowed`; an unavailable lookup callback returns `409 reconciliation_unavailable`. Unexpected job/history reads return generic `500 internal_error`; lookup callback errors, including provider and atomic observation/audit write failures, map to `409 reconciliation_not_allowed`. Errors are sanitized and do not expose credentials, paths, or raw provider/store details.

Disposition returns HTTP `200` with the job snapshot. The durable-store transition is idempotent for an identical repeated disposition, but the HTTP route only permits jobs still classified as recovery-needed; after its first success that classification is cleared, so a repeated disposition request returns `409 reconciliation_not_allowed`. A conflicting disposition or stale/ineligible state also returns `409`. Provider lookup never returns success: an exact match atomically records a separate provider observation and bounded audit event, while status and provider outcome stay unchanged. An identical repeated observation does not add another audit event; a different observation conflicts. After an observation is recorded, repeating the provider lookup returns the existing unresolved result without another provider lookup or any harness or provider write. Observation and audit writes share one SQLite/PostgreSQL transaction. Disposition atomically records the selected failed/canceled status and fixed audit event. History is subject to the configured per-job event bound, with truncation indicated in the history response. SQLite and PostgreSQL do not evict terminal records or idempotency keys when their record cap is reached; they reject new admissions instead.

For an explicit provider observation, Factory verifies the configured repository checkout, the retained worktree's exact persisted branch and commit, and then asks the configured provider for a read-only lookup. It observes only exactly one open PR matching the configured repository, job-specific branch, persisted commit, configured base branch, and Factory job identity. It does not run the harness or checks, push a branch, or create/update a PR. An immediately visible match is not proof that a timed-out or interrupted in-flight write has stopped. The observation and its bounded audit event are stored atomically, but status remains `running` (for interrupted work) or `failed`, and no provider outcome is recorded. Missing, malformed, multiple, mismatched, or unavailable provider state leaves the job unresolved and retains its workspace and evidence. A failed durable-store write also fails closed. Disposition likewise records its status and audit event atomically; a repeat with the opposite disposition conflicts.

Inspect history and evidence before acting. Keep the job record and workspace; do not manually delete interrupted work or retry submission with a new key. The workspace remains separate from SQLite: the online backup command below backs up the database, not the workspace tree. A restored database without its corresponding retained workspace cannot perform provider lookup. Preserve workspace data separately under the same private access controls if recovery after restore is required; if it is missing, investigate rather than manufacturing a result. A provider observation does not create the protected completion marker used by workspace cleanup, so the observed workspace remains retained; failed, canceled, interrupted, and unresolved workspaces are also retained. Job records/history remain subject to configured durable-store record/history bounds. A provider observation is not merge approval or an independent correctness verdict; the agent and local execution are not sandboxed.

Ordinary submission does not resume failed work: the original idempotency key returns the existing record and a new key may admit duplicate work.

Select one command only after inspecting job status/history. The setup walkthrough above creates the private `/var/lib/factory/curl-headers` authorization file and sets `base_url`; use the inspected job ID. Every request is bodyless and accepts no caller evidence or provider identity. This walkthrough provisions the shared legacy operator key; when using named principal credentials, use a named operator token for these operator-only actions. For a job with no persisted provider attempt/outcome, choose one disposition (`failed` or `canceled`):

```sh
job_id='<inspected-job-id>'
curl --fail-with-body --silent --show-error --write-out '\nHTTP %{http_code}\n' --request POST --header @/var/lib/factory/curl-headers "$base_url/v1/jobs/$job_id/disposition/failed"
```

To choose `canceled`, replace `/disposition/failed` with `/disposition/canceled`. For an eligible persisted provider attempt, including a terminal failed job, use the read-only lookup (an exact match is observed but does not resolve the job):

```sh
job_id='<inspected-job-id>'
curl --fail-with-body --silent --show-error --write-out '\nHTTP %{http_code}\n' --request POST --header @/var/lib/factory/curl-headers "$base_url/v1/jobs/$job_id/reconcile"
```

A conflict or sanitized failure leaves unresolved work inspectable; investigate rather than retrying blindly.

### Reconciliation result and limits

Use this only after inspecting an eligible interrupted-running or terminal `failed` SQLite or PostgreSQL job and its history, confirming a recorded provider attempt, and verifying its retained workspace and expected PR identity. The walkthrough above creates the private `/var/lib/factory/curl-headers` authorization header file and sets `base_url`; set `job_id` to the inspected job ID in that same shell. The endpoint has no request body and does not accept caller-selected provider identity:

```sh
job_id='<inspected-failed-job-id>'
curl --fail-with-body --silent --show-error --write-out '\nHTTP %{http_code}\n' \
  --request POST \
  --header @/var/lib/factory/curl-headers \
  "$base_url/v1/jobs/$job_id/reconcile"
```

A provider lookup always returns a sanitized conflict because it cannot establish that a previous write is quiescent. An exact matching PR is stored as a durable observation, but the job remains unchanged (`running` for interrupted work, `failed` for an already-terminal job) and no provider outcome is recorded. Repeating the same match does not add a duplicate observation event. No harness or provider write is retried. Investigate rather than retrying blindly. Keep the header file private and remove it when finished.

Process-level regression tests use fake providers and verify abrupt interruption, authenticated bodyless recovery actions, restart durability, retained history/evidence/workspaces, no harness replay, no repeated provider create/attempt, and read-only lookup only. A separate real server-process per-job cancellation test verifies queued work is never executed, running cancellation waits for cooperative executor exit, only the selected job is canceled, and canceled workspaces remain retained without provider writes. Mismatched identity, provider outage, and durable-store write failures leave interrupted work unresolved; a no-attempt job can receive only a failed disposition. Matching provider lookups persist a separate observation and audit event without resolving the job. Separately, deterministic tests exercise the production GitHub REST adapter against `httptest` endpoints using GitHub-shaped requests and responses: failed or unverifiable create/update responses yield uncertainty with no post-write lookup or retry; the explicit provider lookup remains read-only. These adapter tests require no credentials and make no external writes. Together, these tests do not validate a live GitHub account; live account/repository tests remain deferred and are not required. A separate restart test abruptly stops a child server with one running and one queued job: restart resumes the queued job to success, leaves the running job inspectable without replay, and reports it through authenticated `recovery_needed` status. It confirms one harness execution for the interrupted job and one provider publication for the resumed job. Automatic reconciliation of interrupted running work also remains unimplemented.

## Limits and trusted boundary

Configure worker count, queue capacity, retained records (memory store only), request/task sizes, history, execution timeout, and workspace bounds for the host's capacity. Queue saturation rejects new work; retry only after capacity becomes available, using the original idempotency key.

The service runs its configured local workflow with the server account's authority. A process, worktree, Nix shell, or container is not a security sandbox. Keep API-key holders and configured repositories trusted; protect provider credentials and state files; use loopback by default. Before non-loopback exposure, put the service behind operator-managed network controls and TLS/authentication appropriate to the environment.

## Backup and restore

For the Docker Compose stack you start with `make up`, see [Back up and restore](../guides/compose-backup-restore.md). The commands in this section are for a server that uses SQLite.

### SQLite-only online backup

Create a consistent online backup while the server is running. This operation contains SQLite only; it does not snapshot the separate retained workspace tree. The destination directory must already exist and be private (owner-only permissions). Do not use the configured database path as the destination.

```sh
factory server backup --config /absolute/path/to/server.json --destination /secure/backup/path/jobs.db
```

The backup file is written with owner-only permissions. Restore by placing a copy at a new private database path, updating `persistence.path` in a disposable config, and starting the server with that config. Verify health/readiness and inspect representative job status/history. Do not point a live server at the source backup.

The process-level regression test exercises this command against a live temporary SQLite server using only synthetic requests and no provider configuration or credentials. It restores a copied backup under a separate private path and starts a second server; assertions cover terminal status, verification evidence, lifecycle history, idempotent replay, queued-job resumption, and non-replay of an interrupted running job. It also checks backup/restore file modes, CLI rejection of the live source and a non-private destination directory, and sanitized startup failure for corrupt SQLite content. Run the reproducible test with:

```sh
go test ./internal/server/runtime -run '^TestRESTServerBackupRestoreProcessE2E$' -count=1
```

This is automated disposable test evidence, not a claim that a production or deployed-service restore drill has been performed.

### Portable recovery bundle

A bundle pairs SQLite with the retained per-job result directories found for jobs in the database snapshot. It is a stopped-server snapshot: stop the REST server cleanly first, then run `factory server bundle create`. The command independently acquires the same database ownership locks as the server and fails closed if an owner is active or lock state cannot be verified. Stop all other processes that can modify the configured results tree as well; Factory does not coordinate a live workspace snapshot. SQLite consistency is checked with `PRAGMA integrity_check`.

The configured results base is selected from the same `XDG_STATE_HOME` (or `~/.local/state`) used by the service and includes only hashed configured repository directories and result directories corresponding to persisted job records. Retained workspace trees are copied as filesystem artifacts; `.git` worktree administrative links and repository-specific registration metadata are not made portable by this format. Unrelated paths, config, credentials, request bodies, provider identity, logs outside retained job result trees, and Git/provider server state are excluded. Each retained job's result tree is archived recursively as opaque artifacts, including legacy job-keyed contents and any per-generation `attempts/<generation>` worktree, state, output, and workflow logs. Protected completion metadata is included when present. The manifest remains version 1 and contains only format version, job ID, configured repository-directory digest, status, and whether the job's result tree is present. Interrupted/failed/canceled jobs and their artifacts are not replayed, rewritten, or filtered out. Jobs whose artifacts were already cleaned or are absent remain represented with `workspace=false`; eligible read-only provider observation still requires a usable retained workspace and configured provider after restore.

The destination must be a new path in an existing private directory, outside both the SQLite source and results tree. The single gzip/tar bundle is written to a private temporary file, synced, and atomically published without replacing an existing destination. Restore first validates archive structure and bounded manifest references, safe relative paths, private-file permission bits, workspace containment, and SQLite integrity. It then extracts into staging and atomically publishes to a new destination under an existing private parent. For example:

```sh
factory server bundle create --config /absolute/path/to/server.json --destination /secure/backup/factory-recovery.tar.gz
factory server bundle verify --source /secure/backup/factory-recovery.tar.gz
factory server bundle inspect --source /secure/backup/factory-recovery.tar.gz
factory server bundle restore --source /secure/backup/factory-recovery.tar.gz --destination /secure/restore/new-server
```

`inspect` prints only job IDs, statuses, opaque repository-directory digests, and workspace-presence flags; it does not print request text, secrets, or host paths. Restored files are arranged beneath the new destination at `factory/rest-server/jobs.db` and `factory/rest-server/<repository-digest>/results/<job-id>/...`. To use the database, point a disposable server config at that restored SQLite path and configure its workspace/results state base to the extracted tree as appropriate; do not point a live server at or overwrite the configured production state/results directory. This portability mechanism does not rewrite Git worktree administrative metadata to register retained worktrees against another checkout. The restored artifacts remain available for inspection; provider observation may be unavailable if the configured checkout/worktree identity checks do not pass. Never treat copying those directories as a guarantee of cross-host executable reconciliation.

The bundle CLI process test builds synthetic failed and interrupted jobs, moves the single bundle, verifies and inspects it, restores it under a distinct private path, and checks durable history and retained artifacts. Unit tests cover active ownership, unsafe destinations and paths, permissions, corruption, traversal, and failed creation leaving no published partial bundle. The command tests use a stopped synthetic SQLite store plus synthetic workspace directories; the result trees are not live Git worktrees or provider credentials. These are deterministic synthetic checks, not a production restore drill. A production restore drill must separately use an approved disposable target and verify its configured repository/worktree assumptions, service startup, representative inspection, and operational procedures; do not use production credentials or repositories for automated tests.

## Supervised single-host deployment

For a dedicated service-user unit with the installed binary, shutdown/start-rate behavior, readiness checks, and operational commands, follow the [systemd deployment recipe](../guides/rest-server-systemd.md). Keep this service as the only process owning its SQLite database; backup commands do not require starting a second server.

## Clean setup and first client request

This walkthrough is for a developer setting up a local server from a Factory source checkout. It does not install an agent or choose a distribution source for one: use only a harness executable you have independently selected, verified, and installed. Use a dedicated service account where practical: the server runs its configured workflow with that account's local authority, and neither the process nor a container is a security sandbox. Keep the repository, harness, config, API key, and any provider credentials operator-controlled.

### Build Factory and prepare a trusted repository

Install Go 1.26.12 or later, Node.js 24, Git, Python 3, and the local utilities used below (`make`, `openssl`, `curl`, and `install`). Obtain Factory from a source/origin you trust, then build and run the local CLI binary. This does not put `factory` on `PATH`; use the explicit `./bin/factory` path, or install/copy the binary to an operator-controlled location on `PATH` and verify that `command -v factory` resolves to it.

```sh
cd /path/to/factory
make build
./bin/factory help
```

Prepare the target repository as an exact Git working-tree root, not a subdirectory or bare repository. Use only repositories you trust with the server account's local authority. For an existing checkout, verify its root and current branch before configuring it. For a new checkout, choose a parent directory writable only by the service/operator account, obtain the repository from a trusted source, and verify its remote and branch before configuring it. For example:

```sh
install -d -m 700 /srv/factory/checkouts
git clone <trusted-repository-url> /srv/factory/checkouts/widget
git -C /srv/factory/checkouts/widget rev-parse --show-toplevel
git -C /srv/factory/checkouts/widget remote -v
git -C /srv/factory/checkouts/widget status --short --branch
```

If `/srv/factory/checkouts` is not writable by the account that will run Factory, choose a private parent directory owned by that account instead. For a provider-free smoke test, a new local Git repository can be initialized and given a local-only test commit; no remote is required.

The REST service requires a configured harness executable available to the service account. Install and verify that harness separately using its trusted installation instructions; do not assume `pi` or another agent is installed with Factory. It must run non-interactively with the configured fixed arguments and placeholders. A smoke test can use an operator-controlled synthetic harness instead of an agent, but that only validates the local REST lifecycle, not coding-agent behavior. Do not enable a GitHub provider for a provider-free smoke test.

1. Set the `repositories` map in the server config so the `widget` alias points to the exact Git working-tree root above; `widget` is the alias used by the sample request. The server rejects paths that are not the canonical checkout root. Set `harness.executable` to the verified harness executable and ensure it can run non-interactively as the service account.
2. Create private state and secret directories, then generate a fresh shared API key. These commands print no credential:

   ```sh
   umask 077
   install -d -m 700 /var/lib/factory /var/lib/factory/secrets
   install -m 600 /dev/null /var/lib/factory/secrets/api-key
   openssl rand -hex 32 > /var/lib/factory/secrets/api-key
   chmod 600 /var/lib/factory/secrets/api-key
   ```

   The shared API key is required; the strict server config also requires at least one enabled named operator with a private digest-verifier file. The following Python 3 example provisions an operator token directly into a private token file and writes only its SHA-256 digest to the matching verifier. It creates the destination exclusively and refuses to overwrite it:

   ```sh
   umask 077
   python3 - <<'PY'
   import hashlib, json, os, secrets, shutil, tempfile
   from pathlib import Path

   secrets_dir = Path("/var/lib/factory/secrets")
   final_dir = secrets_dir / "operator-auth"
   stage_dir = Path(tempfile.mkdtemp(prefix=".operator-auth-", dir=secrets_dir))
   published = False
   try:
       token = secrets.token_urlsafe(32)
       (stage_dir / "operator-token").write_text(token + "\n")
       verifier = {
           "version": 1,
           "principals": [{"id": "factory-operator", "token_sha256": hashlib.sha256(token.encode()).hexdigest()}],
       }
       (stage_dir / "operator-verifier.json").write_text(json.dumps(verifier) + "\n")
       (stage_dir / "operator-token").chmod(0o600)
       (stage_dir / "operator-verifier.json").chmod(0o600)
       try:
           final_dir.mkdir(mode=0o700)
       except FileExistsError:
           raise SystemExit("operator-auth already exists; inspect it and follow the credential-rotation procedure")
       published = True
       os.rename(stage_dir / "operator-token", final_dir / "operator-token")
       os.rename(stage_dir / "operator-verifier.json", final_dir / "operator-verifier.json")
   except BaseException:
       if published:
           (final_dir / "operator-token").unlink(missing_ok=True)
           (final_dir / "operator-verifier.json").unlink(missing_ok=True)
           final_dir.rmdir()
       raise
   finally:
       shutil.rmtree(stage_dir)
   PY
   ```

   The raw token is saved in `/var/lib/factory/secrets/operator-auth/operator-token` and is never printed; the server verifier is `/var/lib/factory/secrets/operator-auth/operator-verifier.json`. Set the example principal's ID to `factory-operator` and its `token_file` to the verifier path; the client token file path is used separately by `factory rest`. This is initial provisioning, not rotation. If interrupted, inspect for a leftover `.operator-auth-*` staging directory or incomplete `operator-auth` before retrying; do not remove files while a provisioning process may still be active. Keep both final files private and owned by the service user. If enabling GitHub PR publication, provision a least-privilege GitHub token into `/var/lib/factory/secrets/github-token` using the operator's secret manager. Do not put the token value in JSON, shell arguments, repository remote URLs, or task text. Credential files must be private regular files owned by the effective service user; restart the server after rotating them.
3. Create `/var/lib/factory/server.json` using the complete [server config example](rest-server-config.md) as a template. Replace the repository checkout, harness executable, API-key path, SQLite path, and (if enabled) GitHub token path and repository mapping with operator-selected values. Set the example operator's `token_file` to `/var/lib/factory/secrets/operator-auth/operator-verifier.json`; retain the raw token only in `/var/lib/factory/secrets/operator-auth/operator-token` for use by the first-party REST client. For a provider-free local smoke test, remove the entire `provider` object and its token-file requirement from the example. `/var/lib/factory` is private for the SQLite file and config. Keep the listener at its loopback default unless operator-managed network controls are in place. Run these commands as the account that owns the server state. With `umask 077` still set, create and edit the config file:

   ```sh
   $EDITOR /var/lib/factory/server.json
   ```

   The JSON uses fixed executable/argv values, including `{system_prompt}` and `{task}` exactly once each; do not replace these placeholders with shell text. The example's verification commands are trusted operator settings, not caller-supplied checks. Before startup, validate the complete schema and local prerequisites without opening the database, starting a listener, or running the harness:

   ```sh
   /path/to/factory/bin/factory server doctor --config /var/lib/factory/server.json
   ```

   The doctor output names failing config fields/categories only. For `config: invalid`, check the JSON syntax and required/allowed fields against the [server config reference](rest-server-config.md); do not paste config contents into an untrusted support channel. For `api_key_file` or `principals` verifier errors, confirm the corresponding file exists, is a private regular file owned by the service user, and follows the verifier schema in the [server configuration reference](rest-server-config.md). For `persistence.path`, create the parent directory with owner-only permissions and select a private absolute database path. For `repositories`, check that Git is installed and that each configured value is an existing canonical Git checkout root (for example, `git -C <checkout> rev-parse --show-toplevel`); do not change it to a subdirectory. For `harness.executable`, confirm the chosen executable is installed and available to the service user's `PATH`. If a provider token is configured, verify its private file; provider reachability is not tested by doctor. Do not make secrets or directories broadly readable to clear a diagnostic. Correct the underlying safe configuration and rerun doctor; if doctor reports valid but server startup fails, inspect only operator-controlled local config/state and follow the sanitized startup diagnostic.
4. Start the service as the account that owns the secret files and repository. Keep it running in this terminal or under the operator's process supervisor:

   ```sh
   /path/to/factory/bin/factory server --config /var/lib/factory/server.json
   ```

5. In another terminal, confirm liveness and readiness. Build a private curl header file without displaying the key, then submit one bounded request with a stable idempotency key. These API requests use `curl`; they do not require the Factory binary on this terminal's `PATH`.

   ```sh
   umask 077
   { printf 'Authorization: Bearer '; tr -d '\r\n' < /var/lib/factory/secrets/api-key; printf '\n'; } > /var/lib/factory/curl-headers
   chmod 600 /var/lib/factory/curl-headers
   base_url=http://127.0.0.1:8080

   curl --fail-with-body --silent --show-error "$base_url/healthz"
   curl --fail-with-body --silent --show-error "$base_url/readyz"
   curl --fail-with-body --silent --show-error --write-out '\nHTTP %{http_code}\n' \
     --header @/var/lib/factory/curl-headers \
     -H 'Content-Type: application/json' \
     -H 'Idempotency-Key: operator-smoke-001' \
     -d '{"repository":"widget","task":"Review the configured repository and summarize the current test status."}' \
     "$base_url/v1/jobs"
   ```

   A successful submission returns HTTP `202` with a job ID and inspection links; this confirms admission, not completion. Choose either the curl request above or the following CLI command for the first submission; do not run both expecting the same job, because the shared API key and named operator token have different idempotency scopes. For the CLI alternative, configure the [first-party REST client](../reference/rest-client.md) with the raw operator token saved at `/var/lib/factory/secrets/operator-auth/operator-token` and run `/path/to/factory/bin/factory rest submit --repository widget --idempotency-key operator-smoke-001 'Review the configured repository and summarize the current test status.'`; the client config points to the token file and server URL separately, and does not bypass server authentication. Then copy the ID returned by the chosen submission into `job_id` and use these authenticated requests to inspect that job and its bounded history.

   ```sh
   job_id='<job-id-from-response>'
   curl --fail-with-body --silent --show-error --header @/var/lib/factory/curl-headers "$base_url/v1/jobs/$job_id"
   curl --fail-with-body --silent --show-error --header @/var/lib/factory/curl-headers "$base_url/v1/jobs/$job_id/history"
   ```

   A terminal `succeeded` status is the completed-job result. When GitHub or GitLab is configured, it includes the confirmed pull request or merge request outcome; without a provider, the current server does not publish a PR. If a provider outcome is uncertain, inspect the failed job and follow the [reconciliation result and limits guidance](#reconciliation-result-and-limits) when it meets the durable-store eligibility checks. A matching provider lookup records an observation but leaves the job unresolved; retrying submission with the same idempotency key only returns the existing record. Remove the temporary header file when finished and never print or log it.

For durable deployments, also verify status/history after a clean restart and perform the [backup and restore drill](#backup-and-restore) using a disposable database copy. Never use production credentials or repositories for recovery tests.

This guide describes behavior available after the REST SQLite/PostgreSQL, separate worker, and provider changes. PostgreSQL supports a workers-disabled control plane and independently launched worker processes, but there is no fleet coordinator. Automatic recovery/replay of interrupted running work, and merge/release/deploy behavior, are not provided.

The online backup and portable bundle commands described below are SQLite-only and reject PostgreSQL configs. For the Docker Compose stack, which uses PostgreSQL, use `make backup` and `make restore` instead; see [Back up and restore](../guides/compose-backup-restore.md). Other PostgreSQL operators must use PostgreSQL-native backup and restore tooling and should validate restores in a disposable environment. For setup, including the PostgreSQL DSN field, see [REST server configuration](rest-server-config.md).
