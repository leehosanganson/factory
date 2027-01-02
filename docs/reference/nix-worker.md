# Nix Worker options

[Install a Worker](../guides/nix-worker.md) with `nixosModules.factory-worker` or `darwinModules.factory-worker`. Each instance runs `factory worker remote`.

## services.factory-worker

| Option | Default or constraint |
| --- | --- |
| `enable` | Off |
| `package` | Flake build for this host |
| `user`, `group` | `factory-worker`, created at defaults; instances share account privileges |
| Darwin `uid`, `gid` | 461 each. Both must be free: see `dscl . -list /Users UniqueID` and `dscl . -list /Groups PrimaryGroupID` |

Under `instances.<name>`:

| Option | Default or constraint |
| --- | --- |
| `settings` or `configFile` | Exactly one: [Worker JSON](worker-config.md) as Nix values or existing file. Evaluator checks [typed keys](../../nix/settings.nix), omits nulls; invalid values can still stop startup |
| `stateDir` | `/var/lib/factory-worker/<name>`, private absolute HOME with XDG `state`, `config`, `cache` |
| `environment` | Nonsecret variables only; Nix store is public |
| `environmentFiles` | Absolute paths outside the Nix store, like all secret files in `settings`. On a Mac `factory-worker` must be able to read them. `FACTORY_WORKER_API_TOKEN` is ignored. The module does not check a `configFile` |
| `extraPackages` | PATH additions to Bash and Git. Enabled sandbox in `settings` adds Docker client and SSH or bubblewrap |
| NixOS `supplementaryGroups`, `readWritePaths` | Empty lists. Writable state and configured checkout/project roots; supply roots manually with `configFile` |

## Isolation and restart

| Platform | Service |
| --- | --- |
| NixOS | `factory-worker-<name>.service`; restart on failure after 10s, umask 0077, strict system protection, read-only home, private devices and tmp, no capabilities or new privileges |
| Darwin | `org.nixos.factory-worker-<name>`, RunAtLoad and KeepAlive, 10s throttle. First start may precede 0700 state creation |

For [host confinement](host-sandbox.md) systemd must permit a new proc mount. With `configFile` add bubblewrap manually and force these serviceConfig values as the module does for typed settings:

```nix
ProtectKernelTunables = lib.mkForce false;
ProtectKernelLogs = lib.mkForce false;
ProtectHostname = lib.mkForce "private";
SystemCallFilter = lib.mkForce "~syslog:EPERM";
```

## Flake limits

- `packages.<system>`: `factory` (Go, embedded UI) and `dashboard` for x86_64-linux, aarch64-linux and aarch64-darwin; `overlays.default` adds `pkgs.factory`. Intel Mac unsupported; custom package with 26.05 and Go ≥1.26.12 untested.
- Linux checks evaluate Darwin only. VM tests use fake agents or models, not Docker. Linux [Go checks](../../nix/worker-go-checks.nix) add Go, coreutils and procps, not on Mac or in images.
- On dependency hash mismatch set the affected hash in [package](../../nix/package.nix) or [dashboard](../../nix/dashboard.nix) to `lib.fakeHash` and copy the expected hash from the build failure:

```sh
nix build .#factory
```
