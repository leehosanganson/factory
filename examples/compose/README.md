# Local application configuration

These are configuration examples, not ready-to-run credentials. Copy `server.json` and `remote-worker.json` to private local files; never edit the examples to contain real secrets. No setup generator or helper container is required.

Use the ignored local Compose overlay for machine-specific mounts and user IDs. Set `FACTORY_LOCAL_UID` and `FACTORY_LOCAL_GID` to your host user's IDs so Controller and Worker can use your private files without root setup. This local override is intended for a trusted Linux Docker host; rootless Docker and Docker Desktop permissions need separate verification.

```sh
export FACTORY_LOCAL_UID=$(id -u)
export FACTORY_LOCAL_GID=$(id -g)
export FACTORY_RUNTIME_DIR="$PWD/.local/factory-runtime"
umask 077
mkdir -p "$FACTORY_RUNTIME_DIR"/{controller,worker,shared,setup,checkout,state,pi}
cp examples/compose/server.json "$FACTORY_RUNTIME_DIR/controller/server.json"
cp examples/compose/remote-worker.json "$FACTORY_RUNTIME_DIR/worker/remote-worker.json"
```

Run copy commands only for a new runtime: they do not protect existing configuration from replacement. Initialize `checkout` as your own Git repository with an initial commit. Do not mount an unrelated working checkout. Install only dedicated Pi credentials in `pi`; do not copy a personal Pi directory.

Prepare these private inputs yourself, with mode `0600` and directories `0700`:

- `controller/api-key`: a random API token, at least 32 characters.
- `controller/operator-verifier.json`: the version-1 named-principal verifier described in [REST authentication](../../docs/features/rest-server-config.md), for principal `local-operator`.
- Set `FACTORY_WORKER_API_TOKEN` in `.env.local` to the same random token for Controller and Worker, at least 32 characters with no whitespace. The local overlay passes it to both services. If this variable is absent, the existing shared-secret file configuration remains supported. An explicitly empty or invalid token is rejected rather than falling back to a file.
- `setup/setup-token`: a random first-account token, at least 32 characters.

Set PostgreSQL values in ignored `.env.local`. Replace the example database password in the private Controller JSON with the matching URL-encoded password. JSON configuration does not expand environment variables. Do not print resolved Compose configuration with actual credentials. The Worker does not receive the Controller JSON or database password.

For a fresh, loopback-only quick test, also set `ADMIN_USERNAME=tester` and `ADMIN_PASSWORD=test` in `.env.local`. The ignored overlay passes the admin variables only to Controller. They create a hashed account in the configured setup directory and skip browser account creation. There are no default credentials. Existing account files are never replaced: remove both variables before restarting a configured installation. These deliberately simple credentials are unsuitable for shared or public access. Environment values are visible to people who can inspect containers; do not use a personal password. Normal browser setup still requires a password of at least 16 characters.

The local overlay selects the PostgreSQL named volume. Environment changes do not rotate an existing database password. Do not reuse an existing volume with a different password or delete volumes to repair authentication.

Follow the [local Compose guide](../../docs/features/compose-local-control-plane.md) for commands and first-account setup. Configuration loading, fresh startup, and watch still need integrated verification; these examples do not establish beta acceptance.
