# Worker keys

How a Worker proves who it is to the Controller, and how an admin ends its access.

| Secret | What its holder can do |
| --- | --- |
| Shared secret | **Take any job of any Worker without its own key, and get the project files, model keys and GitHub token that go with it.** It can use any `worker_id` except that of a joined computer |
| Key of a joined computer | The same for one `worker_id`. An admin can end it |
| Join code | Connect one computer and get its key. Whoever uses it first wins. Valid once, for 15 minutes |

What a Worker reports about its sandbox, agents and checks is a claim that the Controller cannot test. Connect only computers you trust.

**Before you join the first computer, back up the database and upgrade every Controller that shares it.** An older Controller accepts the shared secret for the ID of a joined computer. To go back to an older version, restore the database from before the upgrade.

## Controller configuration and transport

```json
"remote_worker_api": {
  "enabled": true,
  "secret_file": "/run/secrets/factory-remote-worker"
}
```

| Setting | Constraint |
| --- | --- |
| `enabled` | Requires `persistence.backend: "postgres"`. When disabled omit both files |
| `secret_file` | Required absolute path, 32–4096 bytes, the same content as `shared_secret_file` of the Worker. On the Worker, `FACTORY_WORKER_API_TOKEN` replaces the file: printable ASCII without spaces |
| Secret permissions | A regular file, no link, of the service user with mode 0400 or 0600. Or a file of root that the service can read and only root can write. Factory does not refuse such a root file when others can read it: keep it private yourself |
| `certificate_file` | Optional absolute path, for a server whose certificate not every computer trusts. Its first certificate must be the one the HTTPS address shows, not the CA. The join command then contains `--certificate sha256:…`. Join checks it before it sends the code, and the Worker trusts only that certificate (`server_certificate_file`) |
| Worker `controller_base_url` | HTTPS address. The Controller itself speaks plain HTTP: put a proxy with TLS before it. The Worker follows no redirect. Plain HTTP to another computer needs `allow_insecure_http: true` and sends the secret and all jobs unencrypted; only on a private network. `factory worker join` always refuses it |
| Worker `client_cert_file`, `client_key_file` | Absolute paths, always both, for a proxy that asks for a client certificate. The key file: of the service user only, no link anywhere in its path, at most 1 MiB |

A new certificate locks out Workers that trust only the old one: uninstall them and join again. If it changes often, trust its CA on each computer instead. Never put secrets in URLs, jobs, logs or source control.

## A key for each computer

Steps: [Add a computer](../guides/add-a-computer.md). Keys of people and of the [PostgreSQL Worker](postgres-worker.md) do not open the Worker API.

| Operation | Rule |
| --- | --- |
| Create a code | Admins only. The server must have the repository `local`. The code is shown once. At most 20 codes wait at a time. Status: waiting, used or expired, kept for 24 hours |
| Wrong codes | 10 in 15 minutes block that address, also for a valid code: `429 too_many_tries`. From 200 on all addresses together, wrong codes are refused everywhere and valid ones still work. 100 guesses at one code end it |
| Storage | PostgreSQL holds only hashes. A new shared secret ends waiting codes, **not the keys of joined computers**. A `worker_id` that was ever used is not given again: the computer gets a number behind its name |
| Key of one computer | With another ID: `403 wrong_computer`. It cannot act for another computer's jobs, ask about tickets it never had, or report a project that another connected computer has. Each Controller process knows only the computers that report to it |
| Remove a computer | Its key stops at the next request, also during a job. Treat that job as [interrupted](../features/rest-server-operations.md#restart-and-interrupted-work). Programs on the computer go on until its Worker notices |

## Manage the computers

| Admin action in Compute | Effect |
| --- | --- |
| Name or pause | Needs the settings folder of the web app. Kept after a restart, also when the computer gets a new ID through `former_worker_ids`. A paused computer finishes its runs and starts nothing new, also no delivery. An empty name resets it |
| Forget | Only for a disconnected computer without an agent made in Factory. **It does not end the key**: the computer can come back. Remove it for that |
| Limit | 100 connected computers, and 100 that are named or paused. Others leave the list, oldest first, or at a restart |
