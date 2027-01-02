# Services of the Compose stack

Containers, mounts and limits of `docker-compose.yaml`, which [`make up`](../guides/checkout-stack.md) and [`factory start`](../guides/desktop-launcher.md) share.

| Service | Job | Reachable from |
| --- | --- | --- |
| `ui` | Caddy: the web app over HTTPS, and same-origin API requests to the Controller | `FACTORY_UI_BIND` (`127.0.0.1`), port `FACTORY_UI_PORT` (`8443`) |
| `controller` | Accounts, tickets, jobs, schedules. The only service that uses PostgreSQL | `ui` and `worker`; no published port |
| `worker` | Polls the Controller with a shared secret and runs the coding agents, five minutes per job | Nothing. It cannot reach `ui` |
| `postgres` | All durable state, in the `postgres-data` volume | The stack's default network, which the Worker shares; only the Controller has the password |

`make up` builds local images and ignores `FACTORY_CONTROLLER_IMAGE`, `FACTORY_WORKER_IMAGE` and `FACTORY_UI_IMAGE`; the launcher sets these to published images.

## Files and mounts

Each service mounts only its own directories under `FACTORY_RUNTIME_DIR` (default `./.local/factory-runtime`), which `factory compose init` makes. A missing directory stops the start.

| Directory | Mounted into | Contents |
| --- | --- | --- |
| `controller/` | controller | `server.json`, API key, operator verifier, the secret that encrypts saved AI keys |
| `setup/` | controller | Accounts, optional first password file, agents, encrypted AI keys |
| `shared/` | controller, worker | The Worker secret |
| `worker/` | worker | `remote-worker.json` |
| `checkout/` | worker | The Git repository `local` |
| `projects/`, or `FACTORY_PROJECTS_DIR` | worker | The projects folder, read-write |
| `state/`, `pi/`, `claude/` | worker | Worker state, and the agents' homes, logins and sessions |
| `CLAUDE_CREDENTIALS_FILE` | worker | Your Claude Code login, one file; an empty placeholder when unset |

Controller and Worker run as `FACTORY_UID:FACTORY_GID`, so they read these `0600` files without root.

## Limits

- UI and Controller images must come from the same revision.
- Traffic between the containers is plain HTTP: use a Docker host you trust.
- Containers separate the services, not untrusted tasks from the machine. Use the [sandbox](../guides/checkout-sandbox.md) for that.
