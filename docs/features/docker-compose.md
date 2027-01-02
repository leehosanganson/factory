# Run Factory with Docker Compose

Install, update and restore Factory on one Linux computer. Tested with Docker Engine 29 and Compose 5.8, not with Docker Desktop, rootless Docker, Podman or SELinux.

You need Docker, Compose v2 and a name that points at the computer.

**Anyone who controls the Worker container controls this computer**, because it holds the Docker socket. Let in only people you trust. Agents run in separate containers, without your keys, other projects or network.

## Start

1. Save [`compose.yaml`](../../deploy/compose/compose.yaml) in an empty folder, and [`.env.example`](../../deploy/compose/.env.example) beside it as `.env`. Its comments explain every setting.
2. Set `FACTORY_UI_HOSTNAME` to the name people open, such as `factory.home.arpa`. To try it on this computer only, set `localhost` and `FACTORY_UI_BIND=127.0.0.1`.
3. With your own HTTPS proxy, follow [Behind your reverse proxy](#behind-your-reverse-proxy) now.
4. Start Factory and read the admin password:

   ```sh
   docker compose up -d
   docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
   ```

5. Open `https://factory.home.arpa:8443` or your proxy's address, and sign in as `admin`. Without a proxy, the browser warns until you [trust the certificate](compose-local-control-plane.md#trust-the-certificate). Copy it out with `docker compose cp ui:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt`.
6. Under **Users → Agents**, open the agent, choose a model and save its key.

To use programs installed on this computer, see [Run agents on the Docker server](../guides/docker-host-worker.md).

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

Both belong to user 1000, or to `FACTORY_UID` and `FACTORY_GID`. Only that user and root can read `data`. Do not use 0: Factory would run as root.

Factory makes each secret on the first start and never replaces it. To bring your own, set its `_FILE` setting before that start; make the model key secret with `openssl rand -hex 32`, and the admin password at least 16 characters long. Later, change the admin password in Factory.

The server removes private work copies 7 days after a ticket closes. To change that, set `work_copy_days` (1–365) in `data/controller/server.json` and restart the `controller` service.

## Update

`dev` is the newest checked build; `nightly` moves daily. To stay on one build, set `FACTORY_VERSION` to a dated tag such as `nightly-20261226`.

1. Wait for running jobs: a restart stops them.
2. [Back up](#back-up).
3. With a dated tag, set the new one in `.env`.
4. Run `docker compose pull`, then `docker compose up -d`.

To go back, restore the backup together with the old version.

## Back up

With a [Worker outside Docker](../guides/docker-host-worker.md#back-up), use its steps instead. `factory server backup` does not cover this setup.

```sh
docker compose stop
(umask 077; sudo tar -czpf ~/factory-backup.tar.gz .env compose.yaml data projects)
docker compose up -d
```

Add any other Compose file you use, folders you moved elsewhere, and the files that `_FILE` settings name: a start needs them. The copy holds every password and key, unencrypted: keep it private.

## Restore

In an empty folder, run `sudo tar -xzpf <backup>`, then `docker compose up -d`.

## If it does not start

Run `docker compose logs prepare` for the cause.

| What you see | What to do |
| --- | --- |
| `Pool overlaps with other one on this address space` | Run `docker compose down`, then set a free `FACTORY_NETWORK` in `.env` |
| `Put that file back from your backup` | Restore that secret. Nothing was changed |
| Jobs fail after `docker system prune -a` | Run `docker compose up -d` |
| "This address is not secure" | Open the `https://` address |
| "The proxy in front of Factory changes its address", `421` or "Open Factory at its own address" | Open the name in `FACTORY_UI_HOSTNAME`, and keep the `Host` header in the proxy |

## Build the images

You need this only to run your own changes. On a computer with Docker, in a checkout of this repository:

```sh
registry=ghcr.io/leehosanganson
docker build --target controller -t "$registry/factory-controller:dev" .
docker build --target agent-worker -t "$registry/factory-worker:dev" .
docker build --target web -t "$registry/factory-ui:dev" .
docker build --provenance=false --target sandbox-agent -t "$registry/factory-sandbox-agent:dev" .
```

If you run Factory on another computer, copy them there with `docker save` and `docker load`. Skip `docker compose pull` for images you built. After building `dev` again, run `docker compose up -d --force-recreate`.

To change a coding agent's version in `agent-worker` and `sandbox-agent`, edit its exact version in `agent-tools/package.json`, refresh `agent-tools/pnpm-lock.yaml` with `pnpm install --lockfile-only` in `agent-tools/`, and rebuild both images.
