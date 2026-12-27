# Install a Factory server

You already run containers? Use one of these. Each is a few steps and has its own guide for updates and backups:

- **Docker Compose:** put two files in a folder, set your host name, run `docker compose up -d`. See [Run Factory with Docker Compose](docker-compose.md).
- **Kubernetes:** copy one folder, fill in a few values, run `kubectl apply -k .`. See [Run Factory on Kubernetes](kubernetes.md).

The rest of this page is for `factory install`, which manages a Docker server for you, with commands to share, upgrade, roll back, back up and restore. Use a dedicated Linux server or virtual machine with Docker Engine, the Compose plugin and a user who can run Docker. Use only repositories and people you trust. Each job's agent runs in its own container by default, but the Worker has the Docker socket. Anyone who controls the Worker can control the host.

## Install with the factory binary

With the binary on the server, run `factory install`. No checkout or Make is needed at runtime. **There is no release to download yet.** For now, build the binary with Go and Node.js 24 in a checkout of `main`, and let it download the `dev` images, which follow `main`:

```sh
make build
export PATH="$PWD/bin:$PATH" FACTORY_IMAGE_TAG=dev
factory install
```

`dev` images that are already on the computer are used as they are, also ones you [built yourself](docker-compose.md#build-the-images). Docker may also need to download PostgreSQL. Factory uses `FACTORY_REGISTRY` (default `ghcr.io/leehosanganson`) and the same [image tag rules as the desktop launcher](desktop-launcher.md). The sandbox helper is for tests only.

Open the printed address (normally `https://localhost:8443/ui`) on the server. Expect a local certificate warning. Read the private password file at the printed path and sign in as `admin`. You can delete that file after you have saved the password somewhere safe. In **Users → Agents**, open the agent and select **Model**. Choose a model, then add the API key if requested. Claude Code is the default; use `factory install --harness codex` to switch. `factory install --sandbox off` runs agents directly in the Worker without a sandbox. Use `--sandbox on` to switch back.

## Share

Point a private DNS name at the server, restrict the port to your trusted network, then run `factory install --share factory.home.arpa`. This listens on all interfaces by default. Send people the exported root certificate over a trusted channel, check its fingerprint and [trust the certificate](compose-local-control-plane.md#trust-the-certificate). Invite people in **Users > People**.

For public HTTPS, use Compose 2.24.4 or later, point a public domain at this server and open TCP ports 80 and 443. Run `factory install --share factory.example.com --public` with your domain. Factory waits up to two minutes for a trusted certificate. A public server stays public when renamed. `factory install --share off` returns it to this computer only. To go from public to your own network, turn sharing off first, then share again without `--public`.

If a change fails halfway, the earlier settings may still be running. `factory server status` says so. Run `factory install` again to finish, or `factory server stop` to close the server.

## Limiting who can open a project

Everyone with an account can open every project until the admin limits one. Under **Settings › Code**, each project and notebook shows who can open it: a group mark for everyone, or a lock and the faces of the people let in. Select it, tick people and select **Save**. Tick **Everyone** to open the project again. The admin can always open everything, so that tick cannot be removed.

People who are not on a limited project do not see its name, tickets, runs, files, notebook pages, goals, schedules, notices or live changes, in the browser or through the API. For them it looks as if the project does not exist. The people let in see a small lock beside its name. A change reaches signed-in people within a few seconds, without a reload. There is no history of who read what.

After the first limit, the projects Factory knows stay open, and each project added later starts with only the admin let in, and so does one that was removed from Factory and added again. A folder that only a stopped Worker can see may be unknown after a server restart: it then starts closed and appears in the list once that Worker is back, so start every Worker before you set the first limit. A folder project has no remove button: deleting its folder keeps who can open it, so a folder you make by hand with the same name opens for the same people. A folder made in Factory starts with only the admin let in.

You can limit a project only when all of this holds. Otherwise the setting says what is missing. Opening a project again and removing someone always work.

- The server keeps its data in PostgreSQL, as this install does. A server that runs agents itself, such as one on SQLite, cannot limit projects.
- At least one Worker is connected, and every connected Worker uses the sandbox. A Worker that stopped still counts for ten minutes. `factory worker` processes that take jobs straight from PostgreSQL are not counted or checked. They never get a limited project's runs, but without the sandbox their agents can read every folder they can reach, so do not give them a limited project's folder.
- For the first limit, the Worker has told Factory which folders are in the projects folder, so the folders you already have stay open.

Whether an agent can reach another project depends on where agents run:

| Where agents run | Can an agent reach other projects? |
|---|---|
| Docker sandbox (the default here and for a new `make up` stack) | No. The agent gets a copy of its own project's files, its task and what earlier runs of the same ticket left. Its only network is the one to the AI service. |
| Directly in the Worker, such as `--sandbox off`, a native Worker or the NixOS example without a sandbox | Yes. It can read every project on that Worker, including `.env` files. |
| Directly on a Linux machine with the [host sandbox](rest-worker.md#host-sandbox) | Not through files. It can still use the whole network, so Factory does not count this Worker as using the sandbox, and no project can be limited while it is connected. |
| Kubernetes | Yes. It can also read the agent logins, the AI key and the Worker's secret. |

Factory gives the runs of a limited project only to Workers that say they use the sandbox. It believes the Worker and cannot check, so run Workers only on machines you trust.

A limit does not keep a project private from:

- the admin, or anyone who can read the server's disk, database or backups
- the AI service, which receives the text and files an agent works with
- people with access to the repository on GitHub, which Factory does not control
- anyone who already read, copied or downloaded something while they could open it

People outside may still notice that some project on the server is limited, but not which one or what it holds.

## Projects with several folders

A project can hold several folders: notebooks and code projects. [Notebooks](notebooks.md#projects-with-several-folders) describes the screen. The dashboard uses an API it serves to signed-in people. API tokens get `404`.

- `GET /ui/api/v1/project-groups` lists the projects you see. `POST` makes one, from a `name` and, if you like, a `picture` and its first `folder`.
- `PUT /ui/api/v1/project-groups/{id}` changes the name, the picture or the main folder. `DELETE` removes the project and keeps its folders.
- `PUT /ui/api/v1/project-folders/{alias}` moves a folder into a project or out of one.
- [`/canvas`](rest-server-operations.md#places-on-a-projects-canvas) under either address holds where the cards on the project's canvas stand.

People who can open the main folder see the project, and in it only the folders they can open. A project without a main folder is seen by its maker and the admin. Anyone who sees a project can change its name and picture, and can move folders they can open. Only the maker and the admin choose the main folder, take it out or delete the project. The folder you make a project with is its main folder; a folder you add later is not, until you choose it. The main folder cannot leave while the person who moves it sees others in the project. After it leaves, only the maker and the admin see the project. Send the `revision` you read when you change a project. The server raises it with each new name, picture or main folder, and refuses a change that was made from an older one. If you move a folder that is in a project you cannot see, it leaves that project, and nothing tells you so. A server without a database keeps no projects. The [API description](../openapi/rest-api-v1.json) has the details.

## Upgrade

Use the new binary and run `factory server upgrade`. For local builds, build the images with a new tag and set `FACTORY_IMAGE_TAG` to it. Keep the old images and tags for rollback. A plain `factory install` starts the saved version. Use that version of the binary to change settings or restore a backup.

Factory checks the images, waits up to 10 minutes for jobs and pauses the server to save a private backup under `upgrades` in the server folder. It prints the path. Keep these files private. Factory keeps the newest two upgrade backups and always protects the one needed for rollback. It does not remove your own backups.

Factory checks the new Controller and Worker before opening the server. If a check fails, Factory puts the old version and data back. A stopped server stays stopped. Once the server can accept changes, Factory never goes back automatically. If interrupted, run the recovery command it prints.

Run `factory server rollback` to see the time of the last upgrade. **Going back removes all changes since then from the live server.** Run `factory server rollback --yes` to confirm. Factory sets the newer files and database aside and prints their names. Coding agents stay signed in, but people may need to sign in to Factory again. Going back cannot undo outside actions such as opening a pull request.

## Back up and restore

Run `factory server backup`. It waits up to 10 minutes for jobs, pauses a running server briefly and leaves a stopped one stopped. Use `--wait 1h` to wait longer or `--destination DIR` to change the default folder, `~/factory-backups`. Keep the file private and copy it off this computer. It contains passwords, saved AI keys and the secret that unlocks them. It is not encrypted.

For a daily backup at 03:00, put this in your crontab. Use the full path to your binary. Give cron the same Docker access and installation environment as your shell.

```cron
0 3 * * * /usr/local/bin/factory server backup >> "$HOME/factory-backup.log" 2>&1
```

On a new computer, get Docker, Factory and the images (same version or newer). You do not need to install the server first. Use only a backup you trust:

```sh
chmod 600 FILE
factory server restore FILE
factory install
```

Use your existing login. A new server starts on this computer only and uses the same coding agents as before. Use [Share](#share) to share again. An existing server keeps its own access settings and coding agents. To replace its data, use `factory server restore --replace FILE`. The command prints where it kept the old files and database. If interrupted, run `factory server restore --recover` before starting again.

The backup saves accounts, AI keys, pages, folder projects and [other server data](compose-backup-restore.md#what-is-saved), not Docker images or your coding agent's login. Sign in to the agent again. The target chooses the port, sharing, images, project and sandbox settings. Use this command only for installed servers, not checkout backups.

## Manage the server

```sh
factory server status
factory server upgrade
factory server rollback   # show what going back would remove
factory server logs
factory server stop
factory install           # start again, keeping the saved choices
factory server uninstall # remove containers and networks, keep data
```

The private folder is `${XDG_DATA_HOME:-$HOME/.local/share}/factory-server`. It holds the settings, `launcher.log`, projects and `runtime/setup/admin-password`. PostgreSQL and the certificate authority use Docker volumes. Uninstall prints the exact commands to erase this data yourself. Factory does not erase it.

For a separate installation, set `FACTORY_HOME` to an empty folder, `FACTORY_PROJECT` to an unused Docker project name and `FACTORY_UI_PORT` to a free port before the first install. Use the same folder for every command. Do not point the desktop launcher or a checkout at this folder or project.
