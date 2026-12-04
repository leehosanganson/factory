# Optional three-service Compose stack

`compose.three-services.yml` is an opt-in local deployment with three long-running product services: `web`, `controller`, and `worker`. PostgreSQL and one-shot configuration/workspace setup containers support them. The existing default Compose stack is unchanged.

- `web` serves the committed frontend assets through Caddy over loopback HTTPS. It forwards login, logout, session, preview, and the narrow browser API to `controller` on the same origin.
- `controller` owns authentication, sessions, authorization, orchestration, and PostgreSQL state. It has no published host port in this stack. The internal `api` network alias preserves compatibility with generated Worker configuration.
- `worker` runs the current remote HTTP Pi Worker and owns its isolated checkout and retained harness state. This split does not add Agent2Agent (A2A), structured Pi tool telemetry, PR publication, or automatic merging.

Generate the same private configuration and prepare the dedicated Pi directory described in [local Compose setup](compose-local-control-plane.md). Do not copy an entire personal Pi home or use the active development checkout as a task workspace. Use a distinct project name and configuration directory to avoid reusing another stack's volumes.

```sh
COMPOSE_PROJECT_NAME=factory-three-local \
  docker compose -f compose.three-services.yml up --build -d --wait
COMPOSE_PROJECT_NAME=factory-three-local \
  docker compose -f compose.three-services.yml port web 443
```

Open `https://localhost:<printed-port>/ui`. Trust the local development certificate only for this local stack. Login configuration, password mode, browser role boundaries, and API bearer authentication are unchanged. The web image and controller image must come from the same revision. Assets use fixed filenames and `Cache-Control: no-store`; do not independently roll out mismatched frontend and controller versions.

Static routes permit only GET, reject query strings, and serve only the index and two known asset paths. Security headers preserve the embedded UI policy. Authentication and browser API routes still enforce controller-side method, origin, session, and CSRF checks. TLS termination at `web` does not make the internal HTTP network a hostile-network security boundary; use this configuration only on a trusted local Docker host. A checkout or container is not a sandbox for untrusted agent execution.

Run the isolated mock-provider browser smoke without live model credentials:

```sh
FACTORY_THREE_SERVICES=1 make test-task-board-compose
```

This exercises real Pi against a fixture provider, login, static routing, separate Thread workspaces, replies, restart continuity, and schedule execution. It creates a random project and removes only that test project's containers, volumes, networks, and uniquely tagged images. It does not verify a live model provider, password-mode login, or A2A. The regular `make test-task-board-compose` continues to exercise the unchanged default stack.

Rollback means stopping this project's services and returning to the default stack's separate project. Do not delete volumes to switch modes. This change does not migrate or modify an existing stack's data.
