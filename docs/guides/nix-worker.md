# Run a Worker with Nix

For a complete server use [Factory on NixOS](nixos-server.md). For a standalone Worker follow [server access and trust](add-a-computer.md#another-computer) first.

## Configure

1. Add this input. Use Factory's own pin instead of following nixpkgs if yours lacks `go_1_26`.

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

2. Import the [module](../reference/nix-worker.md). Give its account write access to checkouts and access to executables outside your home. Give each instance a separate state directory and stable ID: follow-ups need the same files. On rename retain state and list previous IDs in `former_worker_ids`.

```nix
{ inputs, ... }: {
  imports = [ inputs.factory.nixosModules.factory-worker ];
  services.factory-worker = {
    enable = true;
    instances.main.settings = {
      controller_base_url = "https://factory.example.com";
      shared_secret_file = "/run/secrets/factory-worker";
      worker_id = "build-linux";
      repositories.widget = "/srv/factory/widget";
      harness_profiles.claude = {
        adapter = "claude";
        executable = "/srv/factory/bin/claude";
        repositories = [ "widget" ];
      };
      host_sandbox.enabled = true;
      limits = { job_timeout = "30m"; harness_output_bytes = 1048576; };
    };
  };
}
```

3. On Mac substitute `darwinModules` for `nixosModules` and remove `host_sandbox`. Without [Docker confinement](../reference/docker-sandbox.md) agents have full service account access. Setting `DOCKER_HOST` alone does **not** enable isolation.
4. Install [secrets](../reference/worker-keys.md) outside the Nix store and outside `/etc` (visible to host-sandbox agents). Use agenix or sops-nix defaults without custom symlink paths, owner `factory-worker`, mode 0400. Match the Controller shared secret. Use real paths throughout for client private keys.
5. For local model credentials use `instances.main.environmentFiles`, also private. On NixOS systemd can read root-owned files. On Mac the service account sources them as shell code: trust the writer, allow that account to read and use plain `NAME=value` lines without spaces, quotes or shell metacharacters.

## Docker access

Anyone with socket access controls the daemon host or VM. Prefer a separate Linux host running both Docker and the gateway. Set connection variables in `instances.main.environment`.

| Connection | Settings |
| --- | --- |
| SSH | `DOCKER_HOST = "ssh://user@host"`; private key and known_hosts in service-owned `<stateDir>/.ssh` |
| TCP | `DOCKER_HOST = "tcp://host:2376"`, `DOCKER_TLS_VERIFY = "1"` and private `DOCKER_CERT_PATH`. Never expose without mutual TLS |
| Local | NixOS: enable Docker and add `"docker"` to `supplementaryGroups`. Darwin: `unix://<socket>` accessible to service account, not your private Desktop or Colima socket (untested) |

## Start and upgrade

1. Drain jobs before switching: interrupted jobs do not replay. Keep versions compatible. For upgrades update the input first:

```sh
nix flake update factory
```

2. Switch and check for a connected Worker in Compute. Restart after secret changes (or set sops-nix `restartUnits` on NixOS).

```sh
# Linux
sudo nixos-rebuild switch
journalctl -u factory-worker-main -f
# Mac
sudo darwin-rebuild switch
sudo launchctl kickstart -k system/org.nixos.factory-worker-main
```

3. Check startup errors in the journal or `<stateDir>/logs/worker.log` on Mac. For missing tools extend `extraPackages` and rebuild. For Factory checks on Linux use:

```nix
services.factory-worker.instances.main.extraPackages =
  import "${inputs.factory}/nix/worker-go-checks.nix" { inherit pkgs; };
```
