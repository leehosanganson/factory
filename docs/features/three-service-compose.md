# Three-service Compose layout

The Compose migration uses exactly two checked-in entrypoints: `docker-compose.yaml` for the production-shaped local stack and `docker-compose.dev.yaml` for development overrides. This layout is not a claim that the beta acceptance checks have passed. See [local setup](compose-local-control-plane.md) for startup and verification limits.

- `controller` owns authentication, sessions, authorization, orchestration, and PostgreSQL state. It has no published host port. The internal `api` network alias supports older generated Worker configuration.
- `worker` runs the remote Pi Worker with its own disposable checkout, retained state, and private Pi credential directory. It does not receive the PostgreSQL password volume.
- `ui` serves the browser interface over loopback HTTPS and forwards browser requests to `controller` on the same origin.
- `postgres` stores durable application state. There are no separate bootstrap, provisioning, or workspace-init containers.

PostgreSQL uses standard `POSTGRES_USER`, `POSTGRES_DB`, and required `POSTGRES_PASSWORD` environment variables, plus a named data volume. Local overrides belong in gitignored `docker-compose.local.yaml`; private values can live in gitignored `.env.local`. Do not print resolved Compose configuration containing real credentials. For example, run `docker compose --env-file .env.local -f docker-compose.yaml -f docker-compose.local.yaml up --build -d` after preparing service configuration. Changing the environment does not change the password of an already initialized database.

Controller and Worker configuration still use separate private bind mounts under `FACTORY_RUNTIME_DIR`. Their configuration must already exist and the Controller database connection must match the PostgreSQL environment. Removing the experimental host-setup script does not establish automatic application configuration or permissions; that beta startup gate remains open. No migration of existing credentials or volumes is performed.

The development override adds Compose watch rebuilds for Go source and dependency files. It selects the UI development target, mounts frontend source, and watches frontend dependency and proxy configuration changes. It is an override, not a separate deployment.

```sh
export COMPOSE_ENV_FILES=.env.local
export COMPOSE_FILE=docker-compose.yaml:docker-compose.dev.yaml:docker-compose.local.yaml
docker compose up --build --watch
```

UI and Controller images must come from the same revision. TLS at `ui` does not make the internal HTTP network safe for hostile peers. Use a trusted local Docker host. Separate checkouts and containers are not sandboxes for untrusted tasks.

The old `docker-compose.yml`, optional `compose.three-services.yml`, PostgreSQL test Compose file, and mock-provider overlays are retired. Their config paths and old service names do not match this helper-free setup. Earlier beta named volumes also remain separate and are not migrated automatically. There is no in-place data migration: back up an existing deployment and use a distinct project for a fresh setup. Do not delete old volumes to switch layouts.

The existing real-process dashboard Playwright test and PostgreSQL integration tests remain available. They do not prove first-run setup, live Pi credentials, development watch behavior, or end-to-end execution in this Compose layout. Those checks must run against the integrated source before beta acceptance.
