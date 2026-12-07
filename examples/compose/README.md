# Compose configuration examples

`factory compose init` (run by `make up`) generates working, private copies of these files under `.local/factory-runtime`. Read them here to see what the Controller and Worker are configured with; edit the generated copies, not these examples.

- `server.json` → `controller/server.json`: PostgreSQL persistence, browser UI with first-run setup, the remote Worker API, and the `local` repository. Init fills in the generated database password.
- `remote-worker.json` → `worker/remote-worker.json`: the Controller address, Worker identity, trusted checkout root, and the Pi harness profile.

JSON configuration does not expand environment variables. After editing a generated file, run `make up` again to restart the services.
