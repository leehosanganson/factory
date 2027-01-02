# Run Factory on NixOS

One NixOS machine runs the Controller, Caddy with the dashboard, PostgreSQL and one Pi Worker. The Worker can also [run on another machine](#run-the-worker-on-another-machine). You need no Docker, image or separate frontend build. The flake builds Factory and its dashboard from the same revision.

**Agents run as `factory-worker`, without a sandbox unless you turn one on.** Without it, they can read all that user's projects, agent logins and Worker secret, use the model key they receive and reach your network. They can also read files that everyone on the machine may read and reach services that listen only on this machine. They can also try passwords on the sign-in page. Factory slows wrong attempts, which can keep a new browser from signing in as `admin` for up to 15 minutes. Trust everyone who can submit work and the repositories they use. The Controller, database and web server have separate users. To confine each agent to its own job, set `services.factory-worker.instances.local.settings.host_sandbox.enabled = true;` (see [what it hides](../reference/host-sandbox.md)). It does not limit the network. For a Docker sandbox, configure `settings.sandbox` there with the [Docker sandbox settings](../reference/docker-sandbox.md#worker-settings). That requires a Docker host, agent image and model gateway. Giving the Worker access to this machine's Docker socket gives it root access here and defeats the separation.

## Install

Use a current NixOS flake with `pkgs.pi-coding-agent`. Add `inputs.factory.url = "github:leehosanganson/factory";` to the flake, or point it at a checkout that contains this module. Pass `specialArgs = { inherit inputs; };` to `nixpkgs.lib.nixosSystem`, then add this module to the machine's `modules` list:

```nix
{ inputs, ... }: {
  imports = [ inputs.factory.nixosModules.factory-server ];
  services.factory-server = {
    enable = true;
    hostName = "factory.home.arpa";
    internalTLS = true;
    adminPasswordFile = "/etc/factory-admin";
    openFirewall = true;
  };
}
```

Use a lowercase DNS name, not `localhost` or an IP address. Make the name resolve to the machine's address on your home network. Put a strong password (16 to 1024 bytes, one line) in `/etc/factory-admin`, owned by root with mode `0400`. In a root shell, `(umask 077; cat > /etc/factory-admin)` creates it: type the password, press Enter, then Ctrl+D. It must not be readable by others. The Controller refuses to start unless the file belongs to root and has mode `0400` or `0600`. Use a file outside the Nix store, not `environment.etc.*.text`. Keep the file available on every start. Rebuild with your usual `sudo nixos-rebuild switch --flake .#your-machine`.

For this home example, copy **only** `/var/lib/factory-ui/caddy/pki/authorities/local/root.crt` over a trusted connection as root and install it as a trusted authority on each client. Keep its private key safe: the authority can sign certificates for other sites too. For a public domain, set `hostName` to that name and omit `internalTLS`. Point public DNS at the machine and forward TCP ports 80 and 443 to it. Caddy gets and renews a public certificate automatically. These ports must be free. Only `openFirewall = true` opens these two TCP ports on all interfaces.

Open `https://factory.home.arpa/ui/` using your name. Sign in as `admin`. Factory creates this account before it starts listening, even on a private network. Changing the file later does not reset it. For Pi, supply a provider key (for example `ANTHROPIC_API_KEY`) through the [Worker environment file](nix-worker.md#configure) and restart `factory-worker-local`. On the Board, select **Use Pi** to check the program before requesting work. The Worker starts with a `local` Git repository and a projects folder in `/var/lib/factory-worker/local`.

## Change the Worker

Jobs have a 30-minute limit. To change it, set `services.factory-worker.instances.local.settings.limits.job_timeout = "45m";`. To add a second Git checkout, make it writable by `factory-worker` and set `services.factory-server.repositories.widget = "/srv/widget";`. This adds `widget` alongside `local` on the Controller, Worker and Pi profile.

The Worker runs the Pi agent by default. To replace Pi with Claude Code, add this module to the same list. It allows the Claude Code package, which NixOS blocks by default because its licence is not free, and `lib.mkForce` removes the Pi profile. After rebuilding, supply the Claude login through the [Worker environment file](nix-worker.md#configure), restart the Worker and activate Claude Code in **Users**.

```nix
{ config, lib, pkgs, ... }: {
  nixpkgs.config.allowUnfreePredicate = pkg: lib.getName pkg == "claude-code";
  services.factory-worker.instances.local.settings.harness_profiles = lib.mkForce {
    claude = {
      adapter = "claude";
      executable = lib.getExe pkgs.claude-code;
      repositories = builtins.attrNames config.services.factory-worker.instances.local.settings.repositories;
    };
  };
}
```

## Run the Worker on another machine

Add this to the server. Agents then run on the other machine only, and this one needs no Pi. Leave out `localWorker.enable = false` to keep a Worker here too.

```nix
services.factory-server = {
  localWorker.enable = false;
  remoteWorkers.enable = true;
};
```

This opens `/v1/worker/` on the same HTTPS address, for private networks only. To change who may connect, set `remoteWorkers.allowedAddresses`, for example `[ "192.168.1.20" ]`. Caddy goes by the address of the connection, not by headers, so a proxy or router that replaces that address defeats the list. The Worker secret is always required. Anyone who has it can take jobs and receives the keys that go with them.

On the other machine, follow these steps if its Worker comes from the Nix module, on NixOS or a Mac. On any other Linux computer or Mac, do only steps 1 and 2, then go on with step 3 of [Another computer](add-a-computer.md#another-computer). A Worker that you start by hand keeps its secret in another place, and has no `factory-worker` user.

1. Make sure `factory.home.arpa` leads to the server.
2. With `internalTLS`, trust the server's `root.crt` (see [Install](#install)). There is no Worker setting for it: the Worker uses the system's list. On NixOS, set `security.pki.certificateFiles = [ ./root.crt ];`. On a Mac, run `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain root.crt`. The nix-darwin option of the same name does not reach the Worker.
3. Set up a [NixOS or Mac Worker](nix-worker.md) with `controller_base_url = "https://factory.home.arpa";`, `shared_secret_file = "/var/lib/factory-worker-secret/shared";` and a `worker_id` of its own.
4. Copy the secret there with the first command below, then restart the Worker. If you use `workerSecretFile`, give both machines the same secret with agenix or sops-nix instead.

```sh
ssh root@factory.home.arpa cat /var/lib/factory-secrets/remote-worker-secret | sudo sh -c '
  umask 077
  mkdir -p -m 755 /var/lib/factory-worker-secret
  cat > /var/lib/factory-worker-secret/shared
  chown factory-worker /var/lib/factory-worker-secret/shared'
```

On NixOS, restart the Worker like this. systemd stops trying after five quick failures, such as a start without the secret, and refuses a plain restart until the count is cleared.

```sh
sudo systemctl reset-failed factory-worker-main
sudo systemctl restart factory-worker-main
```

The Worker may list only repositories that the server knows: `local`, and the names in `services.factory-server.repositories`. Make each checkout yourself. `local` and the projects folder are then the ones on the other machine. Nothing is copied from `/var/lib/factory-worker/local`, and a ticket that started on one machine cannot continue on another. While no Worker is connected, queued jobs wait and, after about 15 seconds, new ones are refused.

If the Worker stops with `remote Worker Controller rejected request`, check its address, its secret and its repository names. Then restart it with the commands above.

## Services and secrets

The Controller removes private copies of work 7 days after the ticket closes. Reopening it resets the clock. Set `work_copy_days` in the server JSON or set `FACTORY_WORK_COPY_DAYS` in the Controller systemd service environment and restart it. The environment takes precedence. Use an integer from 1 to 365. Ordinary downloads and project branches are not removed.

The Controller listens on `127.0.0.1:997`. Caddy forwards browser requests there and the Worker connects directly. The Controller trusts forwarded client addresses only from `127.0.0.2`. A local nftables rule reserves that route for `factory-ui`, even with the host firewall off. Only the dashboard routes are public, and the Worker routes if you turn on [remote Workers](#run-the-worker-on-another-machine). Check `journalctl -u factory-controller -u factory-ui -u factory-worker-local -b` for startup errors. Without a local Worker, leave `factory-worker-local` out of every command on this page.

PostgreSQL uses its local socket and checks the system user, with no database password. Keep NixOS's default peer authentication. If PostgreSQL setup fails at first start, fix the cause and run `sudo systemctl start postgresql-setup factory-controller factory-worker-local`. To use your own database instead, set `services.factory-server.databaseURLFile` to a private file with the [PostgreSQL URL](../reference/server-storage.md#database). The module then leaves PostgreSQL to you.

On first start `factory-secrets` creates missing files under `/var/lib/factory-secrets` for root only. After initialization it refuses to replace missing or empty files. Restore them from backup. Systemd gives the Controller private copies and shares only the Worker secret with the Worker. Never discard the model key secret: saved AI keys and two-step sign-in depend on it.

To supply your own files instead, set `apiKeyFile`, `modelKeySecretFile`, `workerSecretFile` or `operatorVerifierFile` under `services.factory-server`. Use absolute paths as strings, for example `workerSecretFile = "/run/agenix/factory-worker";`. Supply the same formats as [Kubernetes](../features/kubernetes.md#install): separate random keys and a verifier JSON file for `local-operator`. Have sops-nix or agenix make the files available to root before the services start. Restart the affected services after changing any file.

## Back up

For the example with local PostgreSQL and generated secrets, wait for jobs to finish. Run this block in a root Bash shell. Use a new backup directory each time. Without a local Worker, also remove `factory-worker/local` from both blocks and back up the Worker's folder on its own machine.

```sh
(
  set -eu
  umask 077
  mkdir /root/backup
  cd /root/backup
  systemctl stop factory-worker-local factory-controller factory-ui
  su -s /bin/sh factory-controller -c 'pg_dump -Fc factory-controller' > db.dump
  tar -C /var/lib -czf state.tar.gz factory-controller factory-worker/local factory-secrets factory-ui
  gzip -t state.tar.gz
  pg_restore -l db.dump >/dev/null
  sha256sum db.dump state.tar.gz > SHA256SUMS
  systemctl start factory-ui factory-controller factory-worker-local
)
```

If backup fails, fix the cause, restart with the last command and take a new backup. Keep the whole directory, the admin file, any supplied secrets and your Nix configuration including `flake.lock` together in encrypted storage off the machine. Include extra checkouts outside Worker state separately. For an external database, use its backup and restore tools while Factory is stopped instead of the database commands here.

## Restore

This replaces the database and files. Use the same machine, version and configuration. Restore the admin file first. Use only a trusted backup. Before the first attempt, use the backup block above with `/root/original` instead of `/root/backup` to set aside the current database and files. Keep everyone off Factory until you finish. You need space for another copy on the same filesystem under `/var/lib`.

```sh
(
  set -eu
  umask 077
  cd /root/backup
  sha256sum -c SHA256SUMS
  gzip -t state.tar.gz
  pg_restore -l db.dump >/dev/null
  stage=$(mktemp -d /var/lib/factory-restore.XXXXXXXX)
  trap 'rm -rf "$stage"' EXIT
  tar -C "$stage" -xzpf state.tar.gz
  for key in api-key model-key-secret remote-worker-secret operator-verifier.json; do
    test -s "$stage/factory-secrets/$key"
  done
  systemctl stop factory-worker-local factory-controller factory-ui factory-secrets
  su -s /bin/sh postgres -c 'pg_restore --clean --if-exists --create --exit-on-error -d postgres' < db.dump
  for dir in factory-controller factory-worker/local factory-secrets factory-ui; do
    mv --exchange -T "$stage/$dir" "/var/lib/$dir"
  done
  systemctl start factory-ui factory-controller factory-worker-local
)
```

If a step fails, fix the cause and run the entire restore block again. Do not repeat the backup step. Each directory swap is atomic: the secrets directory never disappears. To go back, run the restore block with `/root/original` instead of `/root/backup`. Sign in, check the Worker and inspect your projects before deleting the original backup. If you supply your own secrets, restore those files separately and remove their names from the key check.

## Upgrade

Back up first. In the system flake directory run `nix flake update factory`, review the new lock file and rebuild as for installation. Keep the PostgreSQL major version fixed unless you are also doing a separate database upgrade. Check `systemctl is-active factory-ui factory-controller factory-worker-local postgresql`, sign in and check the Worker. If a database change makes rollback necessary, restore the old configuration and matching backup together.
