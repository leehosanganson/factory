# Run Factory locally with Docker Compose

Factory runs as four containers: `controller` (API, accounts, scheduling, PostgreSQL state), `worker` (runs a coding agent, Claude Code, Pi, Codex, OpenCode, or Gemini CLI, against a Git checkout), `ui` (HTTPS browser interface), and `postgres`. See the [service layout](../reference/three-service-compose.md) for how they fit together.

In the browser, Factory's helper is the name for the `worker` container, the program that carries out requests. The commands and configuration in this guide keep the name Worker.

## Requirements

- Docker with the Compose plugin (`docker compose`), and `make`.
- A coding agent login. By default the Worker runs Claude Code in the [sandbox](#run-agents-in-a-sandbox), which uses the Anthropic API key you paste into **Users → Agents**, not your Claude Code login. With `make up SANDBOX=off`, the Worker mounts your Claude Code login, `~/.claude/.credentials.json` (set `CLAUDE_CREDENTIALS=<file>` to use another file). Only that one file is mounted, read-write so a token refresh reaches your copy; nothing else from `~/.claude` enters the container. An `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN` set on the Worker also works.
- Or Pi: `make up HARNESS=pi PI_DIR=~/.pi/agent` copies only `auth.json` and `models.json` from that directory into the Worker's private state.
- For the default sandbox, Docker on Linux with its socket at `/var/run/docker.sock`. Only Docker Engine on Linux was tested. On Docker Desktop, or if the sandbox does not start, run `make up SANDBOX=off`.
- Or OpenCode: `make up HARNESS=opencode` runs OpenCode. Paste an Anthropic or OpenAI API key into the agent's **Model** under **Users → Agents**; the Controller gives the key only to the Worker, for the provider it is for.
- Or Gemini CLI: `make up HARNESS=gemini` runs the Gemini CLI. Paste a Google AI Studio API key into the agent's **Model** under **Users → Agents**; the Controller gives the key only to the Worker.
- Or Codex: `make up HARNESS=codex` runs the OpenAI Codex CLI. There is no login file to mount; paste an OpenAI API key into the agent's **Model** under **Users → Agents**, and the Controller gives it only to the Worker. Each Thread's Codex home stays under the Worker's state directory, which is persistent, not `/tmp`.
- Gemini CLI, Codex and OpenCode were tested only against a fake model, not against the live services.
- The first build needs network access for Go modules, npm packages, and the Claude Code, Pi, Codex, OpenCode, and Gemini CLIs.

## Start

```sh
make up
```

A new stack, one without `.env`, runs each job's agent in a Docker sandbox; see [Run agents in a sandbox](#run-agents-in-a-sandbox). A stack whose `.env` was made before that default, without `FACTORY_SANDBOX`, keeps running agents inside the Worker, and `make up` says so once.

Every `make up` applies `HARNESS` (default `claude`), so a runtime created for Pi switches to Claude Code on a plain `make up`; pass `HARNESS=pi` each time to stay on Pi. The switch keeps every other Worker setting, and the Claude Code login is mounted only while the harness is Claude Code, the sandbox is off and the login file exists. If you renamed or added harness profiles in `remote-worker.json`, `make up` refuses to switch and asks you to edit it by hand.

The first run creates everything Factory needs and never overwrites it afterwards:

- `.env` holds the generated PostgreSQL password, the runtime directory, and your user and group IDs so containers can read your private files.
- `.local/factory-runtime/` holds the Controller and Worker configuration, random API, Worker, and API-key-encryption secrets, the Worker's Git checkout, and the coding agents' private state.

Both are gitignored and private (`0600` files, `0700` directories). `factory compose init` does the generation and can be run on its own.

When the stack is healthy, `make up` prints the address (default `https://localhost:8443/ui`). Open it and accept the local development certificate. Compose sets `FACTORY_SIGN_IN=off`, so on Linux a browser on this computer opens Factory without an account or password, and the header says "Sign-in is off on this computer". Other people and programs on this computer can open it too, so on a shared computer set `FACTORY_SIGN_IN=required`. The Controller ignores this setting, and asks for an account, when the UI is published beyond loopback (`FACTORY_UI_BIND`), when a shared name is set (`FACTORY_UI_HOSTNAME`), or when it runs on Docker Desktop, because there containers can reach this computer's loopback ports. Set `FACTORY_SIGN_IN=required` in `.env` to always ask for a password. When sign-in is required, create your account; the first visitor on this computer becomes the owner, so open it straight away. Use a password of at least 16 characters. To create the account without the browser, save the password in `.local/factory-runtime/setup/admin-password`, set `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password` in `.env`, and run `make up`; this is required when `FACTORY_UI_BIND` is not a loopback address. For a quick local start you can set `FACTORY_ADMIN_PASSWORD` in `.env` instead of the file; it has the same 16 to 1024 character rule, but the password then sits in plain text in `.env` and in the container's environment, so use the password file for anything shared. Setting both `FACTORY_ADMIN_PASSWORD` and `FACTORY_ADMIN_PASSWORD_FILE` is an error. Later starts leave an existing account unchanged. This password is only the first one: when you change it under **Account > Password**, Factory does not update the file or `.env`, and later starts keep the changed password.

## First task

1. If the program can use its own login and defaults, activate it on the Board. If the check finds no login that works, **Use an API key** appears beside the message and opens the form described here. For the default sandbox, open the agent under **Users → Agents**, select **Model** and choose a model under its service. Factory saves your choice, the Worker tests it with one short request, and Factory starts using it for new work only if the test passes. After a failed test, the agent keeps the last model that worked; if it never had one, new work stays blocked. With Claude Code, the page also has an **API key** box: paste an Anthropic API key there if the Worker has no Claude login. The Controller stores the key encrypted in `setup/model-keys.json`, with a secret from `controller/model-key-secret` that `factory compose init` creates. The page never shows a saved key again; you can replace or remove it. The Controller sends the key to the Worker only with its model settings and its tasks, over the Compose network, where it replaces the Worker's own Claude login. Older setups get the secret and the setting the next time `make up` runs.
2. Create a ticket for the `local` repository, for example "Add a Hello section to README.md", and send it.
3. Follow its progress on the board. When it finishes, open it to read the reply and recorded changes. You can send a follow-up in the same Thread.

Factory's helper changes the repository in `.local/factory-runtime/checkout`. That starts as an empty Git repository with one commit. To work on your own project, stop the stack and replace the checkout with a clone, keeping its path. Each task runs in a private copy and is limited to five minutes.

Settings can also add a public `https` repository link without a GitHub connection, when the stack offers it. Factory copies the repository and returns finished work as a download, without pushing. See [Embedded REST operator dashboard](rest-web-ui.md#public-git-link-projects-controller-api).

## Everyday commands

| Command | What it does |
| --- | --- |
| `make up` | Build and start, or restart after changes. Safe to repeat. |
| `make watch` | Rebuild Controller/Worker on Go changes and hot-reload the UI. |
| `make logs` | Follow all service logs. |
| `make down` | Stop the stack and keep all data. |
| `make backup` | Save everything in one private file. See [Back up and restore](../guides/compose-backup-restore.md). |
| `make restore BACKUP=<file>` | Put a backup back, here or on a new computer. |

Set `FACTORY_UI_PORT` to use another port and `COMPOSE_PROJECT_NAME` to run a second, isolated stack. `docker compose down --volumes` deletes the database. For a completely fresh installation, run `docker compose down --volumes` and then delete `.env` and `.local/factory-runtime`; the database volume keeps the old password, so delete all three together. They hold your account and credentials.

## Share Factory with others

On a network you trust, run this in the project folder:

```sh
make up SHARE=factory.home.arpa
```

Use a name that points to this computer from each member's computer, such as a home router's DNS name or a Tailscale MagicDNS name (`factory.<tailnet>.ts.net`). Factory does not run DNS. Add the name to the router or each member's hosts file yourself. Use lowercase letters, digits, hyphens and dots, at most 253 characters. Do not use `localhost`, an IP address, a scheme, a port, a path or a wildcard.

Factory saves the name and listens on every interface (`0.0.0.0`) unless `.env` already specifies a non-loopback address, such as a LAN or Tailscale address. Later `make up` runs keep these settings. Admin settings given only in the shell are not saved, so put them in `.env` yourself. Unset conflicting shell variables first: they override `.env`. Run `make up SHARE=off` to return to this computer only without deleting accounts or data.

Sign in at the printed address, normally `https://factory.home.arpa:8443/ui`. If you have no account and haven't set admin credentials, Factory sets up `admin` with a random password in `.local/factory-runtime/setup/admin-password`. Keep this file private. Factory prints the path, not the password. Existing accounts and admin settings are not replaced. Keep sign-in required: `FACTORY_SIGN_IN=off` is ignored for a shared name even on loopback.

At the **shared address**, open **Users > People** and send each member a private invite link. Links use the address where you create them. Each works once for up to 14 days. To let members send invites too, turn on **Members can invite people** there. The member chooses a username and password and is signed in. You can instead set a starting password that they replace on first sign-in.

**Manual alternative:** In `.env`, set `FACTORY_UI_HOSTNAME` and configure the owner with `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE` as described under [Start](#start). Alternatively, create the owner in the browser first: that works only at `localhost` while the UI is bound to this computer. Then set `FACTORY_UI_BIND` to the LAN address or `0.0.0.0` and run `make up`. The Controller rejects invalid names and logs why. Leave the name unset for `localhost` only.

### Trust the certificate

Caddy signs certificates with its local certificate authority (CA). The sharing command copies its public root certificate to `.local/factory-runtime/factory-root-ca.crt`. If the copy fails, Factory still starts. To copy it manually, run this in the project folder:

```sh
docker compose cp ui:/data/caddy/pki/authorities/local/root.crt .local/factory-runtime/factory-root-ca.crt
```

From the desktop launcher or another folder, find the UI container with `docker ps` and run `docker cp <ui-container>:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt`. Send the file to members through a channel you trust, so nobody can swap it for another CA. Only `root.crt` is needed; never copy the CA's private key, `root.key`, which sits beside it in the volume. The root certificate changes only if the `task-board-tls` volume is deleted, and then each member must trust the new file. Trust the certificate once on each computer, running the command in the folder that holds the file:

- macOS: run `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain factory-root-ca.crt`, or open the file in Keychain Access, add it to the System keychain, and set it to **Always Trust**.
- Windows: run `Import-Certificate -FilePath factory-root-ca.crt -CertStoreLocation Cert:\LocalMachine\Root` in an administrator PowerShell, or double-click the file and install it into **Trusted Root Certification Authorities**.
- Linux (Debian or Ubuntu): run `sudo cp factory-root-ca.crt /usr/local/share/ca-certificates/factory-root-ca.crt && sudo update-ca-certificates`. On Fedora or RHEL, copy it to `/etc/pki/ca-trust/source/anchors/` and run `sudo update-ca-trust`.
- Firefox keeps its own list: import the file under **Settings > Privacy & Security > Certificates > View Certificates > Authorities**, and tick **Trust this CA to identify websites**.

Check the address. Members open `https://<name>:<port>/ui` and should see the sign-in page with no certificate warning.

The desktop launcher reads `FACTORY_UI_BIND` and `FACTORY_UI_HOSTNAME` from the environment it starts from and passes them to its embedded copy of `docker-compose.yaml`. This path has not been run end to end on a desktop, so check it with `https://<name>:<port>/ui` before you rely on it.

Cautions:

- Local mode stays private by default: the UI listens on loopback only, and the steps above share it with a local CA on a network you trust. Do not open the local-mode UI port to the internet. To serve strangers' networks, such as phones on mobile data, use [public mode](#put-factory-on-the-internet) instead, which adds a trusted certificate and the protections listed there.
- Allow the UI port only from your members' network or Tailscale, with a firewall or the router, and not from the whole internet.
- A member with an account can start work that runs in the Worker on this computer, with the projects folder mounted, so add only people you trust.
- On Docker Desktop, containers can reach this computer's loopback ports, so sign-in must stay required there as well.

## Put Factory on the internet

On a public server with DNS and ports 80 and 443 ready, run:

```sh
FACTORY_PUBLIC=1 make up SHARE=factory.example.com
```

Public mode runs Factory as an internet service at your own domain, such as `https://factory.example.com`, so members and phones open it with a trusted certificate and no certificate steps. Caddy gets the certificate from Let's Encrypt automatically and renews it, serves Factory on port 443, and redirects `http://` on port 80 to `https://`. Run it on a server with a public address and Docker Compose 2.24.4 or later; in public mode `make up` checks the version and stops on an older one. Local mode, the default, is unchanged.

Point your domain's DNS at this server and open ports 80 and 443. Add an `A` record (or `AAAA` for IPv6) for the name, such as `factory.example.com`, with the server's public address, and allow ports 80 and 443 in the server's firewall. Let's Encrypt checks the name over these ports before it issues the certificate.

Factory saves public mode and the sharing settings in `.env`. Later `make up` runs stay public. Running `make up SHARE=<name>` again also stays public; add `FACTORY_PUBLIC=0` to share privately instead. Owner setup works as for [private sharing](#share-factory-with-others), but public mode always requires admin settings with a password file, even if an account already exists. If you created the account in the browser, supply both settings below first. They do not reset your password.

With `FACTORY_PUBLIC=1`, `make up` adds `docker-compose.public.yaml`, which publishes ports 80 and 443 and starts Caddy with `scripts/web-service.public.Caddyfile`. The first start can take a minute while Let's Encrypt checks the name. Public mode ignores `FACTORY_UI_PORT` and exports no local certificate. Optionally set `FACTORY_ACME_EMAIL` for certificate notices.

**Manual alternative:** In an existing `.env` set `FACTORY_UI_HOSTNAME=factory.example.com`, `FACTORY_UI_BIND=0.0.0.0` and `FACTORY_PUBLIC=1`. Save a private password of 16 to 1024 characters in `.local/factory-runtime/setup/admin-password`, set `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password`, then run `make up`. A non-empty shell value for `FACTORY_PUBLIC` wins over `.env`; an empty value falls back to the file. Only empty, `0` or `1` are accepted, without quotes or trailing spaces. `FACTORY_PUBLIC=0 make up` uses private mode for one run, not necessarily loopback. Public mode warns if the bind address is still loopback.

Open it on your phone and sign in. To add members, create an invite link in **Users > People** and send it to them privately; they open it, choose their own name, username and password, and are signed in at `https://<name>/ui`. Anyone, the admin included, can then turn on [two-step sign-in](rest-web-ui.md#two-step-sign-in) under **Account**.

Optionally, let people sign in with Google or GitHub. Register Factory with Google, GitHub or both, with the callback address `https://<name>/ui/sign-in/google/callback` or `https://<name>/ui/sign-in/github/callback`. Save each client secret on one line in a file in `.local/factory-runtime/controller/`, such as `google-client-secret`, readable only by the user Factory runs as (`FACTORY_UID`, mode `0600`), and add `web_ui.sign_in_providers` to `.local/factory-runtime/controller/server.json` with each client ID and the secret file's path inside the container, such as `/etc/factory/google-client-secret`. Restart the Controller with `docker compose restart controller`, since `make up` does not restart it for a configuration change; it refuses to start with a missing or invalid setting or secret file, and the log says which setting. The sign-in and invite pages then offer **Google** or **GitHub**, and each person links their account under **Account**; nobody can join this way without an invite. See [Sign in with Google or GitHub](rest-web-ui.md#sign-in-with-google-or-github) for the details.

Public mode adds these protections:

- The Controller refuses to start without a valid `FACTORY_UI_HOSTNAME`. An empty name, `localhost` and IP addresses are refused, and the log says why.
- The Controller refuses to start without an admin account from the environment, with "Factory will not start publicly without an admin account. Set FACTORY_ADMIN_USERNAME and FACTORY_ADMIN_PASSWORD_FILE.", so a stranger can never reach a first-run setup page. `FACTORY_ADMIN_PASSWORD` is refused in public mode, because a password file is required when the server is public.
- Sign-in is always required. `FACTORY_SIGN_IN=off` is ignored, as for any shared name.
- Responses carry `Strict-Transport-Security: max-age=31536000`, so browsers use only `https://` for the name for a year.
- Only the web proxy publishes ports. The Controller and the database stay on Compose's internal networks, and the local status preview at `/ui/preview` answers only on the Controller's own loopback address, so the public name gets `404`.

Not yet protected:

- Password sign-in is limited per client address and per username, and a browser that has signed in before can still sign in while its username is locked; see [sign-in limits](rest-web-ui.md) for the details and the cases these limits do not cover. Some proxy setups make every client share one count, and the global limit of 30 checks a minute is shared by everyone; add rate limits in front of Factory if that matters to you.
- The Worker runs agents with the projects folder mounted, so anyone with an account can read or change every project in it until you [limit who can open a project](../guides/server-install.md#limiting-who-can-open-a-project). Give accounts only to people you trust.
- The desktop launcher does not offer public mode.

To stop sharing, unset any conflicting shell variables and run `make up SHARE=off`. This removes `FACTORY_PUBLIC`, `FACTORY_UI_HOSTNAME` and `FACTORY_UI_BIND` from `.env` but keeps accounts and data.

## Run agents in a sandbox

Sandbox mode runs each job's coding agent in its own locked-down Docker container instead of inside the Worker. The container sees only a copy of the job's files, has a read-only root filesystem and no network except a private one to the model gateway, and is removed when the job ends; the Worker applies the agent's changes afterwards. The gateway holds the API keys, so the agent never sees them. It is on by default for a new stack. See [Docker sandbox execution](../roadmap/docker-sandbox-execution.md) for the design.

```sh
make up             # a new stack: sandbox on
make up SANDBOX=on  # turn it on for an existing stack
make up SANDBOX=off # run agents inside the Worker
```

It needs Docker Engine on Linux, with either the classic or the containerd image store. Only Docker on Linux was tested; Docker Desktop is not, and the sandbox stays the default there too, so use `make up SANDBOX=off` if it does not work. Before setup, `make up` checks that Docker answers, runs Linux containers and has its socket at `/var/run/docker.sock`; otherwise it stops and says to fix Docker or run `make up SANDBOX=off`. It never falls back to running agents inside the Worker by itself. If the stack does not become healthy, it points to `make logs`.

In sandbox mode, `make up` builds the sandbox image `factory-sandbox-agent:local`, adds `docker-compose.sandbox.yaml`, and runs `factory compose init --sandbox-image` with the image's ID (`sha256:…`) and the group that owns the Docker socket. Init writes `FACTORY_SANDBOX=1` in `.env`, so later `make up`, `make down` and `make logs` stay in sandbox mode until you run `make up SANDBOX=off`, which writes `FACTORY_SANDBOX=0` and keeps the stack native until `make up SANDBOX=on`. It also adds a `sandbox` block to `worker/remote-worker.json`, renames the Worker from `local-worker` to `local-worker-<random>`, so each stack sweeps only its own sandboxes, writes the gateway's `gateway/gateway.json` and a random admin secret `shared/gateway-admin-secret`, and chooses a gateway container name and a small private network (`FACTORY_GATEWAY_CONTAINER`, `FACTORY_SANDBOX_SUBNET` in `.env`, with a fixed address for the gateway and the Worker), so two stacks on one Docker host do not collide. Change `FACTORY_SANDBOX_SUBNET` in `.env` if it overlaps one of your networks, then run `make up` again. Init refuses to replace a `sandbox` block you wrote yourself. Run `make up SANDBOX=on` while no job is running, because it restarts the Worker under its new ID. Init lists `local-worker` as a former ID, so follow-up messages on earlier tickets still work. When the image changes, `make up` recreates the Worker so it uses the new one. Rebuilding the same sources keeps the image.

The Worker runs only the image it was given, by its ID. An image ID is a hash of the image's content, so for an image built on this computer it pins the image as firmly as a registry digest, and it works with both image stores; a local build has no registry digest in the classic store. `make up` also tags the image `factory-sandbox-agent:pin-<first 12 characters of the ID>`, so rebuilding `factory-sandbox-agent:local` from changed sources, such as with `make test-sandbox-docker`, `make sandbox-agent-image` or another checkout's `make up`, leaves the running stack's image in place, and `docker image prune` keeps it. After a successful `make up` that changed the image, the old image's pin tags are removed unless another stack's Worker container is labelled with it. A pin tag stays behind when you delete a checkout without running `make up SANDBOX=off`; list them with `docker image ls factory-sandbox-agent` and remove one with `docker image rm factory-sandbox-agent:pin-<ID>`. `docker image prune --all` still removes a pinned image while no job is running. If the pinned image is gone, a starting Worker stops and says to run `make up` again; a running Worker logs Docker's "No such image" error for each job, and for a model check after `reason=unknown`, until you do.

By default, agents use the API key saved in the agent's **Model** under **Users → Agents**: paste an Anthropic key for Claude Code or OpenCode, an OpenAI key for Codex or OpenCode, or a Google AI Studio key for Gemini CLI. Your Claude Code login (`~/.claude/.credentials.json`) is not used in the sandbox, so `make up` does not mount it there and, with Claude Code, prints what to do instead. Instead of a saved key, the Worker config can name environment variables that hold an agent's own login, such as `CLAUDE_CODE_OAUTH_TOKEN`; that login is then inside the sandbox, where the job's code can read it, so use it only with repositories you trust. See [Operator login](../roadmap/docker-sandbox-execution.md#operator-login). Gemini CLI signs in there only with a Gemini API key, not with Google sign-in or Vertex AI. The automatic model check also runs in a sandbox.

The sandbox image has Bash, Git, Node, ripgrep, fd and the coding agents, and no other language toolchains. [Standard Worker](../../workers/standard/README.md) lists the versions. If your verification checks need one, build your own image from it, such as `examples/sandbox-image/Dockerfile`, which adds Go and Python, and pass it each time: `docker build --tag factory-sandbox-go:local examples/sandbox-image`, then `make up SANDBOX=on SANDBOX_IMAGE=factory-sandbox-go:local`.

The Worker starts sandboxes through the host's Docker socket, which `docker-compose.sandbox.yaml` mounts into it. Anyone who controls the Worker container controls this computer's Docker, and so this computer. That is the trade-off for a single-user setup on your own machine. For a shared or public service, point the Worker at a separate Docker host used only for sandboxes, for example by replacing the socket mount with `DOCKER_HOST` and TLS client certificates in your own Compose override; the gateway container must then run on that host too.

To leave sandbox mode, run `make up SANDBOX=off`. It records `FACTORY_SANDBOX=0` in `.env`, stops the stack, removes the `sandbox` block, the gateway container and its network, starts the stack again without them, and keeps the generated names, including the Worker's new ID, which does not go back to `local-worker`.

## Projects folder

The shared `docker-compose.yaml` mounts `${FACTORY_PROJECTS_DIR:-${FACTORY_RUNTIME_DIR:-./.local/factory-runtime}/projects}` into the Worker at `/var/lib/factory/projects`, read-write, with `create_host_path: false`. Compose does not create that folder, so create it before `docker compose up`, or start with `factory start`, which does. The Controller receives `FACTORY_PROJECTS_DISPLAY` from `.env` and shows it as the folder's path. When it is empty, the page shows only `projects`.

The agent runs inside the Worker container, and the Worker has the whole projects folder mounted read-write. A job can read or edit any project in that folder, including ignored files such as `.env`. Factory's secret rule only means Factory never commits or publishes secret-looking files; it does not isolate projects from the agent or from each other. See [Projects folder](rest-worker.md#projects-folder) for the Git hardening and folder action limits.

## Security notes

This is a single-user setup for a trusted machine. By default the UI listens on loopback only, and the Controller has no published port. With sign-in off, anyone who can reach the UI port on this computer, including other local users and programs, can use Factory as its owner and run tasks; on a shared machine, set `FACTORY_SIGN_IN=required`. The Worker cannot use it: Compose keeps the Worker off the web proxy's network, and the Controller accepts only requests that come through the proxy. Changes still need a same-origin request with the session's CSRF (cross-site request forgery) token, so other websites open in your browser cannot use Factory. With sign-in required, until an account exists, anyone who can reach the UI port on this computer can create it, including other local users and programs. On Docker Desktop (macOS, Windows), containers can also reach this computer's loopback ports, so the Worker could in principle open the setup page; no agent work runs before an account exists and a model is confirmed, but on a shared machine, create the account with `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE` instead. Containers are not a sandbox for untrusted tasks: the agent can run commands inside the Worker container. Never paste passwords or Pi credentials into tasks, logs, or screenshots.
