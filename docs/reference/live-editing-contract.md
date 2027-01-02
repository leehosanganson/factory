# Live editing and delegation contract

## Status and authority

The [notes guide](../features/notebooks.md) describes how to edit together and review suggestions. This reference covers the dashboard and Controller protocol.

Machine-checked examples of every request, response, error and stream event are in [live-editing-fixtures](../roadmap/live-editing-fixtures/). The Go types are in `internal/livepage/contract.go` and the TypeScript types in `frontend/src/live/contract.ts`; `make test` and `make frontend-check` decode every fixture against them, so a change to one side that the other does not follow fails CI. When this document and a fixture disagree, fix whichever is wrong in the same pull request.

## Model

The API process keeps each page that someone has open as a **live session**: the page text, a revision number `rev`, a capped log of the steps that produced each revision, the open suggestions, the page comments, and who is on the page. It works in the style of `@codemirror/collab`: a client sends a change made against the revision it last saw (`base_rev`); the server applies changes one at a time, in order, and sends each accepted step to everyone on the page. The server is authoritative; there is no CRDT and no Yjs.

`rev` counts text steps only. Every accepted step adds exactly one to `rev`. A separate counter, `seq`, counts every durable event on the page (steps, suggestion changes, comment changes, saves and delegation changes) and is what the stream resumes from. Clients use `rev` for text and `seq` for the stream.

`epoch` is an opaque string naming one incarnation of a page's session. It changes only when the server cannot continue the old step log: for example, after an API restart that found no persisted log, or after the page was deleted and created again. A client that sees a new `epoch` discards its local revision state and opens the page again.

For a note kept in PostgreSQL, the session reads and saves the note in the database, without a Worker. Its session and journal use the note ID within the notebook. A delayed save checks that the note is still in the same home.

The Worker remains the only process that writes notebook files. The API session never touches the folder; it flushes text to the Worker through the existing notebook operation queue (`save_page` with `base_hash`). One API process owns a page's session. Running several API replicas behind one page is a documented limit; there is no fleet coordinator.

## Positions and the ChangeSet

All positions and lengths are **UTF-16 code units**, the unit JavaScript strings and CodeMirror use. An emoji such as 🚀 is two units; é written as one code point is one unit. A position or a change boundary that falls between the two halves of a surrogate pair is refused with `invalid_changes`.

A change is sent as exactly the JSON that `ChangeSet.toJSON()` from `@codemirror/state` produces, and is read back with `ChangeSet.fromJSON()`. It is an array of sections covering the whole document at `base_rev`, in order:

- a number `n` keeps the next `n` units unchanged;
- `[n]` deletes the next `n` units;
- `[n, "line 1", "line 2", ...]` deletes the next `n` units (`n` may be 0) and inserts the given lines joined with `\n`.

The kept and deleted lengths must add up to the document's length at `base_rev`, or the change is refused with `invalid_changes`. For example, on the text `Café ☕` (6 units), `[4, [0, " 🚀"], 2]` inserts ` 🚀` after `Café` and gives `Café 🚀 ☕`. The fixture `example-emoji-step.json` pins a harder case (emoji outside the Basic Multilingual Plane, accents and an inserted line break), and both the Go and the TypeScript checks apply it.

Pages are Markdown text with `\n` line breaks. The resulting page, measured in UTF-8 bytes, must stay within the current page limit (256 KiB).

## Routes

Let **P** be `/v1/folder/notebooks/{nb}/pages/{file}/live`. The dashboard reaches every route at the same path under `/ui/api` (for example `/ui/api/v1/folder/notebooks/{nb}/pages/{file}/live`). The new routes are added to one route table that both the API's notebook route parser and the dashboard proxy's notebook allow-list read, so the two cannot drift.

