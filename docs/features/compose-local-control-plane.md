# Local Compose task board

The local deployment uses `controller`, `worker`, and `ui`, with PostgreSQL and local Compose configuration. It runs tasks against a disposable Git checkout under the `local` repository alias. GitHub and pull request publication are not required for this local checkout. This is a trusted local development setup, not a sandbox or a completed beta acceptance result. See the [service layout](three-service-compose.md) for mounts and service boundaries.

## Start a fresh project

Use Docker with a Compose version that supports `develop.watch`, with environment variables for PostgreSQL and a private local overlay. Image builds need registry and npm access. The Worker image supplies Pi and Git; Pi is not required on the host. Live tasks need a supported provider, network access, and valid credentials.

```sh
export COMPOSE_PROJECT_NAME=factory-local
export COMPOSE_ENV_FILES=.env.local
export COMPOSE_FILE=docker-compose.yaml:docker-compose.local.yaml
docker compose config --quiet
docker compose up --build -d --wait
docker compose ps controller worker ui
docker compose port ui 443
```

The default browser address is `https://localhost:8443/ui`. `FACTORY_UI_PORT` changes the host port; keep `FACTORY_UI_BIND` on loopback. Trust the local development certificate only for this local stack. The Controller has no direct published API port.

Set `POSTGRES_PASSWORD` in private, gitignored `.env.local`. The gitignored `docker-compose.local.yaml` can select the local database volume and environment overrides. The Controller's database connection must match these values. Existing PostgreSQL passwords do not change when environment values change. Never print resolved configuration with real credentials.

Use the [small application configuration examples](../../examples/compose/README.md) to prepare local JSON files and private bind directories under `FACTORY_RUNTIME_DIR`. The local overlay can run Controller and Worker with your host user IDs, without privileged ownership setup. The experimental host setup script is removed; automatic fresh application configuration is not yet verified. The commands here describe Compose invocation, not a complete fresh-start acceptance procedure. Existing deployments and named volumes are not migrated.
Follow the browser's first-run setup flow. Retrieve the private setup token in your own terminal:

```sh
docker compose exec controller /factory setup-token
```

Treat this token as a credential. Do not put it in shell arguments, logs, screenshots, or issue reports. The first account receives the configured operator role. Do not copy an entire personal Pi home into the Worker volume.

Fresh projects require a private, non-empty Pi `auth.json` before the Worker claims work. This file check is not a provider authentication test. Use a dedicated provider account. With the Worker stopped, import only its dedicated credential file through standard input, then restart it:

```sh
docker compose stop worker
docker compose run --rm --no-deps --entrypoint sh -T worker -c 'umask 077; cat > /var/lib/factory/pi/auth.json' < /private/dedicated-pi/auth.json
docker compose start worker
```

Custom providers also need dedicated `models.json` and `settings.json` files in `/var/lib/factory/pi`. Their endpoint and credential references must work inside the container; host-only shell commands are not portable. Import these files with the same stopped-Worker procedure, changing the destination filename. Never include shell history, sessions, extensions, or unrelated personal settings. Reload the UI after the Worker polls. The UI and Controller block new work and schedule dispatch until account setup and recent credential-bearing Worker polling are available. A valid-looking credential file does not prove model access, quota, or correctness. Revocation detection and a real provider validation flow remain incomplete.

A healthy Controller confirms readiness, including database access. Running containers do not prove that the Worker can claim a Job or that Pi can use the configured provider. For a live check, submit a small read-only task against `local`, confirm its final status and reply, and check the provider's request records if available. A live task can use quota or incur charges. Treat failed or interrupted work as potentially having changed workspace files or session state.

## Develop with watch

```sh
export COMPOSE_FILE=docker-compose.yaml:docker-compose.dev.yaml:docker-compose.local.yaml
docker compose config --quiet
docker compose up --build --watch
```

Compose watch rebuilds the Controller and Worker on Go source or dependency changes. The UI uses the development build target with frontend source mounts and watches dependency and proxy configuration changes. The local CLI remains available through `make build` and the [CLI workflow](primary-workflow.md); it is separate from the browser service workflow.

## Retained state and old deployments

A normal `docker compose down` keeps the named PostgreSQL data volume and the host runtime directory containing Worker checkouts and sessions, private config, setup files, and credentials. It also keeps the named HTTPS certificate volume. Do not add `--volumes` unless you intend to delete that project's state. Use the same project name for normal restarts.

The old host-generated setup, optional three-service entrypoint, direct-database Worker profile, mock demo launcher, and mock Compose smoke tests are retired. They are not compatible alternatives to the new setup. Use a fresh project name for this layout and back up old state before any separate migration. This change does not migrate existing data or rotate credentials.

## Verification

The remaining checks exercise real application processes without adding a third Compose entrypoint:

```sh
python3 scripts/test_compose_contract.py
make test-dashboard-e2e
make test-postgres
```

The Compose configuration test checks the two entrypoints without starting containers. Local setup uses explicit configuration files and environment variables; there is no bootstrap generator. The Playwright test covers the existing authenticated dashboard against a local process; it is not a Compose setup test. It needs Node.js, npm, and Chromium. `make test-postgres` starts a disposable PostgreSQL 18 container with a loopback-only random port and temporary storage, runs the existing database and separate-worker tests, and removes the container afterward. Set `POSTGRES_TEST_CONTAINER` to a distinct name for parallel runs. `make test-postgres-up` and `make test-postgres-down` provide manual lifecycle control; the down target refuses containers without the test label.

The deployed bootstrap browser check is `frontend/e2e/compose-bootstrap.mjs`. It requires a fresh isolated project matching `factory-beta-*`, `FACTORY_TEST_COMPOSE_PROJECT`, and optionally `FACTORY_TEST_ORIGIN` and `PLAYWRIGHT_CHROMIUM_EXECUTABLE`. It creates one account and cannot be rerun against an already configured project. Live Worker execution, credential revocation, full service restart behavior, and development watch still need acceptance evidence. The retired mock smoke is not replaced by these narrower tests, and their success does not establish beta completion.
