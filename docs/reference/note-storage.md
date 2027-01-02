# Note storage and Worker transport

Reference for where notebooks live (PostgreSQL or a Worker's projects folder), multi-folder projects, picture storage, and how the Controller routes calls to Workers. For route schemas, see the [HTTP API](../openapi/rest-api-v1.json).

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

## PostgreSQL notebooks

Notes stored in PostgreSQL support live editing, saves, history, restores, pictures, source uploads, and ZIP downloads without any Worker connected. New notebooks start here, and older ones in a Worker's folder [move here by themselves](../guides/move-notebook.md), once.

An admin or dashboard operator can check one folder without changing it: `GET /v1/folder/notebooks/{name}/move-check`. The report counts distinct note and picture paths (including removed ones), readable note versions including removals and direct edits, uploads and bytes, and gives read time, a checksum, skipped old versions and blockers. `skipped` and `other` each show up to 100 names of at most 1,100 bytes. `skipped_omitted` and `other_omitted` count the rest. Trust only complete reports without blockers. Each Controller runs one check at a time, up to 5 minutes and 20,000 entries.

- **Names:** The name is a slug of the title and a random suffix, such as `garden-k3wq7z`. When another project in a Worker's folder has the same name, the database notebook wins and **Settings** > **Code** > **Projects folder** asks to rename the folder. Factory sets up no Git in it. The old folder of a notebook that moved is not listed.
- **File store:** Pictures and source uploads live in the Controller's [file store](server-storage.md#files). If unavailable, text still opens and saves; file operations return `503 file_unavailable`.
- **Uploads and cleanup:** Send all chunks of one upload to the same API process (a restart requires re-uploading). Unfinished or deleted files are purged daily after 7 days (`NoteFileKeep`), except pictures referenced by any saved version.
- **Backup order:** Back up PostgreSQL first, then the file store within 7 days.
- **Sessions and moves:** One API process must serve all tabs of a live note. Sessions follow note IDs across renames (~15 seconds for open tabs to follow) and folder-to-PostgreSQL migrations without dropping unsaved text, suggestions, or comments. Pending saves never write to a changed home. While a notebook is copying into the database, writes return `409 notebook_busy`.
- **Several servers:** One server at a time moves notebooks or cleans up after a move. A PostgreSQL lock keeps the others out, and ends with the server that held it.
- **Agent work:** Any updated Worker able to run the chosen agent can run tickets or live delegations without a local folder copy; restricted projects require a sandboxed Worker. Agent copies stay private to the requester until added as suggestions and are dropped after completion (or within ~1 hour after a crash). If storage is unreachable when results arrive, Factory retries about once a minute (surviving restarts). Suggestions are skipped if the requester lost access or their account was removed.

## Worker folder notebooks

Every notebook of a server with SQLite or memory storage, and with PostgreSQL the ones that have not moved yet. Without a Worker such a server makes no notebook (`503`).

**Backup warning:** Back up the Worker's projects folder directly. A Controller backup alone does not protect folder notebooks.

On a Worker, each notebook is a first-level Git folder under `projects_folder` with Markdown files under `pages/` and optional sources under `sources/`.

| Rule | Detail |
| --- | --- |
| Directory slug | Lowercase letters, digits, dashes (up to 39 chars), with `-2`..`-99` suffix when taken; restricted projects get a random suffix so names do not leak hidden notebooks (`409 worker_outdated` on old Workers) |
| Title | Stored in notebook metadata; 1–80 chars, no control characters |
| Built-in templates | `blank` (default), `compare-options`, `house-renovation`, `property-purchase`, `product-research`, `diary`; unknown templates are refused |
| Page file names | Directly under `pages/`, ending in `.md`; stem <=120 chars and <=200 bytes; forbids `/ \ : * ? " < > |`, invisible/control chars, leading `.`/` `/`~`/`-`, trailing `.`/` `, Windows reserved names (`con`, `prn`, `aux`, `nul`, `com*`, `lpt*`), `id_*`, and names containing `.env`, `.pem`, or `.npmrc` |
| Case collisions | New pages refuse case-insensitive duplicates; pre-existing duplicates remain readable |
| URL encoding | Percent-encode only the `{file}` segment (`pages/Opening%20hours.md`); older Workers return `409 worker_outdated` |
| Limits | 256 KiB/page, 200 pages/notebook, 200 MiB and 5,000 files total per folder; invalid entries appear under **Not shown** |

## Picture storage and uploads

Pictures live beside pages in `pages/` (or the Controller file store for database notes).

| Limit or rule | Value |
| --- | --- |
| Allowed types | `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp` (case-insensitive); magic bytes must match; SVG refused |
| Size / count | 10 MiB per picture; 500 pictures per notebook |
| Folder headroom | Uploads stop 20 MiB and 500 files short of the 200 MiB / 5,000-file folder cap (`409 notebook_full`) |
| Upload route | `POST /v1/folder/notebooks/{notebook}/pictures` with `{"upload": "<32-hex>", "file", "offset", "data": "<base64>", "done"}` or `{"upload", "abort": true}` |
| Chunk / concurrency | 256 KiB max chunk; up to 8 concurrent uploads per notebook; taken names get a numeric suffix (`Kitchen plan 2.png`); identical content under the same name deduplicates |
| Upload errors | `400 invalid_request`, `400 worker_outdated`, `413 picture_too_large`, `409 notebook_full`, `409 notebook_busy`, `409 upload_lost` |
| Read route and cache | `GET .../pictures/{file}` (`404` for missing or hidden); Worker pictures cached in Controller memory up to 64 MiB server-wide, 30 s freshness, max 4 concurrent reads, 25 s read timeout |

## Reaching the Worker

Signed-in dashboard users (operators and submitters) can access `/v1/folder/notebooks` routes for notebooks they can open; writes require same-origin requests and `X-CSRF-Token`. Other projects-folder routes remain operator-only.

The Controller queues folder operations in memory and Workers poll `POST /v1/worker/notebook/sync`.

| Parameter | Value |
| --- | --- |
| Worker sync interval | 2 s idle; 1 s while hot (30 s after a call); 50 ms for 2 s while receiving picture chunks |
| Worker availability TTL | 60 s since last sync (`503 notebook_unavailable` otherwise; browser retries twice at 2 s and 4 s with same `Idempotency-Key`) |
| Startup report grace | 6 s after server start before reporting a notebook missing |
| Multi-Worker selection | Prefers Workers reporting in the last 10 s, then ready state, then lowest Worker ID; agent results apply on the Worker that produced them while connected; without PostgreSQL, new notebooks prefer a Worker that already has notebooks |
| Request wait / op expiry | 10 s browser wait (`504 notebook_timeout`); unclaimed calls expire after 15 s |
| Queue caps | 64 pending ops server-wide; 8 per notebook; 8 pending searches per Worker (1 handed out at a time, after normal ops); 4 picture reads (handed out last) |
| Search limits | `GET /v1/folder/notebooks/search?q=...`: 1–200 chars, 2 s / 8 MiB per Worker, 20 results total across Workers and database (`truncated: true` if any Worker misses the deadline) |
| Page links limits | `GET .../pages/{file}/links` (2 s / 8 MiB scan); `GET .../pages?links=true` caps at 50 links/page and 2,000/notebook (`409 worker_outdated` on old Workers) |

**Timed-out saves:** A `504` save may still have completed on the Worker; reload the page before retrying.