| Method | Path | Purpose | Success |
|---|---|---|---|
| GET | P | Open the page: a snapshot | 200 `Snapshot` |
| GET | P/events | Stream of events (SSE) | 200 `text/event-stream` |
| POST | P/steps | Send one change | 200 `StepsResponse` |
| POST | P/presence | Send my cursor | 204 |
| POST | P/suggestions/{id}/keep | Keep one suggestion | 200 `SuggestionDecisionResponse` |
| POST | P/suggestions/{id}/drop | Drop one suggestion | 200 `SuggestionDecisionResponse` |
| POST | P/suggestions/keep-all | Keep the listed suggestions | 200 `SuggestionDecisionResponse` |
| POST | P/suggestions/drop-all | Drop the listed suggestions | 200 `SuggestionDecisionResponse` |
| POST | P/comments | Comment on a passage | 201 `PageComment` |
| POST | P/comments/{id}/replies | Reply in a comment thread | 201 `PageComment` |
| POST | P/comments/{id}/resolve | Resolve a comment | 200 `PageComment` |
| POST | P/comments/{id}/reopen | Reopen a comment | 200 `PageComment` |
| DELETE | P/comments/{id}/messages/{mid} | Delete my own message | 204 |
| POST | P/save | Save checkpoint now | 200 `SaveResponse` |
| POST | /v1/folder/notebooks/{nb}/delegations | Hand work to an agent | 201 `Delegation` |
| GET | /v1/folder/notebooks/{nb}/delegations/{id} | Delegation status | 200 `Delegation` |
| POST | /v1/folder/notebooks/{nb}/delegations/{id}/cancel | Cancel a delegation | 200 `Delegation` |

Every POST except presence and cancel needs an `Idempotency-Key` header (1 to 128 characters of `[A-Za-z0-9_-]`). A retry with the same key and the same body returns the first answer (for a page comment, the comment as it is now); the same key with a different body is refused with `idempotency_conflict`. Keys are remembered for at least 15 minutes per page and person. For steps, the key must equal `step_id`.

### Open

`GET P` creates the page's session if none exists (reading the saved page from PostgreSQL or through the Worker), registers a new client for the caller, and returns a `Snapshot`: `asset_id` (the page's lasting ID), `identity` (says which page this is), `epoch`, `rev`, `seq`, `text`, `hash` (SHA-256 hex of the UTF-8 text), `saved_rev` (the last revision written to disk), `participants`, open and outdated `suggestions`, the page's active `delegations`, its `comments` (open and resolved), `you` (`client_id`, `user`, `can_edit`) and `limits`. The `client_id` is assigned by the server and names this tab's connection in every later call. A client that has not opened its stream within 30 seconds is forgotten.

The same page has the same `identity` under every name, and no other page ever has it. It is opaque: compare it, and read nothing from it. When a client opens a page again, the same `identity` means the same page, whatever its name, `epoch` or text; another one means another page, which must never get this client's text. An answer without it, as from an older server, says nothing about the page: the client then stays offline, keeps its text and asks again. While the server cannot tell which page it is, it refuses the open with `notebook_unavailable` and registers no client. With SQLite or PostgreSQL the `identity` stays after a restart. With memory storage it does not, because the same ID can then be given to another page, so a page that was open ends with its text kept. In a folder notebook, a page that a kept result removes takes its `asset_id` and `identity` with it, and has them again when the result is put back; another page with that name gets new ones. A file that somebody replaces in the folder by hand counts as a change to the same page.

### Stream

`GET P/events?client_id={id}&epoch={epoch}&from_seq={seq}` opens a same-origin Server-Sent Events stream. `EventSource` needs no headers: the session cookie authenticates it. On the first connect the client passes the `epoch` and `seq` from its snapshot. If `from_seq` is absent, the server starts at zero. On reconnect, a single `Last-Event-ID: {epoch}:{seq}` replaces both query values. Always send `client_id`; without the header, `epoch` is required.

The dashboard proxy admits exactly these three query parameters on this route and no others.

Every durable event carries an SSE `id` of `{epoch}:{seq}`. Presence, participant, ping, resync and error events have no `id`, so they never move the resume point. On connect the server first replays every durable event after the given `seq`, then sends one `participant.join` per current participant (so the client rebuilds presence), then live events. A participant whose name changes is sent again as `participant.join` with the same `client_id`, which replaces the earlier one.

