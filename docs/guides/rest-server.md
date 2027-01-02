# Run a server from the binary

Build Factory from source and start a server for one repository on your own computer. To host Factory for daily use, [Start with Factory](../features/start.md) is shorter. To keep this server running, continue with [systemd](rest-server-systemd.md).

Agents get all rights of the account that runs the server. Use a separate account and a repository that you trust.

## Before you start

- Go 1.26.12 or later, Node.js 24, Git, Python 3, `make`, `openssl` and `curl`.
- A Git checkout with nothing uncommitted.
- An agent program, such as `pi`, installed and signed in for the same account.

## Steps

1. Build the binary in the Factory checkout:

   ```sh
   make build
   ```

2. Make the keys. The token is never printed, and the server gets only its digest:

   ```sh
   umask 077
   mkdir -p ~/factory-server/secrets && cd ~/factory-server && chmod 700 . secrets
   openssl rand -hex 32 > secrets/api-key
   openssl rand -hex 32 > secrets/operator-token
   digest=$(tr -d '\n' < secrets/operator-token | sha256sum | cut -d' ' -f1)
   printf '{"version":1,"principals":[{"id":"factory-operator","token_sha256":"%s"}]}\n' "$digest" > secrets/operator-verifier.json
   ```

   Do not run this again on a server in use: it replaces the keys.

3. Write `~/factory-server/server.json` from the [example](../reference/server-config.md#example). Keep only the `factory-operator` principal and change these values. Write the full path instead of `~`:

   | Setting | Value |
   | --- | --- |
   | `api_key_file` | `~/factory-server/secrets/api-key` |
   | `token_file` of `factory-operator` | `~/factory-server/secrets/operator-verifier.json` |
   | `persistence.path` | `~/factory-server/jobs.db` |
   | `repositories.widget` | Output of `git -C <checkout> rev-parse --show-toplevel` |
   | `harness.executable` | Output of `command -v pi` |

4. Check it, then start the server:

   ```sh
   /path/to/factory/bin/factory server doctor --config ~/factory-server/server.json
   /path/to/factory/bin/factory server --config ~/factory-server/server.json
   ```

   The log ends with `REST server ready; persistence backend: sqlite`.

5. In a second terminal, check that it is ready:

   ```sh
   curl --fail http://127.0.0.1:8080/readyz
   ```

   It prints `{"status":"ready"}`.

## Send the first job

Write `~/factory-server/rest-client.json`, mode `0600`:

```json
{"base_url": "http://127.0.0.1:8080", "token_file": "secrets/operator-token"}
```

```sh
factory rest submit --config ~/factory-server/rest-client.json --repository widget "Add a line about the tests to the README"
factory rest watch --config ~/factory-server/rest-client.json <job-id>
```

Without a [`provider`](../reference/server-publishing-config.md), nothing is published: the change stays in the [job's workspace](../reference/server-storage.md#workspaces), and a successful one is deleted after 24 hours.

## If it does not work

| Problem | Do |
| --- | --- |
| `doctor` names a repository | Use the exact root of a checkout, without symbolic links. |
| `doctor` names a secret file | `chmod 600` it, and give it to the server's user. |
| `doctor` names the SQLite path | Create its parent folder with mode `0700`. |
| `/readyz` answers 503 | Read the server's log, then [Server health](../reference/server-health.md). |
| The job fails at once | Run the agent program by hand as the same user. |

Next: [back up the server](sqlite-backup.md).
