# Server storage

Where a Factory server keeps its records and files, and what an upgrade does to them.

## Database

| `persistence` setting | Backend | Rule |
| --- | --- | --- |
| `backend` | all | `memory` (default), `sqlite` or `postgres`. |
| `path` | `sqlite` | Absolute. The parent folder must exist and be private (`0700`). |
| `dsn` | `postgres` | URL with host and database. Not together with `dsn_file`. |
| `dsn_file` | `postgres` | A [secret file](server-config.md#secret-files) with the URL on one line. Read once at start. |

| Backend | Keeps records after a restart | Server processes | Use |
| --- | --- | --- | --- |
| `memory` | **No: everything is lost** | 1 | A try-out. |
| `sqlite` | Yes | 1 | One computer. |
| `postgres` | Yes | Several | Remote Workers, GitHub webhooks, Kubernetes. |

The server does not start when the configured database is unavailable. It never falls back to memory. Schedules need SQLite or PostgreSQL.

- SQLite: a second server on the same file does not start. Do not remove the lock files while a server runs, and do not put the database on a network file system.
- PostgreSQL: all processes need the same `limits.workers`. The server needs a session connection, so do not use transaction pooling.
- Both keep all jobs and tickets, whatever their number or age: watch the disk. Each job keeps only its latest `limits.max_events_per_job` events.

Queued jobs start again after a restart. [Interrupted work](../guides/interrupted-work.md) covers the ones that were running.

## PostgreSQL with separate Workers

Set `workers_enabled` to `false` on the server and run [Workers](../features/rest-worker.md) elsewhere. A server without workers cannot [reconcile an interrupted publication](../guides/interrupted-work.md#check-what-was-published).

`factory worker --config` connects to PostgreSQL directly and holds its password. A standalone Worker reaches only the server's API.

## Files

`file_store` decides where job downloads, pictures and returned files go.

| `file_store` setting | Kind | Rule |
| --- | --- | --- |
| `kind` | both | `folder` or `s3`. |
| `path` | `folder` | Absolute and not `/`. Use a folder for Factory alone: it is set to mode `0700`. |
| `endpoint` | `s3` | Origin without a path. HTTPS, except on loopback or with `allow_http`. |
| `region`, `bucket`, `prefix` | `s3` | Where the objects go. |
| `access_key_id_file`, `secret_access_key_file` | `s3` | [Secret files](server-config.md#secret-files). |
| `ca_file` | `s3` | Extra certificate authority. |
| `allow_http` | `s3` | Permits HTTP. Keys and files then travel in clear text. |

| Without `file_store` | Files go to |
| --- | --- |
| `web_ui.setup_directory` is set | `files` in that folder |
| It is not set | Nowhere: there are no downloads |
| `memory` storage | `files-temporary`, cleared at every start. `s3` is refused. |

The bucket must exist and be private. The keys need to check the bucket, and read, write and delete objects below `prefix`. Workers do not need them.

Servers that share one PostgreSQL need S3 or one shared folder. A change of `file_store` does not move files: copy them first. If the store is unreachable, the server starts with a warning and downloads answer 503.

| File | Limit |
| --- | --- |
| Job download (ZIP) | 8 MiB |
| Preview | 1 MiB |
| Files returned by an agent | 50 MiB each, 200 MiB and 40 files per job |
| Proof pictures and clips | 4 MiB each, 16 MiB per job |

Unfinished and replaced files are deleted after 7 days. ZIP files in an old `downloads` folder stay readable and are never deleted.

## Workspaces

Work copies of the built-in workers are in `$XDG_STATE_HOME/factory/rest-server`, by default `~/.local/state/factory/rest-server`. `XDG_STATE_HOME` must be absolute. A database backup does not contain them.

| Workspace of | Kept |
| --- | --- |
| A successful job | 24 hours |
| A failed, canceled or interrupted job | Until you delete it. It can hold work that was never published. |

The server also keeps a copy of code changes that remote Workers send, until [`work_copy_days`](server-config.md#main-settings) after the ticket is completed.

## Upgrade

The server changes the database at start, before it opens the port. **There is no way back without a backup**: an older version refuses the changed database.

1. Back up the database, the files and the configuration.
2. Update the server.
3. Update the Workers.

To go back, stop all processes, restore the backup from before the upgrade, then start the older version.

| Storage | Backup |
| --- | --- |
| SQLite | [Back up a SQLite server](../guides/sqlite-backup.md) |
| PostgreSQL in Compose | [Compose backup and restore](../guides/compose-backup-restore.md) |
| PostgreSQL elsewhere | `pg_dump` and `pg_restore`, with the files backed up at the same moment |