If the `epoch` does not match, or the events after `seq` have left the capped log, the server sends one `resync` event and closes the stream. The client then opens the page again (`GET P`) and reconnects from the new snapshot, keeping any unsent local changes as queued (see the write pipeline).

A page kept in PostgreSQL can get another name, be removed, or come from a folder while it is open. The server then sends `resync` with the reason `moved` at the next `ping` and closes the stream. `GET P` answers `not_found` at the old name. The client asks `GET /v1/assets/{asset_id}` for the page's name now and opens it there. When another page took the old name, its `identity` is different. A page that a kept result removed from a folder ends in the same way. When a notebook moves from a folder to PostgreSQL, the page keeps its name, `epoch`, revisions, suggestions and comments, and the client opens it again at the same address.

Each stream lives at most 10 minutes; the server then closes it and the browser reconnects with `Last-Event-ID`, which costs nothing when the log still covers it. A `ping` event is sent every 15 seconds; a client that hears nothing for 45 seconds treats the stream as lost. Live streams have their own concurrency cap, separate from the 16-slot job event pool. A stream the server cannot write to within 2 seconds is closed as too slow and the client resumes. The server asks before each event and at each `ping` whether the browser session behind the stream is still valid. At the first check after it has ended, such as after signing out, the stream closes and the client leaves the page.

### Steps

`POST P/steps` sends one change: `{epoch, base_rev, client_id, step_id, changes}`. `step_id` is a client-generated unique string (a UUID) and is also the `Idempotency-Key`. A client keeps at most one step in flight and folds later typing into the next step.

When `base_rev` equals the current `rev`, the server applies the change, adds one to `rev` and to `seq`, sends a `steps` event to everyone (including the sender), and answers `{rev, seq}` with the new values.

When `base_rev` is older, the server answers **409 `stale_rev`** with the current `epoch`, `rev`, and the `steps` the client missed after `base_rev`. If one of those steps carries the client's own `step_id`, an earlier attempt already landed and the change is confirmed. Otherwise the client rebases its change over the missed steps (as `@codemirror/collab` does) and sends it again with a **new** `step_id`. A `base_rev` older than the log keeps is answered with `resync_required` instead.

A `base_rev` newer than `rev`, or a change whose lengths do not match, is `invalid_changes`. An `epoch` that does not match is `epoch_changed`.

### Presence

`POST P/presence` sends `{epoch, client_id, cursor}`, where `cursor` is `{anchor, head, rev}` (positions at that `rev`) or `null` when the page has no focus. The server answers 204 and never acknowledges further: no event goes back to the sender, and presence is never refused for rate. A client sends at most one presence update per 100 ms and only when its cursor moved or a step of its own was accepted, so the cursor stands after the text just typed. The server keeps the latest cursor per client and fans out at most 10 `presence` events per second per client, dropping intermediate ones. Receivers map a cursor from its `rev` through later steps before drawing it. A presence POST with an old `epoch` gets 409 `epoch_changed`, and one with an unknown `client_id` gets 404 `not_found`; a read-only participant may send presence.

### Suggestions

A **suggestion** is a tracked change from an agent: replace the text between `from` and `to` with `insert`. Suggestions are stored beside the page in Factory's store (memory, SQLite or PostgreSQL), never written into the Markdown. The dashboard draws them in the text like Word's edit mode: `insert` underlined in the accent colour, the replaced text (`deleted`) struck through in grey. The server makes one suggestion per run of changed lines, from the first whole word that differs to the last, and none for a difference nobody can see (newlines at the end of the page, or spaces at the end of a line that mean nothing in Markdown); the page's own text stays there. `example-suggestions.json` shows one result and its suggestions.

`from` and `to` are positions at the `rev` given by the snapshot or event that carried the suggestion. Clients and the server map them through every later step the same way: `from` with `assoc` 1 and `to` with `assoc` -1, and both with `assoc` 1 when `from` equals `to`. Text typed at either edge therefore stays outside the suggestion. If a later step changes or deletes any text strictly inside the range, the suggestion becomes `outdated`; an empty range becomes `outdated` when a deletion spans its point. An outdated suggestion can only be dropped.

