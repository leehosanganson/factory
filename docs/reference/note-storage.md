# Note storage

Reference for PostgreSQL notebooks, multi-folder projects, picture storage, and notebook API limits. For route schemas, see the [HTTP API](../openapi/rest-api-v1.json).

## PostgreSQL notebooks

Factory serves notes only from PostgreSQL and its [file store](server-storage.md#files). Without PostgreSQL (on SQLite or memory storage), notebook routes return `503 notebook_unavailable` ("Notes need PostgreSQL."). Live editing, saves, history, restores, pictures, source uploads, and downloads run directly on the Controller without a Worker.

- **Names and titles:** The name is a slug of the title and a random suffix, such as `garden-k3wq7z`. Titles are 1–80 characters with no control characters. Built-in templates: `blank` (default), `compare-options`, `house-renovation`, `property-purchase`, `product-research`, `diary`.
- **Page file names:** Directly under `pages/`, ending in `.md`; stem <=120 chars and <=200 bytes; forbids `/ \ : * ? " < > |`, invisible/control chars, leading `.`/` `/`~`/`-`, trailing `.`/` `, Windows reserved names (`con`, `prn`, `aux`, `nul`, `com*`, `lpt*`), `id_*`, and names containing `.env`, `.pem`, or `.npmrc`. Case-insensitive duplicates are refused. Percent-encode only the `{file}` segment (`pages/Opening%20hours.md`).
- **Limits:** 256 KiB/page, 200 pages/notebook.
- **Old folder notebooks:** If a Worker still reports a folder of kind `notebook`, **Settings** > **Code** > **Projects folder** marks it `unsupported` and names revision `b4cd906` ([Old folder notebooks](../guides/move-notebook.md)). Factory never reads, modifies, or treats it as a code project. Already-moved folders are hidden. If a code folder has the same name as a database notebook, the notebook wins and the folder asks to be renamed.
- **File store:** Pictures and source uploads live in the Controller's [file store](server-storage.md#files). If unavailable, text still opens and saves; file operations return `503 file_unavailable`.
- **Uploads and cleanup:** Send all chunks of one upload to the same API process (a restart requires re-uploading). Unfinished or deleted files are purged daily after 7 days (`NoteFileKeep`), except pictures referenced by any saved version.
- **Backup order:** Back up PostgreSQL first, then the file store within 7 days.
- **Live sessions:** One API process must serve all tabs of a live note. Sessions follow note IDs across renames (~15 seconds for open tabs to follow) without dropping unsaved text, suggestions, or comments.
- **Agent work:** Any updated Worker able to run the chosen agent can run tickets or live delegations without a local folder copy; restricted projects require a sandboxed Worker. Agent copies stay private to the requester until added as suggestions and are dropped after completion (or within ~1 hour after a crash). If storage is unreachable when results arrive, Factory retries about once a minute (surviving restarts). Suggestions are skipped if the requester lost access or their account was removed.

## Multi-folder projects

A multi-folder project groups notebooks and code folders under one `#project/<id>` page. Each folder belongs to at most one project; a standalone folder keeps its own page.

| Rule | Detail |
| --- | --- |
| Persistence | Requires SQLite or PostgreSQL; memory storage disables multi-folder projects (`503 durable_store_required`) |
| Limit | 100 projects that you created and can still see (`409 project_limit`) |
| Visibility | Determined by the main folder; users who cannot open a project see its folders as standalone |
| Rename / move folders you can open | Anyone who sees the project |
| Set main folder, remove main folder, delete project | Creator or admin only (`403 forbidden`); connected agents cannot change the main folder |
| Main folder removal | Cannot leave while other folders remain (`409 main_folder`) |
| Deleting a project | Keeps all folders intact |

`POST /v1/folder/notebooks` accepts an optional `project` ID you can see (`404` if hidden or missing) and reports in `placed` whether the notebook joined it; it never becomes the main folder.

## Picture storage and uploads

Pictures live in the Controller's file store and are served directly by the Controller.

| Limit or rule | Value |
| --- | --- |
| Allowed types | `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp` (case-insensitive); magic bytes must match; SVG refused |
| Size / count | 10 MiB per picture; 500 pictures per notebook |
| Upload route | `POST /v1/folder/notebooks/{notebook}/pictures` with `{"upload": "<32-hex>", "file", "offset", "data": "<base64>", "done"}` or `{"upload", "abort": true}` |
| Chunk / concurrency | 256 KiB max chunk; up to 8 concurrent uploads per notebook; taken names get a numeric suffix (`Kitchen plan 2.png`); identical content under the same name deduplicates |
| Upload errors | `400 invalid_request`, `413 picture_too_large`, `409 notebook_full`, `409 notebook_busy`, `409 upload_lost`, `503 file_unavailable` |
| Read route | `GET .../pictures/{file}` (`404` for missing or hidden; `503 file_unavailable` if the file store is unreachable) |

## Access, search and links

Signed-in dashboard users (operators and submitters) can access `/v1/folder/notebooks` routes for notebooks they can open; writes require same-origin requests and `X-CSRF-Token`. Other projects-folder routes remain operator-only.

| Route | Limits |
| --- | --- |
| `GET /v1/folder/notebooks/search?q=...` | 1–200 chars, 8 MiB scan, 20 results total (`truncated: true` if capped) |
| `GET .../pages/{file}/links` | Scans up to 8 MiB of pages in the notebook |
| `GET .../pages?links=true` | Caps at 50 links/page and 2,000/notebook |
| `POST /v1/worker/notebook/sync` | Accepted for Worker compatibility; always returns `{"hot":false,"ops":[]}` |
