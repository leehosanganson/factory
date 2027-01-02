# Storage design: nothing important lives only on a Worker

Status: partly built (file store for downloads and work copies, Worker heartbeat grace and finished-ticket cleanup, and PostgreSQL note tables/proposals exist; DB notebook creation/migration, cross-Worker continuation, cross-project note linking, and SQLite DB notes remain). Last checked: 2 January 2027.

Companion to [target architecture](architecture.md). Shipped file-store settings are in [server configuration](../features/rest-server-config.md#job-downloads).

## Rule and three durable homes

A Worker may vanish at any moment without losing notes, uploaded files, or finished work; only an in-progress run can be lost. Workers hold local copies only as caches.

| Home | Holds | Rationale |
| --- | --- | --- |
| **Database** | Note text, every saved version, asset metadata (type, project, name, permissions) | Small, frequent writes; needs search, ACLs, and live editing |
| **File store** (`folder` default or `s3`, e.g. Garage/AWS) | Pictures, uploads, job downloads, unfinished ticket work copies | Large, immutable blobs |
| **Code host** (GitHub, GitLab) | Code and line-by-line review | Existing source of truth; Factory does not replace it |

Exception: existing code projects without a code host stay marked "Only on this computer" on their Worker; new code projects require a code host (non-code projects do not).

## Contracts

- **Runs surviving restarts:** Workers already retry transient heartbeat failures across Controller restarts (40s grace within the 1m lease). Still planned: buffer finished results locally while the Controller is unreachable (late post-lease results stored for inspection without replacing newer work), and auto-close expired-lease runs as interrupted without auto-replaying (a pull request may already exist).
- **File store:** `folder` (default) and `s3` share one read/write/delete interface. Uploads use random keys and never mutate in place (new version = new object; no S3 versioning needed, matching Garage); DB holds name, size, media type, and SHA-256.
- **DB-authoritative cleanup:** write DB row `pending` -> write bytes -> mark `ready`; delete sets a timestamp. Daily cleanup deletes bytes only for rows `pending` or `deleted` for 7 days, then deletes rows, never listing the bucket and never deleting files referenced by any kept note version.
- **Backup order (data-loss rule):** back up the database first, then the file store within 7 days so every DB reference exists in the file copy.
- **Access & limits:** only the Controller accesses the file store (private bucket; no Worker keys). Invalid config fails startup closed; unreachable S3 at startup logs a warning while notes/tickets keep running and files return unavailable. Limits: 8 MB job download, 10 MB picture, 20 MB source upload.
- **Database notes:** immutable note ID across renames/moves; every save/restore appends a version; live checkpoints write directly to DB; **Download all** exports plain `.md` files (with embedded type) and pictures without a Worker. Workers receive Markdown copies with versions; an agent on a code ticket receives a notebook only if everyone who can open the ticket can open the notebook. Agent edits return as per-note proposals (create, edit, rename, remove) with conflict merge and single-transaction Keep All; omitted notes are not deletions.
- **Notebook migration gate (unbuilt):** migrate one notebook at a time with no pending review; block new writes and job claims, drain active writes/jobs, flush pending live edits across servers, reserve names before folder creation, verify counts and checksums before switching, and leave the old folder untouched.
- **Code & unfinished work:** Workers already upload sanitized work copies (`change.bundle` in zip, omitting `.env`/unpublishable files; retained `work_copy_days`, default 7) and sweep finished ticket folders hourly via `/v1/worker/cleanup`. Still planned: resume a ticket on any Worker from the saved work copy (never push unfinished work to a code host, which leaks drafts or triggers CI). Agent session transcripts are omitted in v1 (may sit beside private logins); periodic mid-run snapshots wait on sandbox support.

## Remaining order of work

1. **Restart-resilient runs:** buffered late results and safe auto-close of expired runs without replay.
2. **DB notebooks:** add create/move route and migration tool (PostgreSQL tables, proposals, pictures, sources, search, and Worker reading copies exist, but no route creates or moves a DB notebook). Until done, trial servers still keep notebooks on Worker disk.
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

- **Approved:** move notes to DB (with Markdown export); `folder` default + optional S3 (Garage in homelab); require code host for new code projects.
- **Open:** offsite replication for single-copy storage (deferred); backup/restore CLI must include `folder` file stores and warn when `s3` is excluded; note version retention cap (unlimited for now).