Statuses are `open`, `outdated`, `kept` and `dropped`. Anyone who can edit the page may keep or drop any suggestion. Keeping applies the replacement as an ordinary step whose `author` is the person who kept it and whose `suggestion_id` names the suggestion. Each decision records `decided_by` and `decided_at`.

`POST P/suggestions/{id}/keep` and `.../drop` take `{epoch}`. `POST P/suggestions/keep-all` and `.../drop-all` take `{epoch, ids}`: the client lists the suggestions it showed, so one that arrived after the click is not decided by accident (at most 500 ids). All four answer `{rev, seq, suggestions}` with the decided suggestions. In a batch, an id that is already decided or outdated is skipped and returned with its current status; a single keep of an outdated suggestion is `suggestion_outdated`, and a keep of a dropped one (or a drop of a kept one) is `suggestion_resolved`. Keeping one that is already kept, or dropping one already dropped, succeeds unchanged.

### Page comments

A **page comment** is a thread of messages tied to a passage of the page. Comments are stored in Factory's job store (memory, SQLite or PostgreSQL), never written into the Markdown, and stay when everyone leaves the page. Creating, replying, resolving, reopening and deleting never change the text or `rev`.

`POST P/comments` takes `{epoch, rev, from, to, body}`: a range that is not empty, at a revision the client saw. The server maps it to the current revision; if the passage was deleted meanwhile the answer is `target_changed`, and if `rev` is older than the kept step log it is `resync_required`. `POST P/comments/{id}/replies` takes `{body}`. Resolve and reopen take `{}` or no body, and succeed unchanged when there is nothing to change. A `body` is plain text of 1 to 4000 characters (Unicode code points) after control characters and surrounding space are removed. These POSTs answer with the `PageComment` but not with the `rev` its positions are at, so a client that is mid-edit takes positions from the `comment` event.

`DELETE P/comments/{id}/messages/{mid}` needs no `Idempotency-Key`. Only the author may delete a message; anyone else gets `forbidden`. Deleting the first message deletes the whole comment. Deleting a message that is already gone is `not_found`.

`from` and `to` are at the `rev` of the snapshot or event that carried them. Clients map them through every later step as they do a suggestion's: `from` with `assoc` 1 and `to` with `assoc` -1. When the server's result differs from that, it sends a `comment` event with the new range at the same `rev`, right after the step. This happens in three cases:

- **The passage was deleted.** The comment becomes `detached`: `from` and `to` are left out, and the thread and its `quote` stay. Detached is final: an undo that brings the text back does not attach it again. Text typed over the whole passage in one step replaces it, and the comment stays on the replacement.
- **A suggestion over the passage was kept.** The comment moves to the replacement, or to the same words inside it when they occur once in both the replaced and the new text. It detaches only when nothing is left. A dropped suggestion changes nothing.
- **The file changed on disk.** The comment follows the change when its place is certain: the change is outside or strictly inside the passage. Otherwise the passage is looked for by its text, and is attached only when that text occurs exactly once both before and after the change. When it is missing or repeated, the comment detaches rather than being placed on the wrong copy.

A page with comments keeps its session state in the store when everyone leaves, so the next open resumes the same `epoch` and maps the comments through any change made to the file meanwhile. If that state is missing or cannot be read, the page starts with a new `epoch`, and each comment is found again by its text under the same exactly-once rule or detaches.

### Save checkpoint

`POST P/save` takes `{epoch}`, saves the current text as a checkpoint in PostgreSQL or through the Worker. It answers `{rev, hash, committed, commit}`; `committed` is false when nothing changed since the last commit. Everyone receives a `saved` event. If the Worker cannot be reached, the answer is `notebook_unavailable` or `notebook_timeout`, and the session keeps the text.

### Delegation

`POST /v1/folder/notebooks/{nb}/delegations` hands work to an agent: `{page, target, agent, instruction, result, parent_id}`.

