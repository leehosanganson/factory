# Note history and conflicts

Every saved note version is recorded in PostgreSQL or the folder notebook's Git history. Clashing agent results can be combined by an agent or settled by hand.

## Saves and page history

- Folder commits use `Factory <factory@localhost>`, not personal Git identities. Saves write via a temporary file in `pages/`; stale temp files over 1 minute old are cleaned automatically.
- Saves send `base_hash` (empty only for new pages). A mismatch returns `409 page_changed` without overwriting; identical text records no new version.
- `GET /v1/folder/notebooks/{notebook}/pages/{file}/history` lists up to 50 versions newest first (`truncated: true` if more exist). Submitters see **Saved version** instead of the raw commit description.
- `makers` lists contributors (each person, or an agent paired with its approver) from the optional `Factory-Contributors` trailer alongside `Factory-Kind` and `Factory-Restored`. Older Workers ignore these trailers.
- `GET .../history/{version}` reads one version by its 40-character hexadecimal id (`404 not_found` if invalid or unrelated). `POST .../history/{version}/restore` requires `base_hash` and saves a new version; if a live session has unsaved steps, Factory saves them first, returning `409 page_changed` while preserving typed text in history.

## Combining clashing folder results

When `POST .../results/{job}/keep` returns `409 notebook_changes_clash`, the submitter or an admin can run an agent combine:

- `POST /v1/folder/notebooks/{notebook}/results/{job}/combine` requires one `Idempotency-Key` header and returns `202` with a standalone combine job (no project checks).
- At most **2** combine runs are allowed per original result (`409 combine_limit`), counting failed and cancelled runs.
- The Worker writes `<page>.before.md`, `<page>.yours.md`, `<page>.factory.md`, and `request.md` into `.factory-combine/` only from the Controller's admitted combine record, never from request text, and deletes `.factory-combine/` before committing.
- Keeping a combined result adds `Factory-Supersedes: <8-char id>` (covering both the previous combined result and root original on a second generation). Restoring a kept combine adds `Factory-Released` and releases superseded results so they can only be discarded.
- Combine idempotency replays live in Controller memory for 15 minutes. After a restart, a retry re-runs clash and limit checks before the store deduplicates, so it may be refused.

## Choosing by hand

`POST /v1/folder/notebooks/{notebook}/results/{job}/choose` takes `{"choice": "mine"|"factory"|"both"}` and requires one `Idempotency-Key` (replayed for 15 minutes).

| Choice | Effect | Notes |
| --- | --- | --- |
| `mine` | Keeps current pages; writes an empty marker commit (`Factory-Handled`) | Works even without a clash or on unsupported results |
| `factory` | Applies the result's version of clashing pages and its other changes (`Factory-Choice: factory`) | Deletions remove the page; undoable via `restore-before` |
| `both` | Joins current text, `---`, `Factory's version:`, and result text (`Factory-Choice: both`) | Clashing pictures keep yours and add the result's under a new name; deleted clashing pages keep yours; refuses if any merged page exceeds 256 KiB (`409 keep_both_too_long`) |

## Conflict errors

| Status and code | Meaning |
| --- | --- |
| `409 notebook_no_clash` | Result applies cleanly with `keep` (applies to `combine`, `factory`, `both`) |
| `409 combine_limit` | Two combine runs were already admitted for this original result |
| `409 result_superseded` | A combined version of this result was already kept |
| `409 result_released` | A kept combine was restored; only `discard` remains valid |
| `409 result_settled_elsewhere` | Original or superseded result was already kept, handled, or released |
| `409 result_handled` | Result was already settled with `mine` |
| `409 keep_both_too_long` | Combining both versions would exceed 256 KiB |

See [Note results](../reference/note-results.md) for `keep`, `discard`, `restore-before`, and database proposal reviews.
