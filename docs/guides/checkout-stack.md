# Run Factory from a checkout

Build and run Factory from its source with `make` and Docker Compose, on a computer you trust. To install published images instead, see [Docker Compose](docker-compose.md).

See also [share it with others](share-factory.md), [run agents in a sandbox](checkout-sandbox.md), [back up and restore](compose-backup-restore.md) and the [service layout](../reference/three-service-compose.md).

## Requirements

- Docker with the Compose plugin, and `make`. The first build needs the internet.
- For the default sandbox, Docker Engine on Linux with its socket at `/var/run/docker.sock`. On Docker Desktop, which is untested, use `make up SANDBOX=off`.
- A key or login for the agent:

| `HARNESS` | Agent | Key or login |
| --- | --- | --- |
| `claude` (default) | Claude Code | Anthropic API key. With `SANDBOX=off`, also your login in `~/.claude/.credentials.json`, or the file in `CLAUDE_CREDENTIALS`; only that file is mounted, read-write |
| `pi` | Pi | In the sandbox, save an Anthropic or OpenAI key in Factory. With `SANDBOX=off`, Pi needs its own login instead. `PI_DIR=~/.pi/agent` copies missing `auth.json` and `models.json` in either mode; the sandbox ignores them |
| `codex` | Codex | OpenAI API key |
| `opencode` | OpenCode | Anthropic or OpenAI API key |
| `gemini` | Gemini CLI | Google AI Studio API key |

Save API keys in Factory under **Users → Agents → Model**. Codex, OpenCode and Gemini CLI were tested only against a fake model, not the live services.

## Start

```sh
make up
```

It prints the address, normally `https://localhost:8443/ui`. Accept the local certificate there.

Every `make up` applies `HARNESS`, so pass `HARNESS=pi` each time to stay on Pi. If you renamed or added harness profiles in `remote-worker.json`, `make up` refuses to switch: edit that file by hand.

The first run makes two private places that Git ignores and later runs never overwrite:

| Path | Holds |
| --- | --- |
| `.env` | The PostgreSQL password, the runtime directory, and your user and group IDs |
| `.local/factory-runtime/` | Controller and Worker configuration, secrets, the Worker's Git checkout and the agents' private state |

## Sign-in

On Linux, the default `FACTORY_SIGN_IN=off` opens Factory without a password for **everyone and every program on this computer**, as its owner. On a shared computer, set `FACTORY_SIGN_IN=required` in `.env`.

Factory ignores `off` and asks for an account when `FACTORY_UI_BIND` is not a loopback address, when `FACTORY_UI_HOSTNAME` names a shared address, or on Docker Desktop, where containers can reach this computer's loopback ports.

**When sign-in is required, the first visitor on this computer becomes the owner.** To set the account yourself, which a non-loopback `FACTORY_UI_BIND` requires:

1. Save a password of 16 to 1024 characters in `.local/factory-runtime/setup/admin-password`, with mode `0600`.
2. In `.env`, set `FACTORY_ADMIN_USERNAME` and `FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password`.
3. Run `make up`.

`FACTORY_ADMIN_PASSWORD` takes the password itself instead, in plain text in `.env` and the container's environment. Setting both is an error. These settings only create the first account: change the password later in Factory.

## First task

1. Under **Users → Agents**, open the agent, choose a model and save its key. Factory uses a model only after its test passes.
2. Create a ticket for the `local` repository and assign it to the agent.

The agent works in a private copy of `.local/factory-runtime/checkout`, which starts as an empty Git repository. To use your own project, stop the stack and put a clone at that path. Each task stops after five minutes.

## Everyday commands

| Command | What it does |
| --- | --- |
| `make up` | Build and start, or restart after changes |
| `make watch` | Rebuild on Go changes and hot-reload the UI |
| `make logs` | Follow all service logs |
| `make down` | Stop the stack and keep all data |
| `make backup` | Save everything in one private file |
| `make restore BACKUP=<file>` | Put a backup back |

Set `FACTORY_UI_PORT` for another port, and `COMPOSE_PROJECT_NAME` to run a second stack.

**To delete everything**, your account and credentials included, run `docker compose down --volumes`, then delete `.env` and `.local/factory-runtime`. Delete all three together: the database volume keeps the old password.

## Projects folder

The Worker mounts `FACTORY_PROJECTS_DIR` read-write, by default `projects` in the runtime directory. Create a folder of your own before you start: Compose does not. `FACTORY_PROJECTS_DISPLAY` is the path that people see.

**Without the sandbox, a job can read and change every project in that folder**, ignored files such as `.env` included. Factory does not publish files that look secret, but that does not keep projects apart. Containers are not a sandbox for untrusted tasks. See [the Worker's projects folder](../reference/worker-config.md#projects-folder).
