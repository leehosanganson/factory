# Add a computer

Only connect trusted computers: Workers receive project data and credentials.

| Server | Worker options |
| --- | --- |
| Docker Compose | [Replace the container Worker on this Linux computer](docker-host-worker.md). No external Worker port by default |
| Kubernetes | Replace the cluster Worker. **Finish work and [back up](../features/kubernetes.md#back-up) first**: switching can delete its files. Nothing migrates automatically |
| NixOS | Replace the local Worker or add another |

## Another computer

Use an ordinary account with Git and at least one [supported agent](../../workers/README.md) on PATH.

1. Enable external Workers on [Kubernetes](../features/kubernetes.md#run-the-worker-on-another-machine) or [NixOS](nixos-server.md#run-the-worker-on-another-machine).
2. For private TLS, [trust the root certificate](../features/compose-local-control-plane.md#trust-the-certificate) on the Worker or use the [certificate fingerprint](../reference/worker-keys.md) with join. For NixOS or nix-darwin, continue with the [Worker module](nix-worker.md) instead.
3. On Linux, [prepare the sandbox](host-sandbox.md). On a Mac, [check account access](#on-a-mac). Build with Go 1.26.12 or later:

```sh
git clone https://github.com/leehosanganson/factory.git
cd factory
go build -o bin/factory ./cmd/factory
```

4. After [upgrading all Controllers](../reference/worker-keys.md), as admin open **Settings → Compute → Add a computer**. Without the UI request a code using a private header file with the server API key:

```sh
curl --fail-with-body --request POST --header @/path/to/private/curl-headers https://factory.home.arpa/v1/worker-codes
```

5. Run the returned `command`, substituting `./bin/factory` for `factory`. Enter `code` separately at the prompt (scripts: one line on stdin). Other users can read command arguments.
6. On Linux install the user service; elsewhere run the printed `worker remote` command:

```sh
./bin/factory worker install
```

7. Verify the computer and agent status in Compute. Set [agent keys](agent-keys.md) and assign a ticket. Add later agents under [harness_profiles](../reference/agent-adapters.md) and restart. To revoke this key immediately remove the computer in Compute.

| Join result | Action |
| --- | --- |
| Success | Keep the private config in `~/.config/factory/host-worker/worker.json` (Mac: `~/Library/Application Support/factory/host-worker/worker.json`) and key in `~/.local/state/factory/host-worker/secret`. A running service reloads after rejoining |
| No connection or rejected certificate | Verify address and trust; for a replaced server or certificate uninstall first |
| Possibly registered | Retry with the same code; if expired, replace and remove unused registrations |
| Invalid, used or expired code | Request another (single use, 15 minutes). After too many attempts wait 15 minutes first |
| Already joined | No change unless revoked; then join again. Wait for concurrent joins. For conflicting setups move the config or run `factory worker uninstall` |

## On a Mac

No host sandbox. Use a dedicated account: agents can read and change everything it can. Without explicit consent join stops before consuming the code:

```sh
./bin/factory worker join https://factory.home.arpa --no-sandbox
```

## Manual configuration instead of joining

1. Create the local project:

```sh
mkdir -p ~/factory-work/projects ~/.config/factory/remote
git init --initial-branch=main ~/factory-work/local
git -C ~/factory-work/local -c user.name=Factory -c user.email=factory@localhost commit --allow-empty -m 'Initial commit'
```

2. Securely copy `secrets/remote-worker-secret` from the Kubernetes overlay or `/var/lib/factory-secrets/remote-worker-secret` from NixOS (root only) to `~/.config/factory/remote/secret`, mode 0600. Its holder can claim jobs and keys.
3. Save `~/.config/factory/remote/worker.json` with your paths, server and unique persistent ID. Remove `host_sandbox` on Mac.

```json
{
  "controller_base_url": "https://factory.home.arpa",
  "shared_secret_file": "/home/you/.config/factory/remote/secret",
  "worker_id": "office-computer",
  "host_sandbox": {"enabled": true},
  "repositories": {"local": "/home/you/factory-work/local"},
  "projects_folder": "/home/you/factory-work/projects",
  "harness_profiles": {
    "claude": {"adapter": "claude", "executable": "/home/you/.local/bin/claude", "repositories": ["local"]}
  },
  "limits": {"job_timeout": "30m", "harness_output_bytes": 1048576}
}
```

4. Start the Worker and verify as in step 7:

```sh
./bin/factory worker remote --config "$HOME/.config/factory/remote/worker.json"
```

Closing the terminal stops it. For unattended operation create a service with absolute paths. On Controller rejection check address, secret and repository names.
