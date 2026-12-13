# Run Factory locally with Docker Compose

Factory runs as four containers: `controller` (API, accounts, scheduling, PostgreSQL state), `worker` (runs a coding agent, Claude Code, Pi, Codex, OpenCode, or Gemini CLI, against a Git checkout), `ui` (HTTPS browser interface), and `postgres`. See the [service layout](three-service-compose.md) for how they fit together.

In the browser, Factory's helper is the name for the `worker` container, the program that carries out requests. The commands and configuration in this guide keep the name Worker.

## Requirements

- Docker with the Compose plugin (`docker compose`), and `make`.
- A coding agent login. By default the Worker runs Claude Code and mounts your Claude Code login, `~/.claude/.credentials.json` (set `CLAUDE_CREDENTIALS=<file>` to use another file). Only that one file is mounted, read-write so a token refresh reaches your copy; nothing else from `~/.claude` enters the container. An `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN` set on the Worker also works.
- Or Pi: `make up HARNESS=pi PI_DIR=~/.pi/agent` copies only `auth.json` and `models.json` from that directory into the Worker's private state.
- Or OpenCode: `make up HARNESS=opencode` runs OpenCode. Paste an Anthropic or OpenAI API key into AI model settings; the Controller gives the key only to the Worker, for the provider it is for.
- Or Gemini CLI: `make up HARNESS=gemini` runs the Gemini CLI. Paste a Google AI Studio API key into AI model settings; the Controller gives the key only to the Worker.
- Or Codex: `make up HARNESS=codex` runs the OpenAI Codex CLI. There is no login file to mount; paste an OpenAI API key into AI model settings, and the Controller gives it only to the Worker. Each Thread's Codex home stays under the Worker's state directory, which is persistent, not `/tmp`.
- The first build needs network access for Go modules, npm packages, and the Claude Code, Pi, Codex, OpenCode, and Gemini CLIs.

## Start

```sh
make up
```

Every `make up` applies `HARNESS` (default `claude`), so a runtime created for Pi switches to Claude Code on a plain `make up`; pass `HARNESS=pi` each time to stay on Pi. The switch keeps every other Worker setting, and the Claude Code login is mounted only while the harness is Claude Code and the login file exists. If you renamed or added harness profiles in `remote-worker.json`, `make up` refuses to switch and asks you to edit it by hand.

The first run creates everything Factory needs and never overwrites it afterwards:

- `.env` holds the generated PostgreSQL password, the runtime directory, and your user and group IDs so containers can read your private files.
- `.local/factory-runtime/` holds the Controller and Worker configuration, random API, Worker, and API-key-encryption secrets, the Worker's Git checkout, and the coding agents' private state.

Both are gitignored and private (`0600` files, `0700` directories). `factory compose init` does the generation and can be run on its own.

When the stack is healthy, `make up` prints the address (default `https://localhost:8443/ui`). Open it and accept the local development certificate. Compose sets `FACTORY_SIGN_IN=off`, so on Linux a browser on this computer opens Factory without an account or password, and the header says "Sign-in is off on this computer". The Controller ignores this setting, and asks for an account, when the UI is published beyond loopback (`FACTORY_UI_BIND`), when a teammate name is set (`FACTORY_UI_HOSTNAME`), or when it runs on Docker Desktop, because there containers can reach this computer's loopback ports. Set `FACTORY_SIGN_IN=required` in `.env` to always ask for a password. When sign-in is required, create your account; the first visitor on this computer becomes the owner, so open it straight away. Use a password of at least 16 characters. To create the account without the browser, save the password in `.local/factory-runtime/setup/admin-password`, set `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password` in `.env`, and run `make up`; this is required when `FACTORY_UI_BIND` is not a loopback address. Later starts leave an existing account unchanged.

## First task

1. Open **AI model settings** and choose the AI service and model Factory's helper should use. Select **Save, test and use this model**: Factory saves your choice, Factory's helper tests it with one short request, and Factory starts using it for new work only if the test passes; a failed test leaves new work blocked. With Claude Code, the page also has an **API key** box: paste an Anthropic API key there if the Worker has no Claude login. The Controller stores the key encrypted in `setup/model-keys.json`, with a secret from `controller/model-key-secret` that `factory compose init` creates. The page never shows a saved key again; you can replace or remove it. The Controller sends the key to the Worker only with its model settings and its tasks, over the Compose network, where it replaces the Worker's own Claude login. Older setups get the secret and the setting the next time `make up` runs.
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

Set `FACTORY_UI_PORT` to use another port and `COMPOSE_PROJECT_NAME` to run a second, isolated stack. `docker compose down --volumes` deletes the database. For a completely fresh installation, run `docker compose down --volumes` and then delete `.env` and `.local/factory-runtime`; the database volume keeps the old password, so delete all three together. They hold your account and credentials.

## Share Factory with teammates

Teammates on other computers can open Factory at a private name on your own network. Do this only on a network you trust; see the cautions at the end of this section.

