# Ticket API

States, permissions and limits of a ticket, which the API calls a Thread. [Tickets and runs](../features/tickets.md) explains how runs follow one another, [Create, assign and tasks](ticket-assignment.md) has the requests that start work, and the [OpenAPI file](../openapi/rest-api-v1.json) has every field.

## States

Read `state` to know who acts next. The first rule that matches decides.

| `state` | When |
| --- | --- |
| `done` | Someone completed or approved the ticket. |
| `failed` | The latest run failed. |
| `stopped` | The latest run was canceled, or is being stopped. |
| `needs_you` | A question is open or a run needs attention. Callers who may not see the question get `working`. |
| `todo` | No run, and nobody started it. |
| `review` | The latest run finished, and nobody approved it yet. |
| `queued` | The run waits for a place. |
| `working` | A run is going on, or a person works on it. |

On a build-and-check ticket, a step that a person took is `working` or `todo`, whatever earlier runs did. `status` is the older field and follows the runs only. A successful run does not complete a ticket.

A Todo ticket can move to Backlog and back until work starts: otherwise 409 `cannot_move`.

## Permissions

The creator is the person who made the ticket. The owner is the person responsible for it now.

| Action | Who |
| --- | --- |
| See its title, fields and discussion in the web app | Anyone who may open its project and the projects of all its runs |
| Read the full first task | Creator, owner. An operator only with an API token, not in the web app |
| List and read tickets with an API token | Creator, owner, operator |
| Write in its discussion | Anyone who may open its project |
| Change priority, labels, place, dates, owner, criteria, assets or agent; complete; merge | Creator, owner, operator |
| Ask for more work with `POST /v1/threads/{id}/jobs` | Creator and owner only. An operator must be one of them. |
| Read and cancel its runs | The creator: every run. The owner: only runs they started, and the outcome of others. Operator: all, but in the web app only the outcome of others' runs |
| Start working on it yourself | The owner, or anyone who can assign it when it has no owner |

The creator and the owner must also still be able to open the project, and the projects of all its runs. When the owner changes, the former owner loses these rights, also for runs they started. Anyone else gets 404, so the answer does not show that the ticket exists. An admin can [limit who opens a project](project-access.md).

An agent connected with its own key can create, comment, assign, change and complete tickets. It cannot merge, start working as a person or choose a build-and-check step. It can ask for more work with a comment that has `start_work: true`. For a ticket imported from GitHub it sees "GitHub issue" instead of the issue's current text and criteria, but it can read earlier job requests that it has access to. [Keys of connected agents](connected-agent-keys.md#tools) has the full list.

## Success criteria

A ticket has at most 30 criteria of 1 to 500 characters.

| Request | Result |
| --- | --- |
| `POST /v1/threads/{id}/criteria` | Adds one. |
| `PUT /v1/threads/{id}/criteria/{cid}` | Changes its text or its check. Needs `If-Match` with its revision, such as `"1"`: 428 without it, 409 `revision_conflict` when it changed. New text clears the check. |
| `PUT /v1/threads/{id}/criteria/{cid}/position` | Moves it. |
| `DELETE /v1/threads/{id}/criteria/{cid}` | Removes it. |

Checked criteria do not complete a ticket, and open ones do not stop completion.

The criteria of a ticket imported from GitHub change only on GitHub: 409 `github_owned`.

## Dates

`PUT /v1/threads/{id}/due-date` sets `start_date` and `due_date`, both `YYYY-MM-DD`. A start after the due date gets 400. A date starts nothing and stops nothing.

## Limits

| Item | Limit |
| --- | --- |
| Title | 80 characters |
| Labels | 5, each 1 to 24 characters |
| Tasks | 30 |
| Tickets it waits for | 20 |
| Linked assets | 100 |
| `GET /v1/threads` page | 50, at most 100 |
| Work list of a person or agent | 20 in each group, 5 finished |

## Merge

`POST /v1/threads/{id}/merge` approves the latest result and completes the ticket. Only a person can send it: an agent cannot approve work.

| Result | Answer |
| --- | --- |
| Pull request on GitHub | Factory merges exactly the commit that the run delivered. |
| Merge request on GitLab | 422 `not_available`. Merge it on GitLab. |
| Change to a project in your folder | 202. A Worker copies the change, and the ticket completes when it succeeds. |
| Only an answer | 200 with `merged: false`. No file changes. |

Send the run ID that you reviewed in `If-Match`. **Without it you approve whatever result is newest.** If the server restarts while a folder change waits, it does not try again: look at the folder before you approve again, because the change may be there already.

## Event stream

`GET /v1/threads/events` is a server-sent event stream that says what changed. It takes no query and replays nothing: read the lists again after each connection.

| Event | Says |
| --- | --- |
| `ready` | The stream is open. |
| `threads` | IDs of changed tickets, at most once a second. |
| `notes` | Projects where a note or picture changed. |
| `calendar` | A date or schedule changed. |
| `presence`, `canvas` | Who has a ticket open; cards that moved. Web sessions only. |

Each caller hears only about projects they may open.

| Limit | Value |
| --- | --- |
| Streams | 256 for each server, 16 for each person; then 503 `stream_capacity` |
| Length | 10 minutes, then connect again |
| Ping | 15 s |

With several server processes, `presence`, `canvas` and `calendar` reach only people connected to the same process. With PostgreSQL the stream needs a [session connection](server-storage.md#database).
