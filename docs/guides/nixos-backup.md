# Back up and restore on NixOS

For a [NixOS server](nixos-server.md) with its local PostgreSQL and generated secrets. Run each block in a root Bash shell. To upgrade, see [Upgrade](nixos-server.md#upgrade).

| Your setup | Change |
| --- | --- |
| No local Worker | Remove `factory-worker-local` and `factory-worker/local` from both blocks. Back up the Worker's folder on its own machine |
| Own database (`databaseURLFile`) | Use its backup and restore tools while Factory is stopped, in place of the database commands |
| Own secret files | Back them up separately, and remove their names from the key check in the restore |

## Back up

Wait for running jobs to finish. Use a new directory each time.

```sh
(
  set -eu
  umask 077
  mkdir /root/backup
  cd /root/backup
  systemctl stop factory-worker-local factory-controller factory-ui
  su -s /bin/sh factory-controller -c 'pg_dump -Fc factory-controller' > db.dump
  tar -C /var/lib -czf state.tar.gz factory-controller factory-worker/local factory-secrets factory-ui
  gzip -t state.tar.gz
  pg_restore -l db.dump >/dev/null
  sha256sum db.dump state.tar.gz > SHA256SUMS
  systemctl start factory-ui factory-controller factory-worker-local
)
```

On failure fix the cause, restart with the last command and retry in a fresh directory. Never reuse a partial backup.

The blocks do not save these. Keep them with the backup in encrypted storage off the machine:

- the admin password file and any secret files of your own
- your Nix configuration with `flake.lock`
- Git checkouts outside `/var/lib/factory-worker/local`

**The backup holds passwords and every secret.**

## Restore

This replaces the database and files. Use the same machine, Factory version and configuration, and only a backup you trust. You need room under `/var/lib` for a second copy.

1. Keep everyone off Factory until you finish.
2. Before the first attempt, verify the backup checks below, then save the current state: run the backup block with `/root/original` instead of `/root/backup`, omitting the final start. Save the matching external files too.
3. With services stopped, restore the matching admin password, external secrets and Git checkouts.
4. Run:

```sh
(
  set -eu
  umask 077
  cd /root/backup
  sha256sum -c SHA256SUMS
  gzip -t state.tar.gz
  pg_restore -l db.dump >/dev/null
  stage=$(mktemp -d /var/lib/factory-restore.XXXXXXXX)
  trap 'rm -rf "$stage"' EXIT
  tar -C "$stage" -xzpf state.tar.gz
  for key in api-key model-key-secret remote-worker-secret operator-verifier.json; do
    test -s "$stage/factory-secrets/$key"
  done
  systemctl stop factory-worker-local factory-controller factory-ui factory-secrets
  su -s /bin/sh postgres -c 'pg_restore --clean --if-exists --create --exit-on-error -d postgres' < db.dump
  for dir in factory-controller factory-worker/local factory-secrets factory-ui; do
    mv --exchange -T "$stage/$dir" "/var/lib/$dir"
  done
  systemctl start factory-ui factory-controller factory-worker-local
)
```

5. Sign in, check the Worker and your projects, then delete `/root/original`.

On failure stop the services, fix the cause and repeat from step 3, never overwriting `/root/original`. To go back, restore its external files and run the restore block with `/root/original` instead of `/root/backup`.
