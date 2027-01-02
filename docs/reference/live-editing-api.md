# Live editing API

Protocol semantics, SSE event payloads, object shapes, and error codes supplementing the [HTTP API](../openapi/rest-api-v1.json) and [Live editing protocol](live-editing.md).

## Routes and idempotency

Let **P** be `/v1/folder/notebooks/{nb}/pages/{file}/live` (reached by the dashboard under `/ui/api`). One shared route table drives both API parsing and dashboard proxy allow-listing; `/events` permits only query parameters `client_id`, `epoch`, and `from_seq`.

- Every `POST` **except** `P/presence` and `delegations/{id}/cancel` requires `Idempotency-Key` (`^[A-Za-z0-9_-]{1,128}$`). `DELETE .../messages/{mid}` requires no key.
- Replays with the same key and body return the original response (for comments, current comment state) while the key is remembered: 15 minutes, or less when the page exceeds 1,000 remembered answers or its session ends; same key with a different body returns `409 idempotency_conflict`. For `POST P/steps`, `Idempotency-Key` must equal `step_id`.

## Endpoint semantics

- **Open (`GET P`):** Creates/joins the session, registers a `client_id` (dropped if no stream opens within 30 s), and returns `Snapshot`.
- **Stream (`GET P/events`):** Pass `client_id` plus either `epoch` (with optional `from_seq`, default `0`) or `Last-Event-ID: {epoch}:{seq}` (replaces both query params). Replays durable events after `seq`, sends `participant.join` for all active participants, then streams live events. On `epoch` mismatch, trimmed log, or a renamed/deleted PostgreSQL page (checked on `ping` with reason `moved`), sends one `resync` event and closes; clients reopen via `GET P` (or look up the new path via `GET /v1/assets/{asset_id}` on `moved`).
- **Steps (`POST P/steps`):** Clients keep at most one step in flight. If `base_rev < rev`, returns `409 stale_rev` with `{epoch, rev, steps}`. If the client's `step_id` appears in `steps`, the edit already landed; otherwise rebase over `steps` and resend with a **new** `step_id`. If `base_rev` predates the step log, returns `409 resync_required`.
- **Presence (`POST P/presence`):** Sends `{epoch, client_id, cursor}` (`cursor` is `{anchor, head, rev}` or `null`). Returns `204`, never rate-limited, no echo to sender. Receivers map cursors from `cursor.rev` through subsequent steps.
- **Suggestions (`POST P/suggestions/{id}/{keep|drop}`, `keep-all`, `drop-all`):** Stored outside Markdown. Generated per changed line run from first to last differing whole word (ignoring trailing page newlines and insignificant trailing line spaces). Ranges map through steps with `from` `assoc=1`, `to` `assoc=-1` (both `1` when empty). Edits strictly inside a range (or deletions spanning an empty range) mark it `outdated` (drop-only). Single `keep` on `outdated` returns `409 suggestion_outdated`; keeping a dropped or dropping a kept suggestion returns `409 suggestion_resolved`; same-state retries succeed. Batch `keep-all`/`drop-all` take `{epoch, ids}` (<=500) and skip already decided or outdated entries rather than failing.
- **Page comments (`POST P/comments`, `.../replies`, `.../resolve`, `.../reopen`, `DELETE .../messages/{mid}`):** Never alter page text or `rev`. `POST P/comments` takes `{epoch, rev, from, to, body}` (non-empty range; `409 target_changed` if deleted, `409 resync_required` if `rev` left the log). `body` is 1–4,000 code points after trimming whitespace and stripping control chars. POST responses omit `rev`, so mid-edit clients take positions from `comment` events. Deleting a passage detaches the comment permanently (`detached: true`, `from`/`to` omitted; typing over the passage in one step keeps it attached to the replacement). Keeping a suggestion moves comments to matching unique words or the replacement. Only the author can delete a message (`403 forbidden`); deleting message 1 deletes the whole comment.
- **Save (`POST P/save`):** Takes `{epoch}`; returns `{rev, hash, committed, commit}` (`committed: false` if unchanged) and broadcasts `saved`.
- **Delegations (`POST /v1/folder/notebooks/{nb}/delegations`, `GET .../{id}`, `POST .../{id}/cancel`):** Takes `{page?, target, agent?, instruction, result, parent_id?}`. `target` is `{kind: "selection", from, to, rev, quote}`, `{kind: "section", heading_path}`, or `{kind: "card", card_id}` (`page` omitted for card). `agent` is a configured agent ID, `"automatic"`, or omitted (defaults to `"automatic"`). `result` is `"suggestions"` or `"pr"`. Currently `card` targets and `pr` results return `501 not_supported`. Statuses move `queued` → `working` → `done` | `failed` | `cancelled`; cancelling a finished delegation returns `409 delegation_finished`.

