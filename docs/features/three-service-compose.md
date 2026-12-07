# Three-service Compose layout

`docker-compose.yaml` is the local stack and `docker-compose.dev.yaml` adds development watch. [Run Factory locally](compose-local-control-plane.md) covers starting it.

```text
browser ──HTTPS──▶ ui ──HTTP──▶ controller ◀──HTTP polling── worker ──▶ Pi agent ──▶ Git checkout
                                     │
                                  postgres
```

- `controller` owns accounts, sessions, authorization, Threads, Jobs, schedules, and Worker coordination. It is the only service that talks to PostgreSQL, and it has no published host port. Image: distroless, CLI restricted to `server`, `setup-token`, `probe`, and `version`.
- `worker` polls the Controller for Jobs over the remote Worker API, authenticated by a shared secret. It runs Pi through the bundled A2A adapter in a private copy of its checkout, with a five-minute limit per Job. It never sees the database password or the Controller configuration.
- `ui` is Caddy serving the browser interface on loopback HTTPS (`127.0.0.1:${FACTORY_UI_PORT:-8443}`) and forwarding same-origin API requests to `controller`.
- `postgres` stores all durable state in the `postgres-data` volume.

## Files and mounts

Each service mounts only its own directory under `FACTORY_RUNTIME_DIR` (default `./.local/factory-runtime`), created by `factory compose init`:

| Directory | Mounted into | Contents |
| --- | --- | --- |
| `controller/` | controller | `server.json`, API key, operator verifier |
| `setup/` | controller | first-run setup token, web account verifier |
| `shared/` | controller, worker | remote Worker secret |
| `worker/` | worker | `remote-worker.json` |
| `checkout/` | worker | Git repository the Worker changes |
| `state/`, `pi/` | worker | Worker state and Pi credentials |

Controller and Worker run as `FACTORY_UID:FACTORY_GID` from `.env`, so they can read these `0600` files without root. Compose refuses to start when a directory is missing (`create_host_path: false`) instead of creating root-owned ones.

## Development watch

`make watch` applies `docker-compose.dev.yaml`: Go source changes rebuild and restart Controller and Worker, and `ui` switches to a Vite development server with frontend source mounted.

## Limits

UI and Controller images must come from the same revision. The internal network is plain HTTP; use a trusted Docker host. Containers isolate services from each other, not untrusted tasks from the machine: treat every queued task as code you would run yourself.
