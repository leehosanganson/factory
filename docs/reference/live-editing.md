# Live editing protocol

Reference for Factory's server-authoritative collaborative editing, tracked agent suggestions, and page comments. For user behavior, see [Notes](../features/notes.md). For endpoints, events, and errors, see [Live editing API](live-editing-api.md) and the [HTTP API](../openapi/rest-api-v1.json).

## Model

The API process holds one **live session** per open page: current text, text revision `rev`, a capped step log, suggestions, comments, and connected participants. Clients submit changes against `base_rev` (as in `@codemirror/collab`); the server serializes steps and broadcasts accepted steps. There is no CRDT or Yjs.

- **`rev` vs `seq`:** `rev` increments by 1 per accepted text step. `seq` increments for every durable page event (steps, suggestion/comment updates, saves, delegations) and drives stream resume.
- **`epoch`:** Opaque session incarnation ID. Changes only when the server cannot continue the prior step log (restart without persisted log, or delete and recreate). Clients seeing a new `epoch` discard local revision state and reopen the page.
- **`identity` and `asset_id`:** `identity` is an opaque page identity constant across renames and never reused for another page. Clients compare `identity` on reopen to ensure queued edits never apply to a different page; an absent `identity` (older server) keeps the client offline, and if identity cannot be resolved, open fails with `503 notebook_unavailable`. SQLite and PostgreSQL preserve `identity` across restarts; memory storage does not. In folder notebooks, removing a page via a kept result takes its `asset_id` and `identity` with it (restored if undone), whereas manually replacing a file edits the same page.
- **Persistence backend:** PostgreSQL notes read and save directly in the database without a Worker, keyed by note ID. Folder notebooks never touch disk from the API; checkpoints flush through the Worker's `save_page` queue with `base_hash`.
- **Single-process boundary:** One API process must own a page's live session. Multiple API replicas serving the same live page are not supported (no fleet coordinator).

## Positions and ChangeSet

All offsets and lengths are **UTF-16 code units** (matching JavaScript strings and CodeMirror; an emoji such as 🚀 is 2 units). Splitting a surrogate pair returns `400 invalid_changes`.

Changes use the `@codemirror/state` ChangeSet JSON array covering the full document length at `base_rev` in order:

- `n` (integer): retain `n` UTF-16 units.
- `[n]`: delete `n` UTF-16 units.
- `[n, "line 1", "line 2", ...]`: delete `n` units (`n` may be 0) and insert lines joined by `\n`.

Retained plus deleted lengths must equal the document length at `base_rev` (`400 invalid_changes` otherwise). Pages use `\n` line endings and cannot exceed 256 KiB UTF-8. Machine-checked fixtures live in [live-editing-fixtures](../roadmap/live-editing-fixtures/).

## Limits

| Limit | Value |
| --- | --- |
| Steps request body / other live POST body | 128 KiB / 64 KiB |
| Inserted UTF-8 text per step | 64 KiB (`413 step_too_large`) |
| Resulting page size | 256 KiB UTF-8 (`413 page_too_large`) |
| Steps per client | 20/s, burst 40 (`429 rate_limited` with `Retry-After`) |
| Client presence send / server fan-out | <=1 per 100 ms / <=10/s per client |
| Participants per page | 32 (33rd tab gets `503 stream_capacity`) |
| Live SSE streams | 256 per API process (separate from the 16-slot job stream pool); 16 per person |
| Stream lifetime / ping / client silence / slow write | 10 min / 15 s / 45 s / 2 s |
| Client stream-open timeout / idle session drop | 30 s to open stream after `GET P` / 30 s after last participant with nothing unsaved |
| Step log kept per page | Last 1,000 steps or 2 MiB, whichever is smaller |
| Idempotency-Key retention | 15 minutes per page and person. Less when a page exceeds 1,000 remembered answers or its session ends |
| Open suggestions / batch IDs | 500 open per page / 500 IDs per `keep-all` or `drop-all` |
| Open comments / messages / body / quote | 200 open (incl. detached; resolved excluded) / 100 per thread / 4,000 code points / 500 UTF-16 units |
| Delegation limits | Instruction 4 KiB; selection quote 16 KiB; section heading path <=6 headings (<=256 B each); section quote 16 KiB; 1,000 finished delegations kept |

Snapshots repeat client-relevant values in `limits`: `max_step_bytes`, `max_page_bytes`, `steps_per_second`, `presence_interval_ms`, and `stream_lifetime_seconds`.

## Authentication and permissions

- Live routes run behind `/ui/api` using the browser session cookie; REST bearer tokens are rejected.
- Every `POST` and `DELETE` requires `X-CSRF-Token` and same-origin headers; `GET .../events` uses the session cookie alone (`EventSource` sends no custom headers) and fits existing `connect-src 'self'` CSP.
- Edit permission matches `PUT` access to the notebook. Read-only callers receive `can_edit: false`, may join and send presence, and receive `403 read_only` on steps, suggestion decisions, comment writes, saves, and delegations. Agents act only via delegations.
- Project access checks are cached for 1 second during live editing; streams also re-verify the browser session before each event and ping, closing immediately after sign-out.

## Checkpoints and recovery

- **Checkpoint triggers:** 60 seconds idle after a step, 1 second after the last stream closes with no reconnect, explicit `POST P/save` (called when leaving a changed page), or, for a notebook in the database, when an agent gets its copy of the notes. Lists, search, and dated notes lag until checkpointed.
- **Worker outages:** Steps continue in memory while a Worker is unreachable; `saved` events resume once a checkpoint succeeds.
- **SQLite / PostgreSQL restarts:** Every step, suggestion, comment, and delegation persists before acceptance. On restart, sessions resume with the same `epoch`, unsaved text, suggestions, and delegation tracking (new `seq` numbers trigger client `resync`). Persisted page state is pruned once saved, empty, and idle with no pending suggestions or delegations; comments persist independently. If persistence fails, writes return `503 notebook_unavailable`.
- **Memory store restarts:** Nothing persists; restarts issue a new `epoch` and new page identities, causing open tabs to treat the page as removed while keeping text copyable.
- **Concurrent `PUT`:** A plain `PUT` to a live page returns `409 page_live` while unsaved steps exist (`rev != saved_rev`). Otherwise the normal `base_hash` check applies, and a successful save enters the session as a disk step.

## Changes on disk

External changes (Worker result keep/restore, history restore, manual folder edit, or clean `PUT`) are diffed against the last saved text, mapped over unsaved steps, and applied as an ordinary step with `author: {id: "disk", name: "Disk", kind: "disk"}`. Disk checks run on cold open, after result keep/choose/restore, and before each save.

Comments survive external disk edits when the change is outside or strictly inside the passage; otherwise Factory re-anchors only if the exact passage text appears once both before and after, detaching the comment if missing or duplicated.