## Stream events

Each SSE frame carries `event: {type}`, optional `id: {epoch}:{seq}` (durable events only), and JSON `data:`.

| Event | `id` | Data payload |
| --- | --- | --- |
| `steps` | yes | `{epoch, seq, steps}` where each step is `{rev, client_id, step_id, author, changes, suggestion_id?, at}` |
| `presence` | no | `{client_id, cursor}` |
| `participant.join` | no | `{participant}` (resent with same `client_id` if display name changes) |
| `participant.leave` | no | `{client_id}` |
| `suggestion.create` / `update` / `resolve` | yes | `{seq, rev, suggestion}` |
| `comment` | yes | `{rev, comment}` (`mine` computed per recipient) |
| `comment_removed` | yes | `{id}` |
| `saved` | yes | `{seq, rev, hash, committed, commit?, at}` |
| `delegation.status` / `done` | yes | `{seq, delegation}` |
| `resync` | no | `{reason, epoch}` (`epoch_changed`, `log_trimmed`, `too_slow`, `moved`); server closes |
| `error` | no | `{code, message}`; server closes |
| `ping` | no | `{at}` |

## Shapes

Times are RFC 3339 UTC. Fields with `?` are omitted when empty; `cursor` is `null` when absent.

- **User:** `{id, name, kind}` (`person`, `agent`, `disk`).
- **Participant:** `{client_id, user, color, can_edit, cursor}` (two tabs of one user are two participants).
- **Suggestion:** `{id, author, delegation_id?, from, to, insert, deleted, status, created_rev, created_at, decided_by?, decided_at?}` (`status`: `open`, `outdated`, `kept`, `dropped`).
- **Delegation:** `{id, notebook, page?, target, agent, instruction, result, status, activity?, parent_id?, requested_by, created_at, updated_at, outcome?}` (`outcome`: `{suggestion_ids?, pull_request_url?, message?}`).
- **PageComment:** `{id, from?, to?, quote, detached, resolved, resolved_by_name?, created_at, messages}`.
- **CommentMessage:** `{id, author, author_name, body, created_at, edited_at?, mine}` (`edited_at` is unused; editing messages is not implemented).
- **Error:** `{error: {code, message}}`, plus `epoch`, `rev`, `steps` on `stale_rev`, and `epoch`, `rev` on `epoch_changed` / `resync_required`.

## Error codes

| HTTP | Code | Trigger |
| --- | --- | --- |
| `400` | `invalid_request` | Malformed JSON, unknown field, bad query, or missing/bad `Idempotency-Key` |
| `400` | `invalid_changes` | Length mismatch at `base_rev`, future `base_rev`, or split surrogate pair |
| `401` | `unauthorized` | Missing or invalid browser session |
| `403` | `read_only` / `forbidden` / plain text | Read-only caller / deleting another user's comment / missing CSRF or cross-origin |
| `404` | `not_found` | Unknown or hidden notebook, page, client, suggestion, delegation, comment, or message |
| `409` | `stale_rev` | `base_rev` behind current `rev`; includes missed `steps` |
| `409` | `epoch_changed` / `resync_required` | Session restarted / `base_rev` older than kept step log; reopen page |
| `409` | `idempotency_conflict` | Key reused with a different request body |
| `409` | `suggestion_outdated` / `suggestion_resolved` | Keeping an outdated suggestion / opposite decision on resolved suggestion |
| `409` | `target_changed` | Selection quote mismatch or deleted comment passage |
| `409` | `comment_limit` | 200 open comments on page or 100 messages in thread |
| `409` | `delegation_finished` | Cancelling a completed, failed, or cancelled delegation |
| `409` | `page_live` | Plain `PUT` while live session holds unsaved steps (`rev != saved_rev`) |
| `413` | `step_too_large` / `page_too_large` | Step body >128 KiB or insert >64 KiB / resulting page >256 KiB |
| `429` | `rate_limited` | Step rate exceeded (`Retry-After` seconds) |
| `501` | `not_supported` | `pr` result or `card` target delegation |
| `503` | `stream_capacity` / `execution_not_ready` | Stream or participant cap reached / no agent ready for delegation |
| `503` | `notebook_unavailable` / `projects_unavailable` | Worker or persistence store unreachable / project access unreadable |
| `504` | `notebook_timeout` | Worker timed out on open or save |