- `target` is one of `{kind: "selection", from, to, rev, quote}`, `{kind: "section", heading_path}` or `{kind: "card", card_id}`. A selection's positions are at `rev` and `quote` is the exact selected text; the server maps the range to the current revision and refuses with `target_changed` when the text there no longer equals `quote`. `heading_path` lists headings from the top level down to the section's own heading. `page` is required for selection and section targets and omitted for a card.
- `agent` is the id of one of the configured agents (the same choices the dashboard already lists).
- `instruction` is what the person asks for: not empty, at most 4 KiB.
- `result` is `suggestions` (tracked changes in the page) or `pr` (a pull request with checks). Until pull request results ship, a `pr` result and a `card` target are refused with `not_supported`.
- `parent_id` is set when a person sends a finished delegation back with a note; `instruction` is then the note.

The answer is a `Delegation` with `status` `queued`. Status moves through `queued`, `working`, then one of `done`, `failed` or `cancelled`, and `activity` is a short line for the page while it works ("Reading sources"). Everyone on the page receives `delegation.status` on each change and `delegation.done` once at the end. A finished `suggestions` delegation lists its `suggestion_ids` in `outcome`. `GET .../delegations/{id}` returns the current state. `POST .../delegations/{id}/cancel` cancels a queued or working delegation and returns it; cancelling a finished one is `delegation_finished`.

Agent results arrive as a finished set of suggestions. Live agent typing in the page waits until a harness can stream edits; until then the page shows the agent's presence and `activity`, honestly, rather than simulated typing.

## Stream events

Each event is one SSE frame, `event: {type}`, an optional `id: {epoch}:{seq}`, and one `data:` line of JSON.

| Event | `id` | Data |
|---|---|---|
| `steps` | yes | `{epoch, seq, steps}`: accepted steps in order, each `{rev, client_id, step_id, author, changes, suggestion_id?, at}` |
| `presence` | no | `{client_id, cursor}` |
| `participant.join` | no | `{participant}` |
| `participant.leave` | no | `{client_id}` |
| `suggestion.create` | yes | `{seq, rev, suggestion}` |
| `suggestion.update` | yes | `{seq, rev, suggestion}`: for example, now `outdated` |
| `suggestion.resolve` | yes | `{seq, rev, suggestion}`: now `kept` or `dropped`, with `decided_by` |
| `comment` | yes | `{rev, comment}`: a comment that is new, changed, moved or detached; `mine` is worked out for each receiver |
| `comment_removed` | yes | `{id}`: a comment that was deleted |
| `saved` | yes | `{seq, rev, hash, committed, commit?, at}` |
| `delegation.status` | yes | `{seq, delegation}` |
| `delegation.done` | yes | `{seq, delegation}` |
| `resync` | no | `{reason, epoch}`; `reason` is `epoch_changed`, `log_trimmed`, `too_slow` or `moved`; the server then closes |
| `error` | no | `{code, message}`; the server then closes |
| `ping` | no | `{at}` |

A step's `author` is the person or agent that made it, or the user `{id: "disk", kind: "disk"}` for a change imported from disk. Steps that come back for the client's own `step_id` confirm its change.

## Shapes

- **User**: `{id, name, kind}`, where `kind` is `person`, `agent` or `disk`.
- **Cursor**: `{anchor, head, rev}`.
- **Participant**: `{client_id, user, color, can_edit, cursor}`. One person with two tabs is two participants with the same `user`. `color` is a CSS hex colour from the dashboard's participant palette, stable per user on the page.
- **Suggestion**: `{id, author, delegation_id?, from, to, insert, deleted, status, created_rev, created_at, decided_by?, decided_at?}`. `deleted` is the text the suggestion replaces, as it was when created.
- **Delegation**: `{id, notebook, page?, target, agent, instruction, result, status, activity?, parent_id?, requested_by, created_at, updated_at, outcome?}`, where `agent` and `requested_by` are users and `outcome` is `{suggestion_ids?, pull_request_url?, message?}`.
- **PageComment**: `{id, from?, to?, quote, detached, resolved, resolved_by_name?, created_at, messages}`. `from` and `to` are left out only when `detached` is true. `quote` is the text commented on when the comment was made, cut to 500 UTF-16 units.
- **CommentMessage**: `{id, author, author_name, body, created_at, edited_at?, mine}`. `author` is the author's user id and `author_name` their name when they wrote it. `mine` is true for the person receiving it. Nothing sets `edited_at` yet: there is no route to edit a message.
- **Error**: `{error: {code, message}}`, as for every other API route. `stale_rev` adds `epoch`, `rev` and `steps`; `epoch_changed` and `resync_required` add `epoch` and `rev`.

