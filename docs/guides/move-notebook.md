# Move a notebook to PostgreSQL

Move one folder's notes without changing the project name or who can open it. Factory keeps the old folder. After the move, changes in that folder no longer reach Factory.

## Before you start

1. Use one Controller with PostgreSQL and a working [file store](../reference/server-storage.md#files). Keep only that Controller connected to the database during the move and recovery.
2. [Update the Worker](worker-upgrade.md) and leave it running. Only one computer may report this folder. Stop other editors from changing the folder.
3. Back up the whole folder, including `.git` and `sources/`. Finish uploads and agent work, and review waiting results. Queued tickets and schedules can wait.
4. Use an admin session or an operator token. In the [HTTP API](../openapi/rest-api-v1.json), replace `{name}` with the folder name. Send `GET /v1/folder/notebooks/{name}/move-check`. Proceed only if `complete` is true and `blockers` is empty.

Check `skipped` for unreadable older versions and `other` for files left behind. History follows each path separately, including removed names. Old Git version links, changed-line counts and the review and undo of old folder results do not transfer.

## Move and check

1. Send `POST /v1/folder/notebooks/{name}/move` without a body. A `202` means accepted, not finished. Closing the browser does not cancel the move.
2. Read `GET /v1/folder/notebooks/{name}/move` until `state` leaves `checking` or `copying`. People can read during the copy. Wait before saving changes. Keep open editors open until they reconnect.
3. With `database`, check `message` before putting away the folder. `skipped` counts older versions that stayed there. If Factory could not confirm the final copy, compare the folder with the database notes and bring over later changes by hand. Check recent text, history, pictures and uploads. Do not rename the original folder if you might undo.

## Undo

Send `POST /v1/folder/notebooks/{name}/move/undo` without a body. Read the same status until `undoing` ends. `folder` means the original folder is in use again. Undo requires the original computer, the same commit and files, no running work and no new saves, typing, uploads or proposals in the database. If refused, keep using the database and repair there. Use **Download all** for a copy of current notes.

## Recover

| Result | Action |
| --- | --- |
| `409` | Check the current home. Wait for any other check or move to finish. |
| `folder` after a move | Read `message`, `changed`, `unreadable` and `reviews`. Fix the cause and start again. |
| Controller stopped or status unavailable | Restore connectivity, restart one Controller and check the state again. A completed switch stays in effect. The last warning does not survive restart, so compare the old folder. |
| File storage down | Restore storage. Factory retries deletion of incomplete copies. It never resumes a partial copy. |
