# Comments and live notes API

How comments, replies and notes to a running agent look in the API. [Ticket comments](../features/comments.md) has the rules for people; the [OpenAPI file](../openapi/rest-api-v1.json) has every field.

## Post a comment

`POST /v1/threads/{id}/comments` needs one unique `Idempotency-Key`. Repeat the same key and body to get the saved entry, including its `started_job_id`. The same key with another body, target or `stop` gets 409.

| Field | Rule |
| --- | --- |
| `body` | Required, 1–4,000 characters after trimming; a note to a running Job at most 8,192 bytes |
| `start` | `false` starts nothing and asks for no reply. A [connected agent](../guides/connected-agents.md) must send `true` to start work |
| `reply_only` | `true` asks the mentioned agents for a reply and never starts a run; people only, without `start` or `steer_job_id` |
| `steer_job_id` | The running Job that gets the note; not for connected agents |
| `stop` | `true` with `steer_job_id` stops that Job and starts a follow-up with this text |

```json
{"body": "Keep both versions.", "steer_job_id": "<running Job ID>"}
```

| Status | Cause |
| --- | --- |
| 400 | Empty or too long body, or fields that do not go together |
| 403 | You may not steer or stop this Job |
| 404 | You started the run but no longer hold the ticket and are not an operator |
| 409 `not_running` | The Job has ended; no follow-up starts |
| 409 `thread_blocked` | The comment would start a ticket that waits for another |
| 429 | More than 20 comments in a minute |
| 503 `agent_unavailable` | No agent can take the work; nothing was saved |

With `stop`, a queued Job stops at once and a running one when its agent ends. The instruction is `pending` until then. If the Job had already ended, the answer has `already_finished: true` and an idle ticket starts the follow-up immediately. When no follow-up can start, the text becomes a `next_run` note.

SQLite and PostgreSQL keep comments and instructions across restarts. In memory, only the latest comments up to the record limit stay.

## Read the discussion

`GET /v1/threads/{id}/entries` returns `entries`, `has_more` and `next_cursor`. Send the cursor as `after`; `limit` is 1–100, default 50. Start again from the first page when a cursor is no longer present.

| Field | Meaning |
| --- | --- |
| `job_id` | The Job that the comment started |
| `delivery` | `none`, `next_run`, `pending` (stop instruction), `delivered` or `omitted` (did not fit the [prompt limits](agent-context.md#limits)) |
| `delivered_job_id` | The Job that received the note |
| `live_state` | See below |
| `mentions` | People and agents that the server found in the text |
| `skipped_replies` | Agents that gave no reply, each with a reason |
| `reply_state` | `pending`, `done` or `failed`. `created_at` moves to the finish time when a reply ends |
| `reply_to`, `requested_by` | The comment that asked for a reply, and its author |
| `steerable_job_id` | The running Job you may steer |
| `steerable_now` | `true` when a note can reach that Job's agent now |

## States of a live note

`delivery` stays `next_run` until the agent has the note.

| `live_state` | Meaning |
| --- | --- |
| absent | An ordinary note; waits for the next run |
| `waiting` | The running Job can take it, or a Worker is delivering it |
| `live` | The agent received it |
| `uncertain` | Delivery could not be confirmed. The next run gets it, marked `may-have-been-seen` |

## Delivery rules

| Rule | Value |
| --- | --- |
| Agents that take live notes | Pi, Claude, Codex and OpenCode, on the host and in the Docker sandbox |
| Never live | Notebook Jobs, Gemini, Workers without `live_notes` |
| Wait before an interruption | 5 seconds after the newest note, at most 15 after the oldest |
| Interruptions for one Job | 3; later notes wait for the next run |
| Time and model budget | Shared by all turns of the Job; a note never extends them |

- Stopping a Job and its time limit always win over a note.
- Notes close before checks and publishing begin.
- A note can reach an agent twice after a crash, but is never lost silently.

## Delivery by a Worker

1. The Worker asks for waiting notes about every two seconds. The store gives it a batch for its current attempt only, and marks the notes as being sent.
2. It stops the agent's turn and starts the same session again with the notes.
3. It acknowledges the batch after the new process or container has started. Repeating this is safe.
4. If the agent got no input, the Worker gives the batch back and the notes wait for the next run.

A lost Worker, an ended Job or a new attempt turns an unacknowledged batch into `uncertain`. The store refuses an acknowledgement from an older attempt.

If a second sandbox container does not start, the Job fails and its notes wait. If the first container's work cannot be kept, the agent starts again from the last kept files with the task and all notes, and the Job takes no more.