Times are RFC 3339 UTC strings. Fields marked `?` are left out when empty; every other field is always present, and `cursor` is present as `null` when there is none.

## Errors

| HTTP | Code | When |
|---|---|---|
| 400 | `invalid_request` | Malformed body, unknown field, bad query or missing `Idempotency-Key` |
| 400 | `invalid_changes` | Lengths do not match the document at `base_rev`, `base_rev` is in the future, or a boundary splits a surrogate pair |
| 401 | `unauthorized` | No valid session or token |
| 403 | `read_only` | The caller may read the page but not edit it |
| 403 | `forbidden` | Deleting a comment message someone else wrote |
| 403 | (plain text) | The dashboard proxy refused a POST or DELETE without the CSRF header or from another origin |
| 404 | `not_found` | Unknown notebook, page, client, suggestion, delegation, comment or comment message |
| 409 | `stale_rev` | `base_rev` is behind; the body carries the missed steps |
| 409 | `epoch_changed` | The page's session restarted; open it again |
| 409 | `resync_required` | A step POST's `base_rev` is older than the kept log; open it again. A stream GET that cannot resume gets a `resync` event instead (see the stream) |
| 409 | `idempotency_conflict` | The same key was used with a different body |
| 409 | `suggestion_outdated` | Keep of a suggestion whose range was edited |
| 409 | `suggestion_resolved` | Keep of a dropped suggestion, or drop of a kept one |
| 409 | `target_changed` | A selection target's `quote` no longer matches the page, or the passage for a new comment was deleted |
| 409 | `comment_limit` | The page has 200 open comments, or the comment has 100 messages |
| 409 | `delegation_finished` | Cancel of a delegation that already finished |
| 409 | `page_live` | `PUT` of the page while a live session holds it |
| 413 | `step_too_large` | The request body or the inserted text is over the step limit |
| 413 | `page_too_large` | The page would grow past 256 KiB |
| 429 | `rate_limited` | Too many steps; `Retry-After` gives the seconds to wait |
| 501 | `not_supported` | A delegation this server cannot run yet: a `pr` result or a `card` target |
| 503 | `stream_capacity` | The live stream cap is full; retry with back-off |
| 503 | `notebook_unavailable` | The Worker cannot be reached for open or save, or the API store cannot keep a step, a dropped suggestion, new suggestions, a comment or a delegation |
| 503 | `projects_unavailable` | The server cannot read its projects now; the client keeps its changes and tries again |
| 504 | `notebook_timeout` | The Worker did not answer in time |

## Limits

| Limit | Value |
|---|---|
| Steps request body | 128 KiB |
| Inserted text in one step | 64 KiB of UTF-8 |
| Page size after a step | 256 KiB of UTF-8 (the current page limit) |
| Steps per client | 20 per second, bursts of 40 |
| Presence sent by a client | at most one per 100 ms |
| Presence fanned out per client | at most 10 per second |
| Participants on one page | 32; opening the page as a 33rd tab is refused with 503 `stream_capacity` |
| Live streams per API process | 256, separate from the job event pool |
| Live streams per person | 16 |
| Stream lifetime | 10 minutes, then resume |
| Ping interval | 15 seconds |
| Step log kept per page | the last 1000 steps or 2 MiB, whichever is smaller |
| Open suggestions per page | 500; an agent result that would pass it is not added, and its delegation fails with the activity text "Too many changes waiting — keep or drop some first" |
| Open comments per page | 200, counting open comments that are detached; resolved ones do not count |
| Messages per comment | 100 |
| Comment message | 4000 characters; the kept `quote` 500 |
| Ids in one keep-all or drop-all | 500 |
| Delegation instruction | 4 KiB; a selection `quote` 16 KiB |

The snapshot's `limits` repeats the values a client needs: `max_step_bytes`, `max_page_bytes`, `steps_per_second`, `presence_interval_ms` and `stream_lifetime_seconds`.

