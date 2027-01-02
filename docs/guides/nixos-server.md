# Run Factory on NixOS

One NixOS machine runs the Controller, Caddy with the dashboard, PostgreSQL and a Pi Worker, without Docker. The Worker can also [run on another machine](nixos-worker.md).

**Agents run as `factory-worker`, without a sandbox unless you [turn one on](#sandbox).** Trust everyone who can submit work, and the repositories they use. Without a sandbox an agent can:

- read that user's projects, agent logins, Worker secret and model key, and every file that is readable by all users
- reach your network and services that listen only on this machine
- try passwords on the sign-in page, which can keep new browsers from signing in as `admin` for up to 15 minutes

The Controller, database and web server run as separate users.

## Install

You need a NixOS flake whose nixpkgs has `pkgs.pi-coding-agent`, and free TCP ports 80 and 443.

1. Add `inputs.factory.url = "github:leehosanganson/factory";` to the flake, and pass `specialArgs = { inherit inputs; };` to `nixpkgs.lib.nixosSystem`.
2. In a root shell, write the admin password, one line of 16 to 1024 bytes, then press Ctrl+D. Keep the file outside the Nix store and available at every start. The Controller refuses a file that does not belong to root with mode `0400` or `0600`.

```sh
(umask 077; cat > /etc/factory-admin)
```

3. Add this module to the machine's `modules`:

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

4. Make `hostName` resolve to the machine. It must be a lowercase DNS name, not `localhost` or an IP address.
5. Give Pi a provider key, such as `ANTHROPIC_API_KEY`, in the [Worker environment file](nix-worker.md#configure).
6. Run `sudo nixos-rebuild switch --flake .#your-machine`.
7. Open `https://factory.home.arpa/ui/` and sign in as `admin`. Changing the password file later does not reset the account.
8. On the Board, select **Use Pi**, which checks the program.

| TLS | Setup |
| --- | --- |
| Home network, `internalTLS = true` | As root, copy **only** `/var/lib/factory-ui/caddy/pki/authorities/local/root.crt` over a trusted connection and trust it on each client. Keep the key beside it private: it can sign certificates for any site |
| Public domain | Set `hostName` to the domain, leave out `internalTLS`, point public DNS at the machine and forward TCP ports 80 and 443. Caddy gets and renews the certificate |

`openFirewall = true` opens ports 80 and 443 on all interfaces.

## Change the Worker

| Change | Setting |
| --- | --- |
| Job time limit, default `30m` | `services.factory-worker.instances.local.settings.limits.job_timeout = "45m";` |
| Another Git checkout, writable by `factory-worker` | `services.factory-server.repositories.widget = "/srv/widget";` |

The name `local` is reserved for the first checkout. Worker state, with the `local` checkout and the projects folder, is in `/var/lib/factory-worker/local`.

### Sandbox

| Sandbox | Setting | Limits |
| --- | --- | --- |
| [Host sandbox](../reference/host-sandbox.md) | `services.factory-worker.instances.local.settings.host_sandbox.enabled = true;` | Confines files to the job, not the network |
| Docker | `settings.sandbox`, as in the [NixOS Worker example](../reference/docker-sandbox.md#worker-settings) | Needs a Docker host, an agent image and a model gateway. **Access to this machine's Docker socket is root access here** |

### Claude Code instead of Pi

Add this module, rebuild, put the Claude login in the [Worker environment file](nix-worker.md#configure), restart `factory-worker-local` and activate Claude Code in **Users**. `lib.mkForce` removes the Pi profile.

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

## Services and secrets

Startup errors are in `journalctl -u factory-controller -u factory-ui -u factory-worker-local -b`. Without a local Worker, leave `factory-worker-local` out of every command.

| Item | Rule |
| --- | --- |
| Controller | Listens on `127.0.0.1:997`; an nftables rule lets only `factory-ui` forward client addresses, also with the firewall off |
| Private work copies | Removed 7 days after the ticket closes. Set `FACTORY_WORK_COPY_DAYS`, 1 to 365, in the `factory-controller` service environment |
| PostgreSQL | Local socket with peer authentication, which must stay the NixOS default. If its first setup fails, fix the cause and run `sudo systemctl start postgresql-setup factory-controller factory-worker-local` |
| Own database | `services.factory-server.databaseURLFile`, a private file with the [PostgreSQL URL](../reference/server-storage.md#database) |
| Generated secrets | In `/var/lib/factory-secrets`, root only. Missing or empty files are not made again: [restore them](nixos-backup.md#restore) |

**Never discard `model-key-secret`:** saved AI keys and two-step sign-in depend on it.

To supply your own files, for example with agenix or sops-nix, set `apiKeyFile`, `modelKeySecretFile`, `workerSecretFile` or `operatorVerifierFile` under `services.factory-server` to absolute paths outside the Nix store. The formats are those of the [Kubernetes secrets](kubernetes.md#install). Root must be able to read them before the services start; restart the services after a change.

## Upgrade

1. [Back up](nixos-backup.md#back-up).
2. Run `nix flake update factory` in the system flake, review the lock file and rebuild. Keep the PostgreSQL major version fixed.
3. Run `systemctl is-active factory-ui factory-controller factory-worker-local postgresql`, sign in and check the Worker.

If a database change makes a rollback necessary, restore the old configuration and the matching backup together.
