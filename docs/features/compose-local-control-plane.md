# Run Factory locally with Docker Compose

Factory runs as four containers: `controller` (API, accounts, scheduling, PostgreSQL state), `worker` (runs the Pi coding agent against a Git checkout), `ui` (HTTPS browser interface), and `postgres`. See the [service layout](three-service-compose.md) for how they fit together.

## Requirements

- Docker with the Compose plugin (`docker compose`), and `make`.
- A Pi provider account. `make up PI_DIR=~/.pi/agent` copies only `auth.json` and `models.json` from that directory into the Worker's private state.
- The first build needs network access for Go modules, npm packages, and the Pi CLI.

## Start

```sh
make up PI_DIR=~/.pi/agent
```

The first run creates everything Factory needs and never overwrites it afterwards:

- `.env` holds the generated PostgreSQL password, the runtime directory, and your user and group IDs so containers can read your private files.
- `.local/factory-runtime/` holds the Controller and Worker configuration, random API and Worker secrets, the first-run setup token, the Worker's Git checkout, and Pi state.

Both are gitignored and private (`0600` files, `0700` directories). `factory compose init` does the generation and can be run on its own.

When the stack is healthy, `make up` prints the address (default `https://localhost:8443/ui`) and the one-time setup token. Open the address, accept the local development certificate, enter the token, and create your account. Use a password of at least 16 characters.

## First task

1. Open **Harness settings** and choose the provider and model the Worker should use. The Worker checks them with one short request, and work stays blocked until the check passes.
2. Create a ticket for the `local` repository, for example "Add a Hello section to README.md", and queue it.
3. Follow its progress on the board. When it finishes, open it to read the reply and recorded changes. You can send a follow-up in the same Thread.

The Worker changes the repository in `.local/factory-runtime/checkout`. That starts as an empty Git repository with one commit. To work on your own project, stop the stack and replace the checkout with a clone, keeping its path. Each task runs in a private copy and is limited to five minutes.

## Everyday commands

| Command | What it does |
| --- | --- |
| `make up` | Build and start, or restart after changes. Safe to repeat. |
| `make watch` | Rebuild Controller/Worker on Go changes and hot-reload the UI. |
| `make logs` | Follow all service logs. |
| `make down` | Stop the stack and keep all data. |

Set `FACTORY_UI_PORT` to use another port and `COMPOSE_PROJECT_NAME` to run a second, isolated stack. `docker compose down --volumes` deletes the database. For a completely fresh installation, run `docker compose down --volumes` and then delete `.env` and `.local/factory-runtime`; the database volume keeps the old password, so delete all three together. They hold your account and credentials.

## Security notes

This is a single-user setup for a trusted machine. The UI listens on loopback only, and the Controller has no published port. Containers are not a sandbox for untrusted tasks: the agent can run commands inside the Worker container. Never paste the setup token or Pi credentials into tasks, logs, or screenshots.
