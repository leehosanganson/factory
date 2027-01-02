# Run Factory with Docker Compose

There is no versioned release yet. The images on `ghcr.io/leehosanganson` follow the newest code: `FACTORY_VERSION=dev` is the last change that passed every check, and `nightly` moves once a day. To stay on one build, use a dated tag such as `nightly-20261226`. See [Images and tags](../guides/desktop-launcher.md#images-and-tags).

You need two files, a Linux computer with Docker and Compose v2 or later, and a name that points at it.

## Start

1. Put [`compose.yaml`](../../deploy/compose/compose.yaml) and [`.env.example`](../../deploy/compose/.env.example) in an empty folder, and save the second one as `.env`.
2. In `.env`, set `FACTORY_UI_HOSTNAME` to the name people will open, such as `factory.home.arpa`. To try it on this computer only, use `localhost` and also set `FACTORY_UI_BIND=127.0.0.1`.
3. Behind your own reverse proxy, also set `FACTORY_PROXY_ADDRESS`. See [Behind your reverse proxy](#behind-your-reverse-proxy).
4. Start it, and read the password it made:

```sh
docker compose up -d
docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password
```

5. Open `https://factory.home.arpa:8443`, or your proxy's address, and sign in as `admin`. Without a proxy, Factory signs its own certificate, so the browser warns you once. To end the warning, copy the certificate out with `docker compose cp ui:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt` and [trust it](compose-local-control-plane.md#trust-the-certificate).
6. Open the sandbox agent under **Users → Agents**. In **Model**, choose a model. If the check asks for a key, enter it and select **Save and test**. Invite people in **Users > People**.

Each agent runs in a container of its own, without your keys, your other projects or your network. To make those containers, Factory's worker holds the Docker socket, so whoever controls the worker controls this computer. Let in only people you trust. `prepare` and `worker` start as root with that socket, to own the folders and find its group, and then become `FACTORY_UID`.

## Run agents on this Linux computer

Use this instead of the container Worker. You need systemd user services, bubblewrap, access to Docker Compose and at least one supported agent on your PATH. There is no release yet: run `make build` in the checkout and put its `bin/factory` on your PATH. Keep the program there. Use matching server images. Read the [host sandbox limits and sign-in rules](rest-worker.md#host-sandbox) before switching.

1. Wait for jobs to finish, and approve or finish open tickets. The new Worker cannot open the old one's files, so a follow-up on an older ticket fails; start a new ticket instead. Notebook pages carry on as before. Copy [compose.host-worker.yaml](../../deploy/compose/compose.host-worker.yaml) beside `compose.yaml`. Set `COMPOSE_FILE=compose.yaml:compose.host-worker.yaml` in `.env` and run `docker compose up -d`. This stops the Worker and gateway and opens the Controller only at `127.0.0.1:18080`. Change the port with `FACTORY_WORKER_PORT` if needed.
2. From that folder, run `factory worker install` as the user who owns the projects and data. Follow any instruction about lingering so the service starts without a login. See [Worker commands](../guides/add-a-computer.md#this-linux-computer).
3. Set up the login on the Worker and activate the program under **Users → Agents**. Claude Code cannot see your own sign-in in the sandbox, and Codex never uses it, with or without the sandbox. Pi can use its own login. To use a token instead, see [Keys for the service](../guides/add-a-computer.md#keys-for-the-service).

A `compose.override.yaml` is not loaded once `COMPOSE_FILE` is set. To keep one, add it to the end: `COMPOSE_FILE=compose.yaml:compose.host-worker.yaml:compose.override.yaml`. Changes you made to the container Worker's `remote-worker.json` do not carry over; make them again in the new Worker's config.

Docker Engine before version 28 may let other computers on your network reach a port that is open only at `127.0.0.1`. The Worker port asks for a secret, but update Docker first.

Only one Worker may serve your projects and notebooks. To switch back, finish open tickets again, run `factory worker uninstall`, remove the `COMPOSE_FILE` line and run `docker compose up -d`.

## Behind your reverse proxy

Set `FACTORY_PROXY_ADDRESS` to the address your proxy connects from. Factory then serves plain HTTP on port 8443, and your proxy adds HTTPS.

| Your proxy | `FACTORY_PROXY_ADDRESS` | `FACTORY_UI_BIND` | Forward to |
| --- | --- | --- | --- |
| In a container on this computer | `10.213.0.33` | `172.17.0.1` | `http://172.17.0.1:8443` |
| On this computer, not in a container | `10.213.0.33` | `127.0.0.1` | `http://127.0.0.1:8443` |
| On another computer | That computer's address | Leave it out | Port 8443 of this computer |
| In a container that joins this stack's `web` network | `10.213.0.32/28` | `127.0.0.1` | `http://ui:8443` |

Without `FACTORY_UI_BIND`, everyone on your network can open port 8443 and send a password without encryption. A container cannot reach `127.0.0.1` of this computer. `172.17.0.1` is Docker's own address: this computer and its containers reach it, and your network normally does not. If yours differs, `ip address show docker0` shows it.

The proxy must keep the `Host` header. Caddy and Traefik do. For nginx, add `proxy_set_header Host $http_host;` and `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`. Nginx Proxy Manager sends both already. With Caddy on another computer, this is all:

```caddyfile
factory.example.com {
	reverse_proxy 192.168.1.10:8443
}
```

With a wrong `FACTORY_PROXY_ADDRESS` you can still sign in, but Factory sees every visitor as one, and a few wrong passwords from one person make everybody wait.

## Your files and secrets

The Controller removes private copies of work 7 days after the ticket closes. Reopening it resets the clock. Set `work_copy_days` in the server JSON or set `FACTORY_WORK_COPY_DAYS` in the Controller service environment and restart it. The environment takes precedence. Use an integer from 1 to 365. Ordinary downloads and project branches are not removed.

`data` holds everything Factory keeps, readable only by its user and root. `projects` is yours: put a Git repository in it and you can pick it for a request. Set `FACTORY_DATA_DIR` and `FACTORY_PROJECTS_DIR` to keep them elsewhere. Portainer needs full paths there. Both belong to user 1000 unless you set `FACTORY_UID` and `FACTORY_GID`. With 0, all of Factory except the agents runs as root, as it does when root runs `make up`, so choose a normal user.

Factory makes every secret on the first start and never replaces one. To bring your own, write each in a file with one line and set its path before the first start:

| Setting | Secret |
| --- | --- |
| `FACTORY_ADMIN_PASSWORD_FILE` | The first account's password, 16 characters or more |
| `FACTORY_DATABASE_PASSWORD_FILE` | The database password |
| `FACTORY_MODEL_KEY_SECRET_FILE` | The secret that unlocks saved AI keys. Make it with `openssl rand -hex 32` |

Later, change the admin password in Factory. The file is not read again once the account exists.

## Update

[Back up](#back-up) first. With `dev` or `nightly`, the commands below fetch the newest build. With a dated tag, set the new `FACTORY_VERSION` in `.env` before you run them:

```sh
docker compose pull
docker compose up -d
```

A running job stops when its worker restarts, so wait for it first. To go back, put the old version and the backup back together.

## Back up

Stop Factory and copy the folder. Some files belong to the database's own user, so the copy needs `sudo`:

```sh
docker compose stop
sudo tar -czpf ~/factory-backup.tar.gz .env compose.yaml data projects
docker compose up -d
```

If you [run agents on this computer](#run-agents-on-this-linux-computer), its Worker writes to the same folders, and keeps the files of open tickets in your home folder. Stop it too, and copy these as well:

```sh
systemctl --user stop factory-host-worker.service
docker compose stop
sudo tar -czpf ~/factory-backup.tar.gz .env compose.yaml compose.host-worker.yaml data projects
(umask 077; tar -czpf ~/factory-worker-backup.tar.gz -C ~ .local/state/factory .config/factory)
docker compose up -d
systemctl --user start factory-host-worker.service
```

To restore on another computer, unpack the first file and start Factory, unpack the second in your home folder, and run `factory worker install`. If you gave the service a token, add it to the service again; see [Keys for the service](../guides/add-a-computer.md#keys-for-the-service).

A backup holds every password and key and is not encrypted, so keep it private. To restore, unpack it with `sudo tar -xzpf` in an empty folder and run `docker compose up -d`. `factory server backup` is for the other kind of install and does not see this one.

## If it does not start

`docker compose logs prepare` says what is wrong and what to do.

| What you see | What to do |
| --- | --- |
| `Pool overlaps with other one on this address space` | Another network, or a second Factory, uses 10.213.0. Set `FACTORY_NETWORK` in `.env` |
| `Put that file back from your backup` | A secret that cannot be made again is gone. Nothing was changed |
| Jobs fail after `docker system prune -a` | Run `docker compose up -d` to get the agents' image back |
| "This address is not secure" | You opened Factory at an `http://` address. Open your proxy's `https://` address |
| "The proxy in front of Factory changes its address" | The proxy does not keep the `Host` header |
| `421` or "Open Factory at its own address" | The name differs from `FACTORY_UI_HOSTNAME`, or the proxy changes the `Host` header |

This was tested with Docker Engine 29 and Compose 5.8 on Linux. Docker Desktop, rootless Docker, Podman and SELinux were not.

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

To change a coding agent's version in `agent-worker` and `sandbox-agent`, edit its exact version in `agent-tools/package.json`, refresh `agent-tools/package-lock.json` with `npm install --package-lock-only --prefix agent-tools`, and rebuild both images.
