# Run the server with systemd

Keep one Factory server running on a Linux computer. First [run a server from the binary](rest-server.md) once by hand. On NixOS, use the [NixOS module](nixos-server.md) instead.

Agents get all rights of the `factory` account. Give it no `sudo` and no personal files. This unit is not a sandbox.

## Install

1. Create the account, the folders and the binary:

   ```sh
   sudo install -o root -g root -m 0755 bin/factory /usr/local/bin/factory
   sudo useradd --system --home-dir /var/lib/factory --create-home --shell /usr/sbin/nologin factory
   sudo install -d -o factory -g factory -m 0750 /srv/factory
   sudo install -d -o factory -g factory -m 0700 /var/lib/factory/state /var/lib/factory/state/server /var/lib/factory/secrets
   sudo install -d -o root -g factory -m 0750 /etc/factory
   ```

2. Put the repositories below `/srv/factory` and the keys in `/var/lib/factory/secrets`, owned by `factory`. Keys have mode `0600`.
3. Write `/etc/factory/server.json` from the [example](../reference/server-config.md#example), with owner `root:factory` and mode `0640`.
4. Install and sign in the agent program as `factory`.
5. Write `/etc/systemd/system/factory.service`:

   ```ini
   [Unit]
   Description=Factory server
   Wants=network-online.target
   After=network-online.target
   StartLimitIntervalSec=5min
   StartLimitBurst=3

   [Service]
   Type=simple
   User=factory
   Group=factory
   WorkingDirectory=/srv/factory
   Environment=XDG_STATE_HOME=/var/lib/factory/state
   UMask=0077
   ExecStart=/usr/local/bin/factory server --config /etc/factory/server.json
   Restart=on-failure
   RestartSec=5s
   KillSignal=SIGTERM
   TimeoutStopSec=20s

   [Install]
   WantedBy=multi-user.target
   ```

6. Check the configuration, then start:

   ```sh
   sudo -u factory env XDG_STATE_HOME=/var/lib/factory/state /usr/local/bin/factory server doctor --config /etc/factory/server.json
   sudo systemctl daemon-reload
   sudo systemctl enable --now factory
   ```

## Check

```sh
systemctl status factory
curl --fail http://127.0.0.1:8080/healthz
curl --fail http://127.0.0.1:8080/readyz
```

Both requests answer 200. The port has no TLS: put a proxy with TLS in front before you open it to a network.

## Operate

| Task | Do |
| --- | --- |
| Read the log | `sudo journalctl -u factory` |
| Apply a changed configuration or key | `sudo systemctl restart factory` |
| Start again after three failures in five minutes | Correct the cause, then `sudo systemctl reset-failed factory` and start |
| Back up | [Back up a SQLite server](sqlite-backup.md) |
| Upgrade | Back up, stop, replace the binary, start, check `/readyz`. [There is no way back without the backup](../reference/server-storage.md#upgrade). |

A stop waits up to 20 seconds. Jobs that still run then become [interrupted work](interrupted-work.md), and queued jobs go on after the start. Stop when `running` is 0 to avoid this.

Run only one server on one SQLite database.
