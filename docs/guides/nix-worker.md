# Standalone Workers with Nix

The repository's `flake.nix` packages the `factory` CLI and provides modules that run [standalone HTTP Workers](../features/rest-worker.md#standalone-http-worker) (`factory worker remote --config <file>`) on machines you manage with Nix: a NixOS server through `nixosModules.factory-worker`, and a Mac (such as a Mac mini) through `darwinModules.factory-worker` for [nix-darwin](https://github.com/nix-darwin/nix-darwin). Kubernetes and Compose remain options; this page is for bare-metal hosts. The Worker is the only Factory process these modules install. The Controller runs elsewhere, and agents run in the Worker's [Docker sandbox](../roadmap/docker-sandbox-execution.md) or, on Linux, its [host sandbox](#agents-without-docker) when you enable one.

For the Controller, dashboard, PostgreSQL and a Worker together, see [Run Factory on NixOS](nixos-server.md). To connect a Worker here to that server, see [Run the Worker on another machine](nixos-server.md#run-the-worker-on-another-machine), or [the same for Kubernetes](../features/kubernetes.md#run-the-worker-on-another-machine).

## What the flake provides

- `packages.<system>.factory` for `x86_64-linux`, `aarch64-linux` and `aarch64-darwin` (Apple silicon). It is built like the release images: pure Go (`CGO_ENABLED=0`), with the version set to the flake's Git revision (`factory version`). It embeds the dashboard.
- `packages.<system>.dashboard`: the dashboard's built files, made from `frontend/` with the packages in its `pnpm-lock.yaml`. The NixOS server serves them.
- `nixosModules.factory-worker`: one systemd unit `factory-worker-<name>.service` per instance.
- `darwinModules.factory-worker`: one launchd daemon `org.nixos.factory-worker-<name>` per instance.
- `overlays.default`, which adds `pkgs.factory`.
- `checks`: the package build, an evaluation of both modules (including a nix-darwin system for `aarch64-darwin`, which needs no Mac), and NixOS VM tests of a Worker against a fake Controller, and of a Worker that finishes a job for a server on another machine.

## Add the flake input

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    factory = {
      url = "github:leehosanganson/factory";
      inputs.nixpkgs.follows = "nixpkgs";
      # Only when you also use nix-darwin:
      # inputs.nix-darwin.follows = "nix-darwin";
    };
  };
}
```

The package needs Go 1.26 from nixpkgs (`go_1_26`). If your nixpkgs does not have it, drop the `follows` line and use the flake's own nixpkgs pin.

## Options

Both modules share these options under `services.factory-worker`:

| Option | Meaning |
| --- | --- |
| `enable` | Turn the Workers on. |
| `package` | The `factory` package. Default: this flake's build for the host. |
| `user`, `group` | Service account, default `factory-worker`. It is created when left at the default. |
| `instances.<name>.settings` | The Worker JSON as Nix values; option names are the [JSON keys](../features/rest-worker.md#standalone-worker-configuration). Unknown keys fail evaluation, and unset optional keys are left out of the rendered file. |
| `instances.<name>.configFile` | Path of a JSON file you manage yourself, instead of `settings`. |
| `instances.<name>.stateDir` | Private state, default `/var/lib/factory-worker/<name>`. It is the Worker's `HOME`, and holds `XDG_STATE_HOME` (job worktrees, agent sessions), `XDG_CONFIG_HOME` and `XDG_CACHE_HOME`. |
| `instances.<name>.environment` | Extra variables, such as `DOCKER_HOST`. They are stored in the Nix store, so never put a secret here. |
| `instances.<name>.environmentFiles` | Files with `NAME=value` lines, such as `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN`, loaded at start. |
| `instances.<name>.extraPackages` | Packages on the Worker's `PATH`. `bash` and `git` are always there, the docker CLI is added when `settings.sandbox.enabled` is true, and bubblewrap when `settings.host_sandbox.enabled` is true. |

If a project check reports `command not found`, add the package that provides the missing program to that Worker's `extraPackages` list. Keep the packages already there. Edit the existing list rather than setting the option twice in the same file. For example, if the `main` Worker already has Go and reports `node: command not found`, add Node.js like this:

```nix
services.factory-worker.instances.main.extraPackages = [ pkgs.go pkgs.nodejs ];
```

Rebuild the Worker's system with `sudo nixos-rebuild switch` or `sudo darwin-rebuild switch`, then rerun the check.

Set `instances.<name>.settings.max_concurrent_jobs` to an integer from 1 to 8 for native agents. The default is 1, and a generic command must use 1. Allow processor time, memory and disk space for each build that can run at the same time.

NixOS adds `instances.<name>.supplementaryGroups` (for example `[ "docker" ]`) and `instances.<name>.readWritePaths`. nix-darwin adds `uid` and `gid` for the created account, default 461; pick free ones with `dscl . -list /Users UniqueID`.

Each instance needs its own `stateDir` and `worker_id`. Keep the `worker_id`: the next run of a ticket waits for the Worker [that has its files](../features/rest-worker.md). If you rename a Worker and keep its `stateDir`, list the old ID in `settings.former_worker_ids`. The Worker reads its config and secrets only at start, so restart the unit or daemon after you rotate a secret.

## NixOS server

```nix
{ config, inputs, ... }:
{
  imports = [ inputs.factory.nixosModules.factory-worker ];

  virtualisation.docker.enable = true;

  services.factory-worker = {
    enable = true;
    instances.main = {
      supplementaryGroups = [ "docker" ];
      environmentFiles = [ config.age.secrets.factory-worker-env.path ];
      settings = {
        controller_base_url = "https://factory.example.com";
        shared_secret_file = config.age.secrets.factory-worker-shared.path;
        worker_id = "homelab-nixos-1";
        repositories.widget = "/srv/factory/checkouts/widget";
        harness_profiles.claude = {
          adapter = "claude";
          executable = "/srv/factory/bin/claude";
          repositories = [ "widget" ];
        };
        sandbox = {
          enabled = true;
          image = "ghcr.io/example/factory-agent@sha256:<digest>";
          gateway = {
            admin_url = "http://127.0.0.1:8090";
            admin_secret_file = config.age.secrets.factory-gateway-admin.path;
            url = "http://factory-gateway:8080";
            container = "factory-gateway";
          };
        };
        limits = {
          job_timeout = "30m";
          harness_output_bytes = 1048576;
        };
      };
    };
  };
}
```

The unit runs as `factory-worker` with `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome=read-only`, `PrivateTmp`, `PrivateDevices`, no capabilities, `UMask=0077` and `Restart=on-failure`. It can write only its state directory, the `repositories` roots, the `projects_folder`, and `readWritePaths`. Give the account write access to each checkout yourself, for example with `systemd.tmpfiles` or `chown`. Membership in the `docker` group lets the Worker reach `/run/docker.sock`, which controls the Docker daemon and so the whole host; for a shared or public service, use a separate sandbox host through `DOCKER_HOST` instead. When the sandbox is enabled, the unit's `PATH` has `git`, the docker CLI and `ssh`, so an `ssh://` `DOCKER_HOST` works; add any other tool the Worker needs with `extraPackages`. Logs go to the journal: `journalctl -u factory-worker-main -f`.

