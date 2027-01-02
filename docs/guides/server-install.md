# Install a Factory server

`factory install` sets up and manages a Docker server. [Start with Factory](start.md) lists the other ways.

You need a dedicated Linux machine with Docker Engine, the Compose plugin and a user who may run Docker. Agents run in containers of their own, but **whoever controls the Worker controls the host** through its Docker socket. Use only repositories and people you trust.

## Install

1. No release yet. Build on `main` with Go, Node.js 24 and [pnpm](../../CONTRIBUTING.md#packages-of-the-web-app) and use [`dev` images](../reference/images.md):

```sh
make build &&
export PATH="$PWD/bin:$PATH" FACTORY_IMAGE_TAG=dev &&
factory install
```

2. Open the printed address, normally `https://localhost:8443/ui`. The browser warns about the local certificate.
3. Sign in as `admin` with the password in the printed file, then move the password somewhere safe.
4. Under **Users → Agents**, open the agent, choose a model and add its API key.

| Option | Values | Default |
| --- | --- | --- |
| `--harness` | Coding agent, such as `claude` or `codex` | `claude` |
| `--sandbox` | `on`; `off` runs agents in the Worker, where they can read every project | `on` |
| `--share` | DNS name, or `off` for this computer only | `off` |
| `--public` | Public HTTPS certificate; needs `--share` with a domain | off |

| Variable | Use | Default |
| --- | --- | --- |
| `FACTORY_HOME` | Installation folder | `${XDG_DATA_HOME:-$HOME/.local/share}/factory-server` |
| `FACTORY_PROJECT` | Compose project name | `factory-server` |
| `FACTORY_UI_PORT` | Port, fixed at the first install | first free port from 8443 |
| `FACTORY_REGISTRY` | Image prefix, fixed at the first install | `ghcr.io/leehosanganson` |
| `FACTORY_IMAGE_TAG` | Image tag; required without a release binary | the binary's version |

A second installation needs its own empty `FACTORY_HOME`, which every later command also needs, `FACTORY_PROJECT` and port. Do not share the folder or project with the desktop launcher or a checkout.

## Share

On a private network:

1. Point a private DNS name at the server and restrict the port to your trusted network; sharing listens on all interfaces.
2. Run `factory install --share factory.home.arpa`.
3. Have people check and [trust the root certificate](share-factory.md#trust-the-certificate), then invite them under **Users → People**.

On the internet, with Compose 2.24.4 or later:

1. Point a public domain at the server and open TCP ports 80 and 443.
2. Run `factory install --share factory.example.com --public`. It waits up to two minutes for a certificate. See [what public mode protects](share-factory.md#what-public-mode-protects).

`factory install --share off` returns to this computer only. To move a public server to a private network, turn sharing off first, then share without `--public`.

If a change fails halfway, the earlier settings can still run. Finish with `factory install`, or close the server with `factory server stop`.

## Upgrade

1. [Back up](#back-up-and-restore), then get the new binary. For local builds, build and set a new `FACTORY_IMAGE_TAG`. Keep old images for rollback.
2. Run `factory server upgrade`.

It waits up to 10 minutes for running jobs, pauses the server, saves a backup under `upgrades` in the installation folder and checks the new Controller and Worker. A failed check restores the old version and data; after the server opens, nothing goes back automatically.

Factory keeps the newest two upgrade backups and the one rollback needs. They hold secrets. After an interruption, run the command it prints.

`factory install` with a different binary version only starts the saved version. Change settings and restore backups with the installed version.

Run `factory server rollback` to preview losses. Only if acceptable, run `factory server rollback --yes`.

**Rollback removes every change since the upgrade from the live server.** The newer files and database are set aside. Outside actions, such as an opened pull request, stay.

## Back up and restore

```sh
factory server backup --destination /mnt/disk/factory --wait 1h
```

The defaults are `~/factory-backups` and a 10 minute wait for running jobs. **The file is not encrypted and holds passwords, AI keys and the secret that unlocks them.** Keep it private and copy it off this computer. See [what is saved](compose-backup-restore.md#what-is-saved).

Daily with cron, which needs your shell's Docker access and `FACTORY_*` settings:

```cron
0 3 * * * /usr/local/bin/factory server backup >> "$HOME/factory-backup.log" 2>&1
```

To restore on a new computer, get Docker and the binary in the same version or newer. Use only your own backups:

```sh
chmod 600 FILE &&
factory server restore FILE &&
factory install
```

Then sign in with your earlier account, and sign in to the coding agent again: its login is never saved. A new server is not shared. An existing one keeps its own sharing, agent, port and sandbox settings.

`factory server restore --replace FILE` replaces existing data and sets the old files and database aside. After an interruption, run `factory server restore --recover` first. Backups of a checkout do not work here.

## Manage

| Command | Action |
| --- | --- |
| `factory server status` | Check |
| `factory server logs` | Read logs |
| `factory server stop` | Stop |
| `factory install` | Restart with saved choices |
| `factory server uninstall` | Remove containers and networks, keep data |

The installation folder holds settings, projects and `launcher.log`; PostgreSQL and the certificate authority are in Docker volumes. `uninstall` prints the commands that erase them.
