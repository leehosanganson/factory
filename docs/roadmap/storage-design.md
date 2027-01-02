# Storage design: nothing important lives only on a Worker

Status: partly built (file store for downloads and work copies, Worker heartbeat grace and finished-ticket cleanup, and PostgreSQL note tables/proposals exist; DB notebook creation/migration, cross-Worker continuation, cross-project note linking, and SQLite DB notes remain). Last checked: 2 January 2027.

Companion to [target architecture](architecture.md). Shipped file-store settings are in [server configuration](../features/rest-server-config.md#job-downloads).

## Rule and three durable homes

Target: a Worker may vanish at any moment, and only its running attempt is lost. Workers hold local copies only as caches.

**Not true yet.** Until notebooks are in the database (step 2), a trial server must not hold notes that matter, unless its Worker is always on and its notebook folder is copied.

| Home | Holds | Rationale |
| --- | --- | --- |
| **Database** | Note text, every saved version, asset metadata (type, project, name, permissions) | Small, frequent writes; needs search, ACLs, and live editing |
| **File store** (`folder` default or `s3`, e.g. Garage/AWS) | Pictures, uploads, job downloads, unfinished ticket work copies | Large, immutable blobs |
| **Code host** (GitHub, GitLab) | Code and line-by-line review | Existing source of truth; Factory does not replace it |

Agreed, not built: new code projects need a code host; notes, files and tickets do not. Existing code projects without one stay on their Worker and say "Only on this computer".

## Contracts

- **Runs surviving restarts:** A Worker already keeps working for 40 seconds while it cannot reach the Controller (the lease is 1 minute). A refusal by the Controller ends the attempt at once. Still planned: buffer finished results locally while the Controller is unreachable (late post-lease results stored for inspection without replacing newer work), and auto-close expired-lease runs as interrupted without auto-replaying (a pull request may already exist).
- **File store:** `folder` (default) and `s3` share one read/write/delete interface. Uploads use random keys and never mutate in place (new version = new object; no S3 versioning needed, matching Garage); DB holds name, size, media type, and SHA-256.
- **DB-authoritative cleanup:** write DB row `pending` -> write bytes -> mark `ready`; delete sets a timestamp. Daily cleanup deletes bytes only for rows `pending` or `deleted` for 7 days, then deletes rows, never listing the bucket and never deleting files referenced by any kept note version.
- **Backup order (data-loss rule):** back up the database first, then the file store within 7 days so every DB reference exists in the file copy.
- **Access & limits:** only the Controller accesses the file store. Browsers and Workers request files through it, and it checks who may see each asset. The bucket stays private; Workers hold no key for it. Invalid config fails startup closed; unreachable S3 at startup logs a warning while notes/tickets keep running and files return unavailable. Limits: 8 MB job download, 10 MB picture, 20 MB source upload.
- **Database notes:** immutable note ID across renames/moves; every save adds a version with its text, time, author and, for an agent, the run. A restore adds a version and removes nothing. The live-edit journal is written separately from the version. **Download all** exports plain `.md` files (with embedded type) and pictures without a Worker. Workers receive Markdown copies with versions; an agent on a code ticket receives a notebook only if everyone who can open the ticket can open the notebook. Agent edits return as per-note proposals (create, edit, rename, remove) with conflict merge and single-transaction Keep All; omitted notes are not deletions.
- **Notebook migration gate (unbuilt):** migrate one notebook at a time with no pending review; block new writes and job claims, drain active writes/jobs, and reserve names before folder creation. Flush or recover every accepted edit that has not reached the folder, on every server; refusing a delayed save is not enough. Compare the count and checksum of pages, versions, pictures and uploads before switching. Leave the old folder untouched.
- **Code & unfinished work today:** when a run ends with an error, the Worker uploads a work copy, and only after any attempt to publish. The copy leaves out `.env` and other files that are never published, includes `change.bundle` only when a commit exists, and is kept for `work_copy_days` (default 7) after the ticket closes. A copy over 8 MB is not saved. The hourly cleanup removes a finished ticket's folder only when all its work was sent.
- **Code & unfinished work, target:** at the end of every run, also a failed or stopped one, save the changed and new files with their base commit **before** publishing, so a failed push loses nothing. The ticket names the files left out. Any Worker can then continue the ticket. Never push unfinished work to a code host: that leaks drafts and can start automation. The first version leaves out the agent's session, which may hold private text. Copies during a run come later.

## Remaining order of work

1. **Restart-resilient runs:** buffered late results and safe auto-close of expired runs without replay.
2. **DB notebooks:** add create/move route and migration tool (PostgreSQL tables, proposals, pictures, sources, search, and Worker reading copies exist, but no route creates or moves a DB notebook). Agent runs that need a notebook folder do not work with DB notebooks yet.
3. **Cross-project note links:** one shared row, never a copy; UI shows newly exposed users before confirmation; unlinking revokes access immediately.
4. **Cross-Worker ticket continuation** from saved file-store work copies.
5. **Retire folder notebooks** once SQLite servers also support DB notebooks.

## Rejected options

| Option | Reason rejected |
| --- | --- |
| Notes as S3 objects | Requires DB/S3 agreement per save; live editing, search, and ACLs already need DB. |
| Git repo on Controller | Search, ACLs, and cross-project links stay outside Git; every save invokes Git. |
| Shared network folder | Fragile Git/file locks; remote Workers would need storage access. |
| Mandatory S3 for everyone | Adds a service for single-host installs, hurting onboarding ([competitive review](../competitive-review.md)). |
| Bundled MinIO | Open-source version unmaintained; Garage fits the S3 contract. |

## Owner decisions and open points

- **Accepted by the owner on 2026-12-25:** notes move to the database and stay downloadable as Markdown, though the live folder can no longer be opened in another editor; a folder by default and S3 optional, with Garage in the homelab; a code host for new code projects.
- **Known risk:** the homelab's Garage keeps one copy. This design protects against losing a Worker, not the storage itself. The owner has put a second copy aside for now.
- **Open:** the backup and restore commands must include `folder` file stores and warn when `s3` is left out; a limit on kept note versions (none for now).
