# Run Factory on NixOS

One NixOS machine runs the Controller, Caddy with the dashboard, PostgreSQL and one Pi Worker. You need no Docker, image or separate frontend build. The flake builds Factory and serves the checked-in dashboard from the same revision.

**Agents run as `factory-worker`, without a sandbox.** They can read all that user's projects, agent logins and Worker secret, use the model key they receive and reach your network. Trust everyone who can submit work and the repositories they use. The Controller, database and web server have separate users. If you need a sandbox, configure `services.factory-worker.instances.local.settings.sandbox` as in the [NixOS Worker example](nix-worker.md#nixos-server). That requires a Docker host, agent image and model gateway. Giving the Worker access to this machine's Docker socket gives it root access here and defeats the separation.

## Install

Use a current NixOS flake with `pkgs.pi-coding-agent`. Add `inputs.factory.url = "github:leehosanganson/factory";` to the flake, or point it at a checkout that contains this module. With `inputs` in scope, add this module to the machine's `modules` list:

```nix
{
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

Make the name resolve to the machine's address on your home network. Put a strong password (16 to 1024 bytes, one line) in `/etc/factory-admin`, owned by root with mode `0400`. Use a file outside the Nix store, not `environment.etc.*.text`. Keep the file available on every start. Rebuild with your usual `sudo nixos-rebuild switch --flake .#your-machine`.

For this home example, copy **only** `/var/lib/factory-ui/caddy/pki/authorities/local/root.crt` over a trusted connection as root and install it as a trusted authority on each client. Keep its private key safe: the authority can sign certificates for other sites too. For a public domain, set `hostName` to that name and omit `internalTLS`. Point public DNS at the machine and forward TCP ports 80 and 443 to it. Caddy gets and renews a public certificate automatically. These ports must be free. Only `openFirewall = true` adds firewall rules, for these two TCP ports on all interfaces.

Open `https://factory.home.arpa/ui/` using your name. Sign in as `admin`. Factory creates this account before it starts listening, even on a private network. Changing the file later does not reset it. In **AI model settings**, connect Pi to a model and test and confirm it before requesting work. The Worker starts with a `local` Git repository and a projects folder in `/var/lib/factory-worker/local`.

## Services and secrets

The Controller listens on `127.0.0.1:997`. Caddy forwards browser requests there and the Worker connects directly. Use a machine with trusted local users: the Controller trusts the local proxy address for client addresses. Only the dashboard routes are public. Check `journalctl -u factory-controller -u factory-ui -u factory-worker-local -b` for startup errors.

PostgreSQL uses its local socket and checks the system user, with no database password. Keep NixOS's default peer authentication. To use your own database instead, set `services.factory-server.databaseURLFile` to a private file with the [PostgreSQL URL](rest-server-config.md). The module then leaves PostgreSQL to you.

On first start `factory-secrets` creates missing files under `/var/lib/factory-secrets` for root only. Systemd gives the Controller private copies and shares only the Worker secret with the Worker. Never discard the model key secret: saved AI keys and two-step sign-in depend on it.

To supply your own files instead, set `apiKeyFile`, `modelKeySecretFile`, `workerSecretFile` or `operatorVerifierFile` under `services.factory-server`. Use absolute paths as strings, for example `workerSecretFile = "/run/agenix/factory-worker";`. Supply the same formats as [Kubernetes](kubernetes.md#install): separate random keys and a verifier JSON file for `local-operator`. Have sops-nix or agenix make the files available to root before the services start. Restart the affected services after changing any file.

## Back up

For the example with local PostgreSQL, wait for jobs to finish. Run these commands in a root shell. Stop at any error. Use a new backup directory each time.

```sh
umask 077; mkdir /root/backup
systemctl stop factory-worker-local factory-controller factory-ui
su -s /bin/sh factory-controller -c "pg_dump -Fc factory-controller" > /root/backup/db.dump
tar -C /var/lib -czf /root/backup/state.tar.gz factory-controller factory-worker/local factory-secrets factory-ui
systemctl start factory-ui factory-controller factory-worker-local
```

If backup fails, restart with the last command and take a new backup after fixing the cause. Keep both files, the admin file, any other supplied secrets and your Nix configuration including `flake.lock` together in encrypted storage off the machine. Include any extra checkouts you configured. For an external database, use its backup and restore tools while Factory is stopped instead of the database commands here.

## Restore

Use the same configuration and version on the same machine. Restore supplied files first. These commands **replace the Factory database**. Take a separate backup of current data first. Use only a trusted archive. Start in a root shell with `/var/lib/factory-old` absent. If a step fails, leave Factory stopped and resolve the error before continuing.

```sh
systemctl stop factory-worker-local factory-controller factory-ui
cd /var/lib && mkdir -m 700 factory-old && mv factory-controller factory-worker/local factory-secrets factory-ui factory-old/
su -s /bin/sh postgres -c "pg_restore --clean --if-exists --create --exit-on-error -d postgres" < /root/backup/db.dump
tar -C /var/lib -xzf /root/backup/state.tar.gz
systemctl start factory-ui factory-controller factory-worker-local
```

Sign in, check the Worker and inspect your projects before removing the private `factory-old` directory.

## Upgrade

Back up first. In the system flake directory run `nix flake update factory`, review the new lock file and rebuild as for installation. Keep the PostgreSQL major version fixed unless you are also doing a separate database upgrade. Check `systemctl is-active factory-ui factory-controller factory-worker-local postgresql`, sign in and check the Worker. If a database change makes rollback necessary, restore the old configuration and matching backup together.
