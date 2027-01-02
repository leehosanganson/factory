# Note results API

Reference for reviewing and deciding agent hand-off proposals on PostgreSQL notebooks. For schemas, see the [HTTP API](../openapi/rest-api-v1.json).

## Access and working hand-offs

- **Who can read or act:** Only the hand-off's submitter or an operator who can open the notebook. Other submitters and missing results receive the same `404`.
- **Metadata:** Every result includes `agent`, `run.service_label`, `run.model`, `run.isolation` and [what did the run](worker-protocol.md#what-did-a-run) (when known), and `checks_skipped: true`.
- **Pending hand-offs (`GET /v1/folder/notebooks/working`):** Lists the caller's own Thread hand-offs that are queued, running, or succeeded with unsettled proposals (`hand_offs`, `more`, `counts`: `total`, `running`, `ready_to_review`, `finished`, `failed`, `partial`). Scans up to 20 pages of 100 Threads within 2 seconds. Standalone `POST /v1/jobs` runs are excluded.

## Notebook proposals

Proposals are served directly by the Controller from PostgreSQL without a Worker. The only write action is `decide`.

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
- Dropping every change discards the proposal and leaves the ticket open. Keeping at least one change completes the parent ticket (moving it to **Done**) unless another run, reply, question, or unsettled proposal is still open, or the caller cannot complete the ticket. Added pages attach as [ticket assets](asset-api.md#assets-of-a-ticket).

| Status and code | Meaning |
| --- | --- |
| `200` | Returns `done: true`, `kept`, `decisions`, `changed`. Identical retries return the same receipt and finish interrupted ticket updates if unchanged |
| `400 invalid_request` | Missing, repeated, or invalid decision picks |
| `409 notes_changed` | One or more notes changed since review (`notes` lists stale page IDs); reload and review again |
| `409 result_decided` | Already settled with a different decision (`result` carries the first receipt) |
| `503 notebook_unavailable` | Notes need PostgreSQL |
