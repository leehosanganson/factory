# Back up a SQLite server

Back up and restore a server that keeps its records in SQLite. For PostgreSQL, see [Compose backup](compose-backup-restore.md) or the [table of backups](../reference/server-storage.md#upgrade).

## What to keep

| Part | In the database backup | In the bundle |
| --- | --- | --- |
| Jobs, tickets, notes and schedules | Yes | Yes |
| Job workspaces | No | Yes |
| The server JSON and every file it names: API key, verifiers, webhook secret, provider token and the others | **No** | **No** |
| `setup_directory`, with accounts and connections | **No** | **No** |
| The model key secret | **No** | **No** |
| Files of [`file_store`](../reference/server-storage.md#files) | **No** | **No** |
| The repositories in `repositories` and your projects folder | **No** | **No** |

The copies contain private text and some contain passwords: store them where only you can read them.

## Back up while the server runs

Run the command as the server's user. The destination folder must exist and be private. The names here are those of the [systemd guide](rest-server-systemd.md).

```sh
sudo install -d -o factory -g factory -m 0700 /var/backups/factory
sudo -u factory factory server backup --config /etc/factory/server.json --destination /var/backups/factory/jobs.db
```

Then copy the other parts:

```sh
sudo -u factory sh -c 'umask 077; tar -C / -czf /var/backups/factory/config.tar.gz etc/factory var/lib/factory/secrets var/lib/factory/state/setup'
```

Leave out folders that you do not have, and add every path from your server JSON that lies elsewhere. To match files and records exactly, stop the server for both steps.

## Back up with workspaces

A bundle holds the database and the workspaces. It is for a stopped server and can hold unpublished work.

1. Stop the server and every agent.
2. Run as the server's user, with the server's `XDG_STATE_HOME`:

   ```sh
   factory server bundle create --config /etc/factory/server.json --destination /var/backups/factory/bundle.tar.gz
   factory server bundle verify --source /var/backups/factory/bundle.tar.gz
   factory server bundle inspect --source /var/backups/factory/bundle.tar.gz
   ```

3. Copy the other parts as above and start the server.

The destination must be a new path in a private folder, outside the database and the workspaces. `inspect` shows `workspace=false` for a job that has none. A bundle holds at most 2 GiB and 100,000 entries.

## Restore

1. Stop the server. Move the old database away together with its `-wal` and `-shm` files. Do not delete them yet.
2. Restore the server JSON, the secrets, the setup folder and the files.
3. Put back the database:

   | From | Do |
   | --- | --- |
   | `jobs.db` | Copy it to `persistence.path`, mode `0600`, owned by the server's user. |
   | A bundle | `factory server bundle restore --source <bundle> --destination <new folder>`. Set `persistence.path` to `<new folder>/factory/rest-server/jobs.db` and `XDG_STATE_HOME` to the new folder. |

4. Use the same version of Factory as the backup, or a newer one. An older one refuses the database.
5. Run `factory server doctor`, start the server and check `/readyz`.
6. Open some old jobs and tickets. Queued jobs start at once. Jobs that were running are [interrupted work](interrupted-work.md).

Workspaces from a bundle are not connected to the Git repository. You can read them, but `reconcile` can refuse them.

## Try it

Test a restore before you need it, on an isolated computer. **A restored server starts queued jobs at once.** In a copy of the JSON, set `workers_enabled` to `false`, remove `provider`, and use other paths and another port. Use disposable repositories and credentials, never the production ones.