## Authentication and permission

The dashboard uses the existing cookie session through `/ui/api`. Every POST and DELETE needs the existing `X-CSRF-Token` header and a same-origin request; the SSE GET needs neither, because `EventSource` sends the cookie and cannot send headers. The live routes do not accept a REST bearer token. No Content Security Policy change is needed: the stream is same-origin, which `connect-src 'self'` already allows.

The permission to write live is the permission to edit the page today (the same principals that may `PUT` it). A person who may read but not edit gets a snapshot with `can_edit` false and a read-only stream: they appear as a participant, may send presence, and receive every event, but steps, suggestion decisions, comment writes, save and delegation are refused with `read_only`. Agents act through delegations, not through these routes.

## Checkpoints and recovery

The Controller keeps accepted steps in the live session. A checkpoint writes the page through the page store. That checkpoint adds a version in PostgreSQL or a commit on the Worker.

A **checkpoint** saves the page after 60 seconds without changes, one second after the last stream closes if nobody reconnects, or on an explicit save (`POST P/save`). The dashboard requests a save when leaving a changed page. Lists and searches can miss changes until the page is saved.

While the Worker cannot be reached, steps are still accepted and the session keeps the text; `saved` events stop until a checkpoint succeeds. The step log, suggestions and comments are persisted in the API store, so an API restart resumes the session with the same `epoch`. Every step and every comment change is persisted before it is accepted, so the restored session holds every revision a client saw; its clients are new, and its events are numbered past every `seq` used before, so a stream that resumes from before the restart gets `resync`. With the memory store nothing is persisted, and a restart starts the page with a new `epoch`.

`PUT` of a page that has a live session is refused with `page_live`, so an older client cannot overwrite live text.

## Changes on disk

A change on disk that the session did not make (the Worker's keep or restore of a result, a history restore, a manual edit in the folder) is imported as a step. The server diffs the last saved text against the text on disk, maps that change over any steps accepted since the save, and applies it as an ordinary step with `author` `{id: "disk", name: "Disk", kind: "disk"}`. Clients treat it like any other remote step. The file is checked when the page is opened while nobody has it open, after a result is kept, chosen or restored, and before each save.

## Client write pipeline

Each local change moves through these states. The page stays typeable in every state.

| State | Meaning | What the page shows |
|---|---|---|
| `pending` | Typed but not sent yet, because another step is in flight | Nothing |
| `sent` | POSTed, waiting for the answer | Nothing; after 2 seconds, a quiet "Sending" next to the save status |
| `confirmed` | Accepted (a 200, or seen in a `steps` event with its own `step_id`) | Nothing for the change; the save status shows "Saved" after the next `saved` event |
| `failed` | Refused for good (`invalid_changes`, `read_only`, `step_too_large`, `page_too_large`) | The change stays visible, marked, with "Not sent" and Copy and Discard |
| `queued` | Held while offline or after a resync | "Offline · N changes waiting"; after reconnecting, "N changes waiting" with Send, Review and Discard |

`stale_rev` is not a failure: the client rebases and sends again. `rate_limited`, `notebook_unavailable` and network errors retry with back-off while the stream is up.

**Offline send gate.** When there is no live connection for more than 10 seconds, counted from the moment it ended and whatever the reason, or a call to open the page again or a POST fails while there is none, every unsent change becomes `queued`. What is typed until the stream opens again is `queued` too. After reconnecting, queued changes are **never** sent automatically: the person sees "N changes waiting" with **Send** (rebase onto the current page and send as one step), **Review** (show the waiting changes as tracked changes against the current text, to keep or drop one by one) and **Discard**. Remote steps keep arriving while changes wait.

## Out of scope

- CRDTs, Yjs or peer-to-peer editing; the server keeps each page.
- Several API replicas serving one page's session.
- Live agent typing before a harness can stream edits (finished suggestions ship first).
- Editing a comment message, mentions and notifications from comments, per-character authorship history, and live editing of anything other than Markdown pages.
- Automatic sending of offline edits.
- Changes to the Content Security Policy or the job event stream.
