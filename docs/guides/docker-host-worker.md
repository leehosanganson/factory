# Run agents on the Docker server

Replace the container Worker of a [Docker Compose server](docker-compose.md) with one that runs directly on the same Linux server and uses its installed programs.

You need systemd user services, bubblewrap, access to Docker Compose and a supported agent on your PATH. Update Docker Engine to 28 or later first: older versions may let your network reach the Worker port. Read the [host sandbox limits and sign-in rules](../reference/host-sandbox.md).

## Switch

1. Wait for jobs to finish, and approve or finish open tickets. The new Worker cannot open the old one's files, so a follow-up on an older ticket fails. Notebook pages stay.
2. In a checkout of this repository, run `make build` and put `bin/factory` on your PATH. Keep it there, and use server images of the same version.
3. Copy [compose.host-worker.yaml](../../deploy/compose/compose.host-worker.yaml) beside `compose.yaml` and add this line to `.env`:

   ```sh
   COMPOSE_FILE=compose.yaml:compose.host-worker.yaml
   ```

   With `COMPOSE_FILE` set, Docker no longer loads `compose.override.yaml` by itself. Add it to the end of the line if you use one.
4. Run `docker compose up -d`. This stops the old Worker and the model gateway, and lets programs outside the containers reach Factory at `127.0.0.1:18080`. `FACTORY_WORKER_PORT` changes the port.
5. In the same folder, as the user who owns `data` and `projects`, run `factory worker install`. If it prints a `loginctl enable-linger` command, ask an administrator to run it, so that the Worker starts without a login.
6. Activate the agents under **Users → Agents**. In the sandbox, Claude Code needs a key. Codex always does. Pi can use its own login. See [Keys for the service](agent-keys.md).

## Reinstall

Wait for jobs to finish. Run `factory worker install --compose-dir <folder>` again after changing PATH, agents, the secret or installation paths. This restarts the service. For a new version see [Upgrade a Worker](worker-upgrade.md).

| Setting | Effect |
| --- | --- |
| [Config](../reference/worker-config.md) | Edit `~/.config/factory/host-worker/worker.json`, not `remote-worker.json` of the container: your changes there do not carry over. Keeps edits except Compose address, folders, secret path, agent discovery and sandbox selection. Secret under `~/.local/state/factory/host-worker`; XDG overrides apply |
| Discovery | Saves PATH, adds or updates Claude Code, Codex, OpenCode and Pi, even removed profiles. Neither copies nor verifies login |
| `--no-sandbox` | Removes host confinement and includes Gemini CLI. Agents have your full account access |
| Uninstall | Leaves projects, logins and lingering intact |

## Check

```sh
factory worker status
```

It succeeds when the service runs and the server accepts its report. `--json` prints the same for a script. Otherwise read `journalctl --user -u factory-host-worker.service`.

## Back up

The Worker writes to the same folders and keeps files of open tickets in your home folder, so stop it too:

```sh
systemctl --user stop factory-host-worker.service
docker compose stop
(umask 077; sudo tar -czpf ~/factory-backup.tar.gz .env compose.yaml compose.host-worker.yaml data projects)
(umask 077; tar -czpf ~/factory-worker-backup.tar.gz -C ~ .local/state/factory .config/factory)
docker compose up -d
systemctl --user start factory-host-worker.service
```

Add other Compose files, folders you moved, and the files that `_FILE` settings name. If you set `XDG_STATE_HOME` or `XDG_CONFIG_HOME`, save `factory` from there instead. Both copies hold secrets, unencrypted: keep them private.

## Restore

1. Unpack the first file with `sudo tar -xzpf` in an empty folder and run `docker compose up -d`.
2. Unpack the second in your home folder, then run `factory worker install` in the first folder.
3. If you gave the service a token, [add it again](agent-keys.md).

## Switch back

Only one Worker may serve your projects and notebooks.

1. Finish open tickets.
2. Run `factory worker uninstall`.
3. Remove the `COMPOSE_FILE` line and run `docker compose up -d`.
