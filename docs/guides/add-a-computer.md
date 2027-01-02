# Add a computer

A computer that runs agents for your server is a **Worker**. Agents use the files, programs and network of that computer, so add only computers you trust. Your [server](../features/start.md) already runs agents. Use this page to add another place.

| Your server | What you can add |
| --- | --- |
| [Docker](../features/start.md#docker) | [The same Linux computer](#this-linux-computer), outside the containers and instead of the Worker in them. Another computer cannot connect yet: the ready-made files have no way in for it |
| [Kubernetes](../features/start.md#kubernetes) | [Another computer](#another-computer), instead of the Worker in the cluster |
| [NixOS](../features/start.md#nixos) | [Another computer](#another-computer), instead of the Worker on the server or beside it |

[Workers](../../workers/README.md) compares them: the system, the sandbox, the agents and the tools of each, and what an agent can reach there. Every setting is in the [Worker reference](../features/rest-worker.md).

## Another computer

It must be a Linux computer or a Mac with `git` and at least one agent, such as Claude Code, Codex, OpenCode or Pi. Linux can confine each agent to its own job. A Mac cannot.

**With NixOS or nix-darwin**, do steps 1 and 2, then let the [Worker module](nix-worker.md) do the rest. It also keeps the Worker running after a restart. On any other system, follow the steps as your ordinary user, not as root.

1. **Let the computer in.** Change the server as described for [Kubernetes](../features/kubernetes.md#run-the-worker-on-another-machine) or [NixOS](nixos-server.md#run-the-worker-on-another-machine). If a Worker already runs in your cluster, finish its work and [make a backup](../features/kubernetes.md#back-up) first: this change can delete it with its files, and nothing moves to the new computer by itself.
2. **Trust the server.** With a public certificate there is nothing to do. If the server signs its own, such as NixOS with `internalTLS`, install its root certificate in the system list of the new computer. The [NixOS guide](nixos-server.md#run-the-worker-on-another-machine) says which file it is and how to do it on NixOS and a Mac. For other Linux systems, see [Trust the certificate](../features/compose-local-control-plane.md#trust-the-certificate).
3. **Build Factory.** There is no download yet. You need `git` and Go 1.26.12 or later. This makes the program without the web app, which a Worker does not use:

```sh
git clone https://github.com/leehosanganson/factory.git
cd factory
go build -o bin/factory ./cmd/factory
```

4. **Join**, or go on with step 5 to write the settings yourself. After you update [every server process](../features/rest-worker.md#a-key-for-each-computer), sign in as an admin at an address the new computer can reach. Open **Settings → Compute → Add a computer**. Copy the command to the new computer. If you built Factory in step 3, replace `factory` at the start with `./bin/factory`. On a Mac, read [On a Mac](#on-a-mac) first. Run it, then copy the code separately when it asks. Other accounts can read a command line. The code works once, for 15 minutes. If it expires, select **Get new code**.

Keep the window open. It names the computer by itself. Once you start the Worker, it shows which agents are ready and what the others need. To disconnect just this computer, open its page and confirm **Remove computer**. Its key stops working immediately.

Without the web app, an admin can ask the server with the key of `api_key_file`. The key here is in a private file that `curl` reads, so that it is not in the command:

```sh
curl --fail-with-body --request POST --header @/path/to/private/curl-headers https://factory.home.arpa/v1/worker-codes
```

The answer has a `command` and a `code`, such as `K7QM-2XPD-9HTV`. Run the command on the new computer, with the program you built, and type or paste the code when it asks. It does not show. The code works once, within 15 minutes:

```sh
./bin/factory worker join https://factory.home.arpa
```

A script can send the code as one line of standard input. [A code in the command itself](../features/rest-worker.md#a-key-for-each-computer) works too, but other accounts of that computer can read it.

The computer gets a key of its own, so you do not copy the Worker secret. The command writes `~/.config/factory/host-worker/worker.json`, on a Mac `~/Library/Application Support/factory/host-worker/worker.json`, and the key in `~/.local/state/factory/host-worker/secret`, both only for your account. It says which agents it found and what each of them needs. On Linux it checks the host sandbox first. [Turn it on](#turn-on-the-host-sandbox), or add `--no-sandbox` to let agents read and change everything your account can. See [On a Mac](#on-a-mac).

Then start the Worker. On Linux, `./bin/factory worker install` also starts it after every restart. Elsewhere, run the `worker remote` line that the command printed, with `./bin/factory` at the start if you built Factory in step 3. A service that already runs when you join again takes the new key and goes on by itself, and the command says so. Steps 5 and 6 are not for you. An agent that you install later needs its own entry under `harness_profiles` in `worker.json`, and a restart of the Worker.

| It says | What to do |
| --- | --- |
| The address does not answer | Check the address in the line, and that this computer can reach the server |
| The certificate was refused | Do step 2, or let the [server name its certificate](../features/rest-worker.md#a-key-for-each-computer) |
| The server may have added this computer already | The server took too long or was away, also after some more tries. Run the same line again with the same code while that works. After that, make a new one, and remove the computer that was never used from the list |
| The code is wrong, was already used, or is older than 15 minutes | Make a new one |
| There were too many wrong codes | Wait 15 minutes, then make a new one |
| Another `factory worker join` is running | Wait until it is done |
| This computer already has another Worker setup | It changes nothing of yours. Run `factory worker uninstall`, or move the file away |
| This computer already joined | Nothing is changed. If an admin removed the computer, it joins again and gets a new key. If the server is gone or has a new certificate, run `factory worker uninstall` first, also on a Mac |

5. **Make the folders and the settings.** These commands make a first project, `local`, and a folder for the others:

```sh
mkdir -p ~/factory-work/projects ~/.config/factory/remote
git init --initial-branch=main ~/factory-work/local
git -C ~/factory-work/local -c user.name=Factory -c user.email=factory@localhost commit --allow-empty -m 'Initial commit'
```

Copy the Worker secret from the server to `~/.config/factory/remote/secret` over a safe connection, such as `scp`, and run `chmod 600` on it. With Kubernetes it is `secrets/remote-worker-secret` in your overlay folder. With NixOS it is `/var/lib/factory-secrets/remote-worker-secret`, which only root can read. Whoever has this secret can take work and the keys that go with it.

Then save this as `~/.config/factory/remote/worker.json`. Change the address, every `/home/you`, and the path of the agent, which `command -v claude` prints. Give each computer its own `worker_id` and keep it. On a Mac, remove the `host_sandbox` line. On Linux, [turn on the host sandbox](#turn-on-the-host-sandbox) first.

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

6. **Start it**, from the folder where you built Factory:

```sh
./bin/factory worker remote --config "$HOME/.config/factory/remote/worker.json"
```

The computer appears in **Settings → Compute**. Open its agent under **Users → Agents** and give it a key under **Model**. In the host sandbox, Claude Code cannot use the sign-in of your own account. Then assign the agent a ticket.

The Worker stops when you close the terminal. Outside Nix there is no ready-made service for settings that you wrote yourself, so make one with your system's own tools, such as systemd. The command to run is the one above, with full paths.

If the Worker stops with `remote Worker Controller rejected request`, check its address, its secret and its repository names. For another agent, use its [adapter](../features/rest-worker.md#standalone-worker-configuration).

## This Linux computer

Agents then run directly on the computer of your [Docker server](../features/start.md#docker), where they can use the programs you installed. Follow the steps in [Run agents on this Linux computer](../features/docker-compose.md#run-agents-on-this-linux-computer). They switch the server over and end with `factory worker install [--compose-dir <folder>]`. Build the program with `make build` for now.

The command checks which agents are on PATH, not whether you are signed in. It runs Claude Code, Codex, OpenCode and Pi in the host sandbox by default. Gemini CLI is skipped there. Only `--no-sandbox` includes Gemini and lets agents read and change everything your account can. The installer never copies an agent login.

Run install again after moving Factory, adding agents, changing the Worker secret or moving the program folders on your PATH, because the service keeps the PATH you installed with. That restarts the Worker, so wait until no job is running. It keeps the Compose Worker ID, asks Docker Compose for the port and folders, and saves its config in `~/.config/factory/host-worker/worker.json` and its secret in `~/.local/state/factory/host-worker`, or in your XDG folders. You can edit the config, for example to add `read_only` folders or a longer `job_timeout`, and then run install again. Install keeps your changes, except the server address, the folders of the Compose server and the path of each agent. It adds every supported agent it finds on PATH, also one you took out. `--no-sandbox` also drops `host_sandbox`. `factory worker status [--json]` succeeds only when the service is active, the Controller recently accepted its agent report and still accepts its secret. Read the log with `journalctl --user -u factory-host-worker.service`. `factory worker uninstall` leaves projects, logins and lingering alone.

### Keys for the service

The service does not see keys from your shell. For an original agent with **Model** under **Users → Agents**, you can save a key there. When its check fails because there is no login that works, **Use an API key** opens the same form. To use a token from this computer, such as the one `claude setup-token` makes, put it in a file that only you can read, for example `~/.config/factory/agent.env` with the line `CLAUDE_CODE_OAUTH_TOKEN=...` or `CODEX_API_KEY=...`. Then run `systemctl --user edit factory-host-worker.service`, add these lines, and restart the service. Installing again keeps them.

```ini
[Service]
EnvironmentFile=%h/.config/factory/agent.env
```

## On a Mac

A Mac cannot confine an agent to its own job. Agents there can read and change everything your account can, so use a Mac, or an account on it, that you trust them with. Say that you accept this by adding `--no-sandbox` to the command from the window:

```sh
./bin/factory worker join https://factory.home.arpa --no-sandbox
```

Without it, the command stops before it asks for the code, so the code stays usable. Then start the Worker with the `worker remote` line that the command printed. Here too, replace `factory` at the start with `./bin/factory` if you built it in step 3.

## Turn on the host sandbox

The [host sandbox](../features/rest-worker.md#host-sandbox) confines each agent to its own job on a Linux computer without a container. Read there what an agent can still reach, such as your whole network. `factory worker install` turns it on for you, but you still need step 1.

1. Install bubblewrap, so `bwrap` is on the Worker's `PATH`: `sudo apt install bubblewrap`, or your system's package of the same name.
2. Run the Worker as an ordinary user. It refuses to start as root, because the sandbox would keep root's rights.
3. Add this to the Worker config, and restart the Worker:

```json
"host_sandbox": {"enabled": true}
```

If the sandbox cannot start, the Worker stops with `host sandbox is not ready:` and the reason. It never runs an agent without it. On Ubuntu 24.04 and later, AppArmor stops `bwrap` until you allow it. Allow `bwrap` alone rather than turning the protection off for every program: save this as `/etc/apparmor.d/bwrap`, and run `sudo apparmor_parser -r /etc/apparmor.d/bwrap`.

```text
abi <abi/4.0>,
include <tunables/global>
profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
}
```
