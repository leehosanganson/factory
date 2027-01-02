# Add a computer

Connect another computer whose agents take tickets from your server. Connect only computers you trust: a Worker gets project files, model keys and the GitHub token of its jobs.

| Server | Worker options |
| --- | --- |
| Docker Compose | [Replace the container Worker on this Linux computer](docker-host-worker.md). No external Worker port by default |
| Kubernetes | Replace the cluster Worker. **Finish work and [back up](kubernetes-backup.md#back-up) first**: switching can delete its files. Nothing migrates automatically |
| NixOS | Replace the local Worker or add another |

## Another computer

Use an ordinary account with Git and at least one [supported agent](../../workers/README.md) on PATH.

1. Enable external Workers on [Kubernetes](kubernetes-worker.md) or [NixOS](nixos-worker.md).
2. For private TLS, [trust the root certificate](share-factory.md#trust-the-certificate) on the Worker or use the [certificate fingerprint](../reference/worker-keys.md) with join. For NixOS or nix-darwin, continue with the [Worker module](nix-worker.md) instead.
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

5. Run the `command` from the answer with `./bin/factory` in place of `factory`, and type the `code` when it asks. A script can send it as one line on stdin. **Keep the code secret**: the first computer that uses it joins. As an argument, other users and your shell history would see it.
6. On Linux install the user service. Elsewhere run the printed `worker remote` command:

```sh
./bin/factory worker install
```

7. Run `./bin/factory worker check`. It lists [everything that is missing](../reference/worker.md#check-a-computer), each with one step to repair it. Verify the computer and agent status in Compute. Set [agent keys](agent-keys.md) and assign a ticket. Joined computers stop a job after 5 minutes: raise `job_timeout` under `limits` in the config for longer work. Add later agents under [harness_profiles](../reference/agent-adapters.md) and restart. To revoke this key immediately remove the computer in Compute.

| Join result | Action |
| --- | --- |
| Success | Keep the private config in `~/.config/factory/host-worker/worker.json` (Mac: `~/Library/Application Support/factory/host-worker/worker.json`) and key in `~/.local/state/factory/host-worker/secret`. A running service reloads after rejoining |
| No connection or rejected certificate | Verify address and trust; for a replaced server or certificate uninstall first |
| Possibly registered | Run it again with the same code. If that has expired, make a new one and remove the unused computer in Compute |
| Invalid, used or expired code | Make another: a code works once, for 15 minutes. `Too many tries`: wait 15 minutes first |
| Already joined | No change unless revoked; then join again. Wait for concurrent joins. For conflicting setups move the config or run `factory worker uninstall` |

## On a Mac

There is no host sandbox. **Agents can read and change everything that the account can**, so make an account only for the Worker. Join stops until you accept that:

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

2. Securely copy `secrets/remote-worker-secret` from the Kubernetes overlay or `/var/lib/factory-secrets/remote-worker-secret` from NixOS (root only) to `~/.config/factory/remote/secret`, mode 0600. [Its holder can take jobs under any Worker ID except that of a joined computer](../reference/worker-keys.md).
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

4. Check the computer, start the Worker and verify it in Compute:

```sh
./bin/factory worker check --config "$HOME/.config/factory/remote/worker.json"
./bin/factory worker remote --config "$HOME/.config/factory/remote/worker.json"
```

Closing the terminal stops it. For unattended operation create a service with absolute paths. `remote Worker Controller rejected request` means a wrong address, a wrong secret, or a repository name that the server does not have.
