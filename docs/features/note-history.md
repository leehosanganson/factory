# Note history

Every saved note version is recorded in PostgreSQL with its text, timestamp, and contributor metadata. Restoring an older version appends a new version and removes nothing.

## Saves and page history

- Saves send `base_hash` (empty only for new pages). A mismatch returns `409 page_changed` without overwriting; identical text records no new version.
- `GET /v1/folder/notebooks/{notebook}/pages/{file}/history` lists up to 50 versions newest first (`truncated: true` if more exist). Submitters see **Saved version** instead of internal descriptions.
- `makers` lists contributors (each person, or an agent paired with its approver).
- `GET .../history/{version}` reads one version by its 40-character hexadecimal id (`404 not_found` if invalid or unrelated). `POST .../history/{version}/restore` requires `base_hash` and saves a new version; if a live session has unsaved steps, Factory saves them first, returning `409 page_changed` while preserving typed text in history.

See [Note results](../reference/note-results.md) for reviewing and deciding agent proposals, including choosing between clashing versions.
