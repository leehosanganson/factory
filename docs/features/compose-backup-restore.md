# Back up and restore

Save everything your Docker Compose Factory keeps in one file, and put it back on this computer or a new one. Run both commands in the Factory folder, the one with `docker-compose.yaml` in it.

```sh
make backup
make restore BACKUP=~/factory-backups/factory-backup-factory-20260102T030405Z.tar.gz
```

Both need Docker. If Go is not installed, Docker builds the `factory` command first. With `bin/factory` already built, `./bin/factory compose backup` and `./bin/factory compose restore FILE` do the same.

This covers the stack you start with `make up`. It does not cover Kubernetes, bare metal, or the stack that `factory start` manages. For a server that uses SQLite, see [the SQLite commands](rest-server-operations.md#backup-and-restore).

## Keep the backup file private

The file holds passwords, saved AI keys together with the secret that unlocks them, and everything your team wrote. It is not encrypted. Factory makes it readable by you only, and refuses a folder that other people can write to. Keep every copy as private as the original, and encrypt a copy you store with someone else.

## What is saved

| Saved | Not saved |
| --- | --- |
| Tickets, comments, replies, history, goals and schedules | Your coding agent's own login (Claude, Pi, Codex, OpenCode or Gemini), including one set in `.env`. For Pi this is the whole `pi` folder, so also any model settings you put there |
| Pages, folder projects and their Git history | The Factory code, your own changes to it, and files such as `docker-compose.override.yaml` |
| Accounts, invites and two-step sign-in | Docker images |
| Finished results and their downloads | Caches, which Factory makes again |
| Saved AI keys, GitHub connection, alerts and other settings | The logs of the containers |
| Unfinished work in progress and the agents' conversations (Pi's too), so follow-up messages still work | |
| The web certificate, so browsers keep trusting Factory | |

## Back up

`make backup` writes a new file in `~/factory-backups` and never replaces an earlier one. `make backup DESTINATION=/mnt/disk/factory` picks another folder.

Factory stops for a short time during a backup, often well under a minute, so the pages and the database match. The page in the browser stays open but cannot save until Factory is back. A backup first waits up to 10 minutes for running jobs to finish; `./bin/factory compose backup --wait 1h` waits longer. If jobs are still running then, it saves nothing and says so.

The file gets its name only after it is complete and checked. If a backup fails or you press Ctrl-C, there is no file, and Factory starts again. If the computer loses power or the command is killed, run `make down` and then `make up`.

### Every night with cron

Run `crontab -e` and add this line, with your own Factory folder. It backs up at 03:00 and, only if that worked, deletes backups older than 14 days.

```cron
0 3 * * * cd "$HOME/factory" && make backup >> "$HOME/factory-backup.log" 2>&1 && find "$HOME/factory-backups" -name 'factory-backup-*.tar.gz' -mtime +14 -delete
```

Look at the log now and then. If it says `docker` or `go` was not found, add a `PATH=` line at the top of the crontab with the folders that hold them. A backup on the same disk does not survive a broken disk, so copy the files to another one.

## Restore

1. On a new computer, install Docker and get the Factory code, the same version as before or a newer one.
2. Run `make restore BACKUP=<file>`. If the file came from another computer, run `chmod 600 <file>` first.
3. Run `make up` the way you usually do, with the same options, such as `HARNESS=codex`.
4. Sign in to your coding agent again.

Use `make up` the first time, not plain `docker compose up`, which fails right after a restore. A restore leaves out the coding agent's login files and the sandbox's network settings, because they belong to one computer, and `make up` creates them again. After that, plain `docker compose up` works as before.

Restore only backup files you made yourself. A backup contains settings, accounts and secrets that Factory then trusts, and the check for damage does not show who made the file.

Before it changes anything, a restore checks that the file is complete and undamaged, and that it does not come from a newer Factory. If it does, update Factory and try again. An older backup is fine: Factory updates its data when it starts.

A restore also stops before changing anything if there is not enough free disk space to unpack the file. It cannot check the disk that Docker uses, which needs room for the database as well.

A restore refuses to run where a Factory already has data. To restore over it, add `REPLACE=1`:

```sh
make restore BACKUP=<file> REPLACE=1
```

This does not delete the old data. It sets it aside next to the restored files, in `.local/factory-runtime.before-restore-<time>`, and in a database named `factory_before_restore_<time>`. The command prints both names. Both hold secrets. Once you are happy with the restore, delete the files, and remove the database with `docker compose exec postgres dropdb -U factory <name>`.

If a restore fails, the data that was there is unchanged. Run `make up` to start it again.

If a restore is killed or the computer loses power, `make up` and `make backup` stop and name this command, which puts the earlier Factory back, or finishes the restore if the new database was already in place:

```sh
make restore RECOVER=1
```

The next `make restore BACKUP=<file>` does the same first. Until then `.env` may be missing. That is on purpose: Compose does not start without it, so nothing runs on half-restored data. Its earlier contents are next to the files that were set aside.

Pages and folder projects are always restored into `.local/factory-runtime/projects`, even if `FACTORY_PROJECTS_DIR` pointed somewhere else before.

## Test a restore

A backup is only proven once you have restored it. You can do that next to your real Factory, in a second copy of the code with its own name and port:

```sh
git clone https://github.com/leehosanganson/factory ~/factory-restore-test
cd ~/factory-restore-test
export COMPOSE_PROJECT_NAME=factory-restore-test FACTORY_UI_PORT=9443
make restore BACKUP=<file>
make up
```

Open `https://localhost:9443/ui`, sign in with your usual account, and look for a recent ticket, a result and a page with its history. The copy is a working Factory: schedules run and alerts are sent from it too, so do not leave it running. To remove it, in the same terminal and folder, run `docker compose down --volumes`, and then delete the folder.