### Agents without Docker

To run agents directly on a NixOS machine, but each confined to its own job, turn on the [host sandbox](../features/rest-worker.md#host-sandbox) instead of `sandbox`:

```nix
services.factory-worker.instances.main.settings.host_sandbox.enabled = true;
```

The agent cannot read the Worker's secret, other jobs or other projects, but it can reach your network. If it needs a folder outside the Nix store, add it to `host_sandbox.read_only`. Do not keep `shared_secret_file` or `environmentFiles` in `/etc`, which agents see.

The unit then runs without `ProtectKernelTunables` and `ProtectKernelLogs`, and with `ProtectHostname=private`: with the usual values, the kernel refuses the sandbox its own `/proc`. The Worker has no capabilities, so it still cannot change kernel settings or rename the machine, and `SystemCallFilter=~syslog:EPERM` still keeps it from the kernel log. With `configFile`, the module cannot see the setting, so set these four in `systemd.services.factory-worker-<name>.serviceConfig` with `lib.mkForce`, and add `pkgs.bubblewrap` to `extraPackages`.

### Go checks for this repository

On Linux, add this to the NixOS module for a Worker that checks Factory in the host sandbox. The module needs `inputs` and `pkgs` as arguments.

```nix
services.factory-worker.instances.main.extraPackages =
  import "${inputs.factory}/nix/worker-go-checks.nix" { inherit pkgs; };
```

This adds Go (`go_1_26`), `coreutils` for `sleep` and `procps` for `ps`. The Worker already supplies Bash and Git. To use your own `ps`, put its package first: `[ myProcps ] ++ (import "${inputs.factory}/nix/worker-go-checks.nix" { inherit pkgs; })`. Without the import, the Worker defaults stay unchanged. The list is empty on macOS and does not change Docker images.

From the Factory checkout, run `nix build -L .#checks.aarch64-linux.worker-go-checks` (use `x86_64-linux` on Intel or AMD). The check prints the path to `ps` and runs the detached crash and tidy tests without the host `PATH`. It does not run the full CI suite.

## Mac mini with nix-darwin

```nix
{ config, inputs, ... }:
{
  imports = [ inputs.factory.darwinModules.factory-worker ];

  services.factory-worker = {
    enable = true;
    instances.main = {
      environment.DOCKER_HOST = "ssh://sandbox@nixos-server.lan";
      environmentFiles = [ config.age.secrets.factory-worker-env.path ];
      settings = {
        controller_base_url = "https://factory.example.com";
        shared_secret_file = config.age.secrets.factory-worker-shared.path;
        worker_id = "homelab-mac-mini";
        repositories.widget = "/Users/Shared/factory/checkouts/widget";
        harness_profiles.claude = {
          adapter = "claude";
          executable = "/opt/homebrew/bin/claude";
          repositories = [ "widget" ];
        };
        limits = {
          job_timeout = "30m";
          harness_output_bytes = 1048576;
        };
      };
    };
  };
}
```

`darwin-rebuild switch` creates the hidden `factory-worker` account and group, creates the state directory with mode 0700 after the account exists, and loads the daemon with `RunAtLoad` and `KeepAlive`. launchd restarts it no more often than every 10 seconds, so the first start may fail once while the state directory is created. Output goes to `<stateDir>/logs/worker.log`, for example `/var/lib/factory-worker/main/logs/worker.log`. launchd has no environment-file setting, so the start script loads `environmentFiles` with the shell: keep each line a plain `NAME=value` without spaces or quotes, which reads the same under systemd and the shell. The account cannot read files in your home folder, so keep checkouts and harness executables somewhere it can reach and give it write access to the checkouts.

### Docker on macOS

The sandbox runs Linux containers, and macOS has no Docker daemon of its own. The Worker runs as `factory-worker`, not as you, so it cannot use a Docker Desktop or Colima socket inside your home folder. Choose one:

- A remote Linux Docker host, such as the NixOS server: set `DOCKER_HOST = "ssh://<user>@<host>"` and put a private SSH key and `known_hosts` for that host in `<stateDir>/.ssh` (the Worker's `HOME`), owned by `factory-worker`. macOS's `/usr/bin/ssh` is on the daemon's `PATH`. The sandbox's model gateway container must run on that host too.
- Docker over TCP with TLS: set `DOCKER_HOST = "tcp://<host>:2376"`, `DOCKER_TLS_VERIFY = "1"` and `DOCKER_CERT_PATH` to a directory the account owns. Never expose the Docker API without TLS client certificates.
- Colima or Docker Desktop on the Mac: run it so that its socket is reachable by `factory-worker` (for example Colima started by that account), then point `DOCKER_HOST` at `unix://<socket>`. Anyone who can use that socket controls the Docker VM. This setup has not been tested.

Without the sandbox, agents run directly as `factory-worker` on the Mac; see the warnings in [REST worker processes](../features/rest-worker.md).

## Secrets

Secret file settings (`shared_secret_file`, `client_key_file`, `provider.token_file`, `sandbox.gateway.admin_secret_file`) and `environmentFiles` take paths, never values, and both modules refuse paths in the Nix store, which every local user can read. Factory accepts a secret file that is either a regular file owned by the Worker account with mode 0400 or 0600 and reached without a symbolic link as its last component, or a file owned by root that no group or other user can write (see [secret files](../features/rest-server-config.md)). `client_key_file` is stricter: it must belong to the Worker account, and no part of its path may be a symbolic link.

With [agenix](https://github.com/ryantm/agenix), which also has a nix-darwin module:

```nix
age.secrets.factory-worker-shared = {
  file = ./secrets/factory-worker-shared.age;
  owner = "factory-worker";
  group = "factory-worker";
  mode = "0400";
};
```

agenix decrypts to `/run/agenix/<name>`. The `/run/agenix` directory is a link to the current generation, but the secret itself is a regular file, so the owner rule holds. Do not set a custom `path`: agenix then links that path to the secret, and Factory refuses a link to a file owned by `factory-worker`.

With [sops-nix](https://github.com/Mic92/sops-nix):

```nix
sops.secrets."factory-worker/shared" = {
  owner = "factory-worker";
  mode = "0400";
  restartUnits = [ "factory-worker-main.service" ];
};
```

and `shared_secret_file = config.sops.secrets."factory-worker/shared".path;`. As with agenix, leave `path` unset so the file is not reached through a link. `restartUnits` applies on NixOS; on a Mac, restart the daemon with `sudo launchctl kickstart -k system/org.nixos.factory-worker-main`.

Keep the Controller's copy of the shared secret identical, and the secret at 32 to 4096 bytes. Factory does not check the `environmentFiles` itself (systemd or the start script reads them), but they hold model keys and tokens, so store them the same way. On NixOS, systemd reads them before dropping privileges, so they may be owned by root or `factory-worker` with mode 0400. On nix-darwin, the start script reads them as `factory-worker`, so they must be owned by `factory-worker` with mode 0400; a root-owned file stops the Worker from starting.

## Upgrading

Update the input and switch:

```sh
nix flake update factory
sudo nixos-rebuild switch      # NixOS
sudo darwin-rebuild switch     # nix-darwin
```

The unit or daemon restarts with the new binary. A job running at that moment is interrupted and is not replayed automatically (see the recovery limits in [REST worker processes](../features/rest-worker.md)), so upgrade between jobs. Check the version with `factory version` from `nix run github:leehosanganson/factory -- version`, or in the Worker's log. Keep Controller and Workers on compatible releases; newer Workers fall back for Controllers that reject new claim fields, as described in [REST worker processes](../features/rest-worker.md).

## Limits

- The NixOS VM tests use a fake agent or a fake model, and do not run the Docker sandbox.
- The nix-darwin module is evaluated in CI on Linux, not run on a Mac.
- Intel Macs (`x86_64-darwin`) have no package output, because nixpkgs 26.11 dropped that platform. On an Intel Mac with a nixpkgs 26.05 darwin pin, set `services.factory-worker.package` to `pkgs.callPackage "${inputs.factory}/nix/package.nix" { buildGoModule = pkgs.buildGoModule.override { go = pkgs.go_1_26; }; }`, which needs Go 1.26.12 or later in that pin. This has not been tried.
- `settings` checks key names and simple types; the Worker still validates values (URLs, paths, durations, adapters) when it starts, and a bad value stops the unit with an error in the log.
- `packages` has a fixed `vendorHash`. When `go.mod` or `go.sum` changes, the Nix CI job fails until the hash in `nix/package.nix` is updated: set it to `lib.fakeHash`, run `nix build .#factory`, and copy the hash from the error. The same holds for `hash` in `nix/dashboard.nix` when `frontend/pnpm-lock.yaml` changes.
