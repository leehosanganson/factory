# Run Factory with Docker Compose

Use Linux, Docker, Compose v2 and a name pointing here. Tested with Engine 29 and Compose 5.8, not Docker Desktop, rootless Docker, Podman or SELinux.

**Worker access gives host control** through the Docker socket. Trust all users. Agents run separately, without your keys, other projects or network.

## Start

1. Save [`compose.yaml`](../../deploy/compose/compose.yaml) in an empty folder and [`.env.example`](../../deploy/compose/.env.example) as `.env`.
2. Set `FACTORY_UI_HOSTNAME=factory.home.arpa` with your name. For local use set `FACTORY_UI_HOSTNAME=localhost` and `FACTORY_UI_BIND=127.0.0.1`.
3. Using a [reverse proxy](#behind-your-reverse-proxy)? Configure it now.
4. Start and read the password:

   ```sh
   docker compose up -d &&
   docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
   ```

5. Sign in as `admin` at `https://factory.home.arpa:8443` or your proxy. Without a proxy, [trust the certificate](share-factory.md#trust-the-certificate) to clear browser warnings: `docker compose cp ui:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt`.
6. Under **Users → Agents**, open the agent, choose a model and save its key.

[Use programs on this computer](docker-host-worker.md).

## Behind your reverse proxy

Set these in `.env`. Factory then serves plain HTTP on port 8443.

| Your proxy | `FACTORY_PROXY_ADDRESS` | `FACTORY_UI_BIND` | Forward to |
| --- | --- | --- | --- |
| In a container on this computer | `10.213.0.33` | `172.17.0.1` | `http://172.17.0.1:8443` |
| On this computer, not in a container | `10.213.0.33` | `127.0.0.1` | `http://127.0.0.1:8443` |
| On another computer | Its address | Leave it out | Port 8443 of this computer |
| In a container on this stack's `web` network | `10.213.0.32/28` | `127.0.0.1` | `http://ui:8443` |

- Without `FACTORY_UI_BIND`, your network can reach port 8443 and send passwords unencrypted.
- `172.17.0.1` is Docker's usual address. Check yours with `ip address show docker0`.
- With a wrong `FACTORY_PROXY_ADDRESS`, all visitors count as one: one person's wrong passwords make everybody wait.
- The proxy must keep the `Host` header. Caddy, Traefik and Nginx Proxy Manager do. For nginx, add:

```nginx
proxy_set_header Host $http_host;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
```

## Files and secrets

| Folder | Holds | Setting |
| --- | --- | --- |
| `data` | The database, files and every secret | `FACTORY_DATA_DIR` |
| `projects` | Your Git repositories | `FACTORY_PROJECTS_DIR` |

Set `FACTORY_UID` and `FACTORY_GID` (default 1000) for both folders. Only that user and root can read `data`. Never use 0: Factory would run as root.

Factory creates secrets once. For your own, set `_FILE` paths before startup; use `openssl rand -hex 32` for the model secret and 16+ characters for the admin password. Change passwords in Factory afterwards.

Private work copies expire 7 days after ticket closure. Change `work_copy_days` (1–365) in `data/controller/server.json`, then restart `controller`.

## Update

`dev` tracks checked builds; `nightly` moves daily. For rollback, retain the running images under fixed tags.

1. [Back up](#back-up).
2. For dated builds, change `FACTORY_VERSION` in `.env` (example: `nightly-20261226`).
3. Run `docker compose pull && docker compose up -d`. If startup fails, fix and retry or [restore](#restore) with the old images.

## Back up

Wait for jobs and stop writes. For a [host Worker](docker-host-worker.md#back-up), include its extra steps. `factory server backup` cannot back up Compose.

Adjust paths for moved folders; include extra Compose files and `_FILE` secrets. Use `sudo` to archive, check, copy and extract files owned by other users. Keep the backup directory outside all source folders.

```sh
(
  set -eu
  umask 077
  backup=$(mktemp -d "$HOME/factory-backup.XXXXXXXX")
  docker compose stop
  sudo tar -czpf "$backup/factory.tar.gz" .env compose.yaml data projects
  sudo tar -tzf "$backup/factory.tar.gz" >/dev/null
  docker compose up -d
  echo "$backup"
)
```

Only use backups from successful runs. On failure, keep the previous backup, fix the cause and restart with `docker compose up -d`. Encrypt copies: they contain passwords and keys.

## Restore

Use only trusted archives. Stop the old stack (`docker compose down`) and keep its files. In an empty folder, run `sudo tar -xzpf /path/to/factory.tar.gz`.

Restore external paths separately into empty locations.

Only after success, point `.env` at the restored paths, select matching images and run `docker compose up -d`. On failure, stop any partially started copy with `docker compose down`. Retry in fresh folders or restart the untouched original from its folder with `docker compose up -d`.

## If it does not start

Run `docker compose logs prepare` for the cause.

| What you see | What to do |
| --- | --- |
| `Pool overlaps with other one on this address space` | Run `docker compose down`, then set a free `FACTORY_NETWORK` in `.env` |
| `Put that file back from your backup` | Restore that secret. Nothing was changed |
| Jobs fail after `docker system prune -a` | Run `docker compose up -d` |
| "This address is not secure" | Open the `https://` address |
| "The proxy in front of Factory changes its address", `421` or "Open Factory at its own address" | Open the name in `FACTORY_UI_HOSTNAME`, and keep the `Host` header in the proxy |

To run your own changes, [build the images](../development/images.md).
