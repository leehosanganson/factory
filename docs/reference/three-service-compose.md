# Three-service Compose layout

`make up` and `factory start` use the same `docker-compose.yaml`. `make up` builds local images and ignores `FACTORY_CONTROLLER_IMAGE`, `FACTORY_WORKER_IMAGE` and `FACTORY_UI_IMAGE` from the shell or `.env`. The launcher sets those names to published images and skips the build. `docker-compose.dev.yaml` adds development watch. [Run Factory locally](../features/compose-local-control-plane.md) covers starting it.

```text
browser ──HTTPS──▶ ui ──HTTP──▶ controller ◀──HTTP polling── worker ──▶ Claude Code, Pi, Codex, OpenCode, or Gemini CLI ──▶ Git checkout
                                     │
                                  postgres
```

- `controller` owns accounts, sessions, authorization, Threads, Jobs, schedules, and Worker coordination. It is the only service that talks to PostgreSQL, and it has no published host port. Image: distroless, CLI restricted to `server`, `setup-token`, `probe`, and `version`.
- `worker` polls the Controller for Jobs over the remote Worker API, authenticated by a shared secret. It runs Claude Code (the default), Pi (through the bundled A2A adapter), Codex, OpenCode, or Gemini CLI in a private copy of its checkout, with a five-minute limit per Job. The Pi, Claude Code, Codex, OpenCode, and Gemini CLIs are installed in the `agent-worker` image; `remote-worker.json` selects one. It never sees the database password or the Controller configuration.
- `ui` is Caddy serving the browser interface on loopback HTTPS (`127.0.0.1:${FACTORY_UI_PORT:-8443}`) and forwarding same-origin API requests to `controller`. It shares a private `web` network with `controller` only, so `worker` cannot reach it over Compose networks.
- `postgres` stores all durable state in the `postgres-data` volume.

## Files and mounts

Each service mounts only its own directory under `FACTORY_RUNTIME_DIR` (default `./.local/factory-runtime`), created by `factory compose init`:

| Directory | Mounted into | Contents |
| --- | --- | --- |
| `controller/` | controller | `server.json`, API key, operator verifier, the secret that encrypts saved AI model API keys |
| `setup/` | controller | web account verifier, optional first-account password file, agent names and models, encrypted AI model API keys |
| `shared/` | controller, worker | remote Worker secret |
| `worker/` | worker | `remote-worker.json` |
| `checkout/` | worker | Git repository the Worker changes |
| `state/`, `pi/`, `claude/` | worker | Worker state (including each Codex, OpenCode, and Gemini CLI Thread's home), Pi credentials, and Claude Code's private config and sessions |
| `CLAUDE_CREDENTIALS_FILE` (`.env`) | worker | your Claude Code login, mounted as a single file; a `{}` placeholder when unset |

Controller and Worker run as `FACTORY_UID:FACTORY_GID` from `.env`, so they can read these `0600` files without root. Compose refuses to start when a directory is missing (`create_host_path: false`) instead of creating root-owned ones.

## Development watch

`make watch` applies `docker-compose.dev.yaml`: Go source changes rebuild and restart Controller and Worker, and `ui` switches to a Vite development server with frontend source mounted.

## Limits

UI and Controller images must come from the same revision. The internal network is plain HTTP; use a trusted Docker host. Containers isolate services from each other, not untrusted tasks from the machine: treat every queued task as code you would run yourself.
