# Note results API

Reference for reviewing and applying agent hand-off results in PostgreSQL and Worker folder notebooks. For schemas, see the [HTTP API](../openapi/rest-api-v1.json). For conflict resolution (`combine` and `choose`), see [Note history](../features/note-history.md).

## Access and working hand-offs

- **Who can read or act:** Only the hand-off's submitter or an operator who can open the notebook. Other submitters and missing results receive the same `404`.
- **Metadata:** Every result includes `agent`, `run.service_label`, `run.model`, `run.isolation` and [what did the run](worker-protocol.md#what-did-a-run) (when known), and `checks_skipped: true`.
- **Pending hand-offs (`GET /v1/folder/notebooks/working`):** Lists the caller's own Thread hand-offs that are queued, running, or succeeded with unsettled changes (`hand_offs`, `more`, `counts`: `total`, `running`, `ready_to_review`, `finished`, `failed`, `partial`). Scans up to 20 pages of 100 Threads within 2 seconds. Standalone `POST /v1/jobs` runs and combine jobs are excluded. If a notebook's Worker does not answer, its queued/running items remain listed while its waiting changes are omitted (`partial: true`).

## PostgreSQL notebook proposals

Database proposals are served directly by the Controller without a Worker. The only write action is `decide`.

**Upgrade warning:** Upgrade all Controllers before accepting decisions; an older Controller can display a settled proposal as pending with missing pictures.

### Read proposal

`GET /v1/folder/notebooks/{notebook}/results/{job}`

- Returns `pages`, `pictures` (new file names and sizes), `kept`, `truncated`, and `result` (once decided, `pages` and `pictures` are empty).
- Each page carries opaque `id` and `seen` tokens, `status` (`added`, `changed`, `renamed`, `removed`), `original`, `current`, `occupied` (if a create/rename target name is taken), `path`, `proposed`, `combined`, and `choice` (`regions` is empty; read whole texts). Missing versions are `null`.
- Pictures are served at `GET .../results/{job}/pictures/before/{file}` and `.../pictures/after/{file}` with access re-checked on every request.
- `combined` holds the auto-merged text when edits touch separate lines. `choice` is `true` when: both sides edited the same or neighbouring lines, both moved the same line differently, one side exceeds 2,000 line edits (`maxMergeEdits`), the note was renamed or removed since the run started, the target name is occupied, a removal collides with an edit, or the merged text exceeds 256 KiB.

### Decide proposal

`POST /v1/folder/notebooks/{notebook}/results/{job}/decide`

Send `{"decisions": [{"id": "...", "seen": "...", "pick": "keep"|"drop"|"mine"|"agent"}]}` with every page listed once (never send text; the Controller recomputes merges). Use `keep`/`drop` when `choice` is `false`, or `mine`/`agent` when `choice` is `true`.

- Before writing, Factory flushes pending live edits for notes being changed; if that makes a note newer than `seen`, the request returns `409 notes_changed`.
- Changes and referenced new pictures commit atomically. Occupied names are never overwritten. Renames preserve asset IDs and ticket links, even when two notes swap names.
- Dropping every change discards the proposal and leaves the ticket open. Keeping applies the same ticket completion rules as folder Keep.

| Status and code | Meaning |
| --- | --- |
| `200` | Returns `done: true`, `kept`, `decisions`, `changed`. Identical retries return the same receipt and finish interrupted ticket updates if unchanged |
| `400 invalid_request` | Missing, repeated, or invalid decision picks |
| `409 notes_changed` | One or more notes changed since review (`notes` lists stale page IDs); reload and review again |
| `409 result_decided` | Already settled with a different decision (`result` carries the first receipt) |
| `409 notebook_busy` | Notebook is migrating to the database |

## Folder notebook results

Folder results come from a succeeded job's branch (`factory/<8-char id>`) on the Worker.

### Review

`GET /v1/folder/notebooks/{notebook}/results/{job}`

- Returns `kept`, `pages` (up to 200), `truncated`, `truncated_reason`, and optional `combine_job` while a combine is queued or running.
- Each page has `path`, `title`, `status` (`added`, `changed`, `removed`), optional `problem`, and 1-based line `regions` (`before_start`, `before_end`, `after_start`, `after_end`, `before`, `after`). Changed text across all regions caps at **128 KiB** (`ReviewMaxBytes`); later regions are omitted with `truncated: true`.
- Pages with a `problem` have no `regions`. Unkeepable page problems: file outside `pages/`, symlink, non-text file, >256 KiB, unreadable diff, case/accent duplicate name, or filename invalid on some OSes. Unkeepable picture problems: symlink, wrong magic bytes/kind, >10 MiB, unreadable, or case/accent duplicate name.

### Keep, discard, and restore-before

| Route | Behaviour |
| --- | --- |
| `POST .../results/{job}/keep` | Empty body or `{"skip_pages_with_problems": false}`: all-or-nothing merge (`Kept Factory's changes: <request>`, subject <=72 chars). Uncommitted folder edits are committed first under `Factory <factory@localhost>` |
| `POST .../results/{job}/keep` (partial) | `{"skip_pages_with_problems": true, "expected_paths": [...]}`: keeps only valid pages/pictures, leaving problem files untouched. `expected_paths` is verified under the notebook lock (`409 result_paths_changed` if the set drifted; `409 worker_outdated` on older Workers). Clash checks still cover every changed file |
| `POST .../results/{job}/discard` | Deletes the saved result branch; refused once kept (`409 result_kept`) or restored (`409 result_restored`) |
| `POST .../results/{job}/restore-before` | Reverts kept pages to their pre-keep state as a new history save (`409 notebook_pages_changed` with `pages` list if any changed since; `409 notebook_full` if restored pictures do not fit) |

### Ticket completion rules

- `keep`, partial `keep`, or hand choice `factory`/`both` completes the parent ticket (moving it to **Done**) unless another run, reply, combine, question, or unsettled result is still open, or the caller cannot complete the ticket. Added pages attach as [ticket assets](asset-api.md#assets-of-a-ticket).
- `restore-before` moves the ticket back to **Ready to review** only if that Keep finished it and the caller can finish it. `discard` and `mine` leave ticket state unchanged.
- Pages are never rolled back if ticket completion fails; retrying `keep` (even on `409 result_kept`) or retrying `choose` with its `Idempotency-Key` within 15 minutes finishes the ticket.
- Concurrent `keep`/`restore-before` calls on the same result wait up to ~10 seconds, then return `409 notebook_busy`.

### Folder result errors

| Status and code | Meaning |
| --- | --- |
| `400 invalid_request` | Malformed body, unknown field, or `expected_paths` without `skip_pages_with_problems: true` |
| `409 notebook_changes_clash` | Conflicting edits (`pages`, `base`, `mine`, `theirs` returned); use `combine` or `choose` |
| `409 notebook_pages_changed` | Page edited after Keep (`pages` returned); restore per page in History |
| `409 notebook_full` | Exceeds 200 pages, 500 pictures, or folder headroom |
| `409 notebook_busy` | Result lock held by another Keep/Restore (~10 s wait) |
| `409 result_kept` / `result_not_kept` / `result_restored` / `result_superseded` / `result_released` / `result_settled_elsewhere` / `result_handled` | Result already in incompatible state |
| `409 result_paths_changed` | Keepable set changed since review |
| `409 worker_outdated` | Worker does not support partial Keep or `expected_paths` |
| `422 result_unsupported` | >200 changed files, any problem file on plain Keep, or zero keepable pages on partial Keep |
