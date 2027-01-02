# Back up and restore

Run these commands in the Factory checkout with Docker and `make`.

| Server | Backup |
| --- | --- |
| `make up` | This page |
| `factory install` | [factory server backup](server-install.md#back-up-and-restore). Backups are not interchangeable |
| Downloaded Compose file | [Docker Compose](docker-compose.md#back-up) |
| Kubernetes, NixOS | [Kubernetes](kubernetes-backup.md), [NixOS](nixos-backup.md) |
| SQLite server | [SQLite commands](../features/rest-server-operations.md#backup-and-restore) |
| `factory start` | No command yet |

**Unencrypted: includes passwords, saved AI keys, their unlocking secret and all team data.** Only you can read the file. Factory rejects destinations writable by others. Protect every copy; encrypt off-site backups.

## What is saved

| Saved | Not saved |
| --- | --- |
| Tickets, comments, history, goals, schedules | The coding agent's login, including one in `.env`. For Pi: the whole `pi` folder, with its model settings |
| Pages, folder projects and their Git history | Factory's code, your changes to it, and files such as `docker-compose.override.yaml` |
| Accounts, invites, two-step sign-in | Docker images and container logs |
| Results and downloads in the default folder | **Downloads in S3 or in another folder** |
| AI keys, GitHub connection, alerts, settings | Caches |
| Unfinished work and agents' conversations | |
| The web certificate | |

For downloads in S3 or another folder, back up the database first, then copy the files separately within seven days. Restore both before you start Factory.

## Back up

Run `make backup`. To change the destination, use `make backup DESTINATION=/mnt/disk/factory` instead. For a longer wait, use `./bin/factory compose backup --wait 1h`.

The default folder is `~/factory-backups`; an earlier file is never replaced. Factory waits up to 10 minutes for running jobs, or `--wait`, and saves nothing if they still run. It then stops for a short time, so the pages and the database match.

Only checked backups get a final name. After failure or Ctrl-C check that Factory restarted; if not, run `make up`. After a power cut or killed command, run `make down && make up`.

### Every night with cron

This backs up at 03:00. Use a dedicated folder and keep a verified copy elsewhere before pruning old backups.

```cron
0 3 * * * cd "$HOME/factory" && make backup >> "$HOME/factory-backup.log" 2>&1
```

Check the log and cron's `PATH`. Copy backups to another disk.

## Restore

**Restore only files you made yourself.** Factory trusts the accounts, settings and secrets in a backup, and its damage check does not show who made it.

1. Get Docker and the same or newer Factory code.
2. Set `file` to the absolute backup path. For a transferred file, run `chmod 600 "$file"`.
3. Run `make restore BACKUP="$file"`. Stop on error and follow [recovery](#after-an-interruption).
4. Run `make up` with your usual options, such as `HARNESS=codex`. Plain `docker compose up` fails until `make up` has run once.
5. Sign in to the coding agent again.

The command changes nothing if the file is damaged, comes from a newer Factory, or does not fit on the disk. It cannot check Docker's own disk, which needs room for the database. Folder projects always go to `.local/factory-runtime/projects`, also when `FACTORY_PROJECTS_DIR` named another folder.

### Over an existing Factory

A restore refuses to run where data exists, unless you allow it:

```sh
make restore BACKUP="${file:?Set file first}" REPLACE=1
```

The old data is set aside, not deleted: files at `.local/factory-runtime.before-restore-<time>*`, and the database `factory_before_restore_<time>`. Both hold secrets. When you are happy with the restore, delete the files and drop the database:

```sh
docker compose exec postgres dropdb -U factory "${name:?Set name to the old database}"
```

### After an interruption

A failed restore normally leaves the earlier data unchanged; restart it with `make up`. For test copies always use [local settings](#test-a-restore). After interruption, `make up` and `make backup` stop until you run:

```sh
make restore RECOVER=1
```

Recovery puts the earlier Factory back or finishes the restore if the new database was in place. Restart with `make up` (`make up SHARE=off` for tests). Until then `.env` can be missing on purpose: **do not export `POSTGRES_PASSWORD` to get around it.** If recovery says its record is damaged, or earlier tickets keep waiting, see [Restore problems](restore-problems.md).

## Test a restore

Use a clean terminal and an unused project name on Docker Engine 28 or later: older versions can expose localhost ports to the network. Set `file` as above. **The copy runs schedules and sends alerts**: isolate it from external services.

```sh
git clone https://github.com/leehosanganson/factory "$HOME/factory-restore-test" &&
cd "$HOME/factory-restore-test" &&
export COMPOSE_PROJECT_NAME=factory-restore-test FACTORY_UI_PORT=9443 &&
unset FACTORY_UI_HOSTNAME FACTORY_UI_BIND FACTORY_PUBLIC &&
make restore BACKUP="${file:?Set file first}" &&
make up SHARE=off
```

At `https://localhost:9443/ui`, check a ticket, result and page history. Never retry with plain `make up`: backups can retain sharing. In the same terminal, verify the test folder and project, run `make down && docker compose down --volumes`, then delete the test folder.
