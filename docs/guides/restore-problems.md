# Restore problems

Two rare problems after `make restore` or `factory server restore`. For the normal steps and for an interrupted restore, see [Back up and restore](compose-backup-restore.md#restore).

## If the record of a restore is damaged

For a checkout only. Stop at any failure and retry the failed step after fixing it. On a test copy, always [disable sharing](compose-backup-restore.md#test-a-restore) when starting. For an installed server, keep it stopped and check the installation folder.

A restore records its progress in `.factory-restore.json`. Recovery stops when that file is damaged.

1. If `.env` exists and you did not make it again yourself, nothing is half changed. Delete `.factory-restore.json` and run `make up`. You are done.
2. Look for `.local/factory-runtime.before-restore-<time>.env`. If there is none, this folder had no Factory before. Restore into a new checkout with its own `COMPOSE_PROJECT_NAME`, as in [Test a restore](compose-backup-restore.md#test-a-restore).
3. Copy `.local` to a fresh private directory. Use `sudo cp -a` if other users own files.
4. Set `OLD` to the matching path without `.env`, for example `OLD=.local/factory-runtime.before-restore-20261222T101500Z`. List the databases:

```sh
docker compose --env-file "${OLD:?Set OLD first}.env" up --detach --wait postgres &&
docker compose --env-file "$OLD.env" exec postgres psql -U factory -d postgres -lqt &&
docker compose --env-file "$OLD.env" down
```

5. If the list failed, run `docker compose --env-file "$OLD.env" down` before retrying. Otherwise look for `factory_restore_<time>` with the time of `$OLD`, in lower case: `20261222T101500Z` becomes `20261222t101500z`.

   - **Not in the list:** the restored database is in use. Finish the restore with `cp .local/.factory-restore-*.partial/env .env`.
   - **In the list:** the earlier database is in use. Go back, in this order:
     1. If `.local/.factory-restore-*.partial` has no `runtime` folder, `.local/factory-runtime` holds the restored files. Run `mv .local/factory-runtime .local/restored-files`.
     2. If `$OLD` exists and `.local/factory-runtime` does not, run `mv "$OLD" .local/factory-runtime`.
     3. Run `cp "$OLD.env" .env`. You can drop the database `factory_restore_<time>` later.

6. Run `chmod 600 .env`, delete `.factory-restore.json` and run `make up`. Browsers may have to trust the certificate again.

## If earlier tickets keep waiting after a restore

A ticket says that the computer with its files is not available. This happens when the Worker got a new ID and the backup is from a Factory that did not note the old one.

1. Read the old `worker_id`: `tar -xOzf <file> runtime/worker/remote-worker.json`. The output also holds the Worker's settings; do not share it.
2. Add it to `.local/factory-runtime/worker/remote-worker.json`, in the list that may already be there: `"former_worker_ids": ["local-worker-0123abcd"]`.
3. Run `docker compose restart worker`.

For `factory install`, run `factory server stop`, change `runtime/worker/remote-worker.json` in the [installation folder](server-install.md#manage), then run `factory install`.