1. Choose a name for the UI. In `.env`, set `FACTORY_UI_HOSTNAME` to a name that will resolve to this computer on each teammate's computer, such as a name from your home router's DNS (for example `factory.home.arpa`) or a Tailscale MagicDNS name (for example `factory.<tailnet>.ts.net`). Factory does not run DNS; add the name to your router, or to each teammate's hosts file, yourself. The name must be lowercase letters, digits, hyphens and dots, at most 253 characters. An IP address, a scheme, a port, a path or a wildcard is refused. The Controller refuses to start with an invalid name, and the log says why. Leave `FACTORY_UI_HOSTNAME` empty or unset to serve only `localhost`, which is the default.
2. Run `make up`, open `https://localhost:<port>/ui` on this computer, and sign in, or create your owner account if you have none yet. With a teammate name set, `FACTORY_SIGN_IN=off` is ignored even when the UI is bound to loopback, so everyone, including you, signs in. Browser account creation only works at `localhost` while the UI is bound to this computer, so create the owner account now, before step 4; otherwise create it with `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE` as described above.
3. Add teammates in **Settings > Teammate accounts**. Pass each starting password to the teammate privately; they choose a new password on their first sign-in.
4. Publish the UI on an address teammates can reach. In `.env`, set `FACTORY_UI_BIND` to `0.0.0.0` (every interface) or to this computer's LAN or Tailscale address, then run `make up` again. Caddy then serves `https://<name>:<port>/ui` with the same pages and routes as `https://localhost:<port>/ui`.
5. Keep sign-in required. Do not set `FACTORY_SIGN_IN=off` for a shared address; Factory ignores it anyway.
6. Trust the certificate once on each teammate's computer. Caddy signs the UI certificate with its own local certificate authority (CA), which is public, so only the root certificate is copied out. Run this in the project folder, where `docker compose` runs:

   ```sh
   docker compose cp ui:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt
   ```

   From the desktop launcher or another folder, find the UI container with `docker ps` and run `docker cp <ui-container>:/data/caddy/pki/authorities/local/root.crt factory-root-ca.crt`. Send the file to teammates through a channel you trust, so nobody can swap it for another CA. Only `root.crt` is needed; never copy the CA's private key, `root.key`, which sits beside it in the volume. The root certificate changes only if the `task-board-tls` volume is deleted, and then each teammate must trust the new file.
   - macOS: run `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain factory-root-ca.crt`, or open the file in Keychain Access, add it to the System keychain, and set it to **Always Trust**.
   - Windows: run `Import-Certificate -FilePath factory-root-ca.crt -CertStoreLocation Cert:\LocalMachine\Root` in an administrator PowerShell, or double-click the file and install it into **Trusted Root Certification Authorities**.
   - Linux (Debian or Ubuntu): run `sudo cp factory-root-ca.crt /usr/local/share/ca-certificates/factory-root-ca.crt && sudo update-ca-certificates`. On Fedora or RHEL, copy it to `/etc/pki/ca-trust/source/anchors/` and run `sudo update-ca-trust`.
   - Firefox keeps its own list: import the file under **Settings > Privacy & Security > Certificates > View Certificates > Authorities**, and tick **Trust this CA to identify websites**.
7. Check the address. Teammates open `https://<name>:<port>/ui` and should see the sign-in page with no certificate warning.

The desktop launcher reads `FACTORY_UI_BIND` and `FACTORY_UI_HOSTNAME` from the environment it starts from and passes them to its `compose.yaml`, which carries the same settings as `docker-compose.yaml`. This path has not been run end to end on a desktop, so check it with `https://<name>:<port>/ui` before you rely on it.

Cautions:

- Never expose Factory to the public internet. The local CA, the small local rate limit and the single-operator model are for a private network, not for strangers.
- Allow the UI port only from your teammates' network or Tailscale, with a firewall or the router, and not from the whole internet.
- A teammate with an account can start work that runs in the Worker on this computer, with the projects folder mounted, so add only people you trust.
- On Docker Desktop, containers can reach this computer's loopback ports, so sign-in must stay required there as well.

## Projects folder

`docker-compose.yaml` and the desktop launcher's `compose.yaml` both mount `${FACTORY_PROJECTS_DIR:-${FACTORY_RUNTIME_DIR:-./.local/factory-runtime}/projects}` into the Worker at `/var/lib/factory/projects`, read-write, with `create_host_path: false`. Compose does not create that folder, so create it before `docker compose up`, or start with `factory start`, which does. The Controller receives `FACTORY_PROJECTS_DISPLAY` from `.env` and shows it as the folder's path. When it is empty, the page shows only `projects`. `make compose-check` keeps both files in step.

The agent runs inside the Worker container, and the Worker has the whole projects folder mounted read-write. A job can read or edit any project in that folder, including ignored files such as `.env`. Factory's secret rule only means Factory never commits or publishes secret-looking files; it does not isolate projects from the agent or from each other. See [Projects folder](rest-worker.md#projects-folder) for the Git hardening and folder action limits.

## Security notes

This is a single-user setup for a trusted machine. By default the UI listens on loopback only, and the Controller has no published port. With sign-in off, anyone who can reach the UI port on this computer, including other local users and programs, can use Factory as its owner and run tasks; on a shared machine, set `FACTORY_SIGN_IN=required`. The Worker cannot use it: Compose keeps the Worker off the web proxy's network, and the Controller accepts only requests that come through the proxy. Changes still need a same-origin request with the session's CSRF (cross-site request forgery) token, so other websites open in your browser cannot use Factory. With sign-in required, until an account exists, anyone who can reach the UI port on this computer can create it, including other local users and programs. On Docker Desktop (macOS, Windows), containers can also reach this computer's loopback ports, so the Worker could in principle open the setup page; no agent work runs before an account exists and a model is confirmed, but on a shared machine, create the account with `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE` instead. Containers are not a sandbox for untrusted tasks: the agent can run commands inside the Worker container. Never paste passwords or Pi credentials into tasks, logs, or screenshots.
