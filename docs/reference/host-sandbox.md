# Host sandbox

Confines each agent run and project check on Linux 5.4 or later with bubblewrap, without a container. Off unless a hand-written configuration turns it on; `factory worker join` and `factory worker install` turn it on. [Turn it on](../guides/host-sandbox.md).

**It does not limit the network, CPU, memory or disk.** An agent can send anywhere what it can read. The sandbox relies on the kernel: a break of its user namespaces is a break-out. For a network boundary use the [Docker sandbox](docker-sandbox.md).

## What an agent can reach

| Resource | Access |
| --- | --- |
| Network | Internet, your LAN and **every service on this computer's localhost**. A database or Controller without a password is open to the agent |
| Unix sockets | Any socket inside a visible folder. Abstract sockets are blocked with Linux 6.12 or later and Landlock. Otherwise the Worker logs a warning, and refuses to run while an X server is reachable |
| Files it can change | Its own worktree and ticket state. Checks also write Go, npm and XDG caches, which later checks of the same project read |
| Files it can read | The [read-only folders](#read-only-folders) |
| Its own sign-in | The keys of its agent program, in its environment. See [Sign-in](#sign-in) |
| Facts about the computer | Host and user names, kernel, resource use, network connections, and the names of sockets, kernel keys and mounted folders. A folder name can be a project name |

## What is hidden

- Your home folder except the tool folders below: `~/.ssh`, `~/.claude`, `~/.pi`, `~/.config` and browser profiles are not visible.
- The Worker's config, secret files, checkouts and projects folder, and the files of other tickets, also inside a visible folder.
- Other processes with their environment, and `/run` with the Docker socket and session bus. Only the target of `/etc/resolv.conf` and `/run/current-system` stay visible.
- Kernel keys: key calls fail on x86 and ARM. Elsewhere the agent gets a new empty session keyring.

## Read-only folders

- System: `/usr`, `/bin`, `/sbin`, `/lib*`, `/etc`, Nix store and profiles, `/run/current-system`, the Factory program and the folder of the agent program. A check sees its program and the link target, not the files beside them.
- Home: `.nvm`, `.npm-global/{bin,lib}`, `.local/bin`, `.local/share/pipx/{venvs,shared}`, `.local/pipx/venvs`, `.cargo/bin`, `.rustup/toolchains`, `.volta/{bin,tools}`, `go/bin`, `.nix-profile`.
- Your additions: existing absolute paths in `read_only`. Not `/`, your home, or a folder that holds your home or a Worker file.

```json
"host_sandbox": {"enabled": true, "read_only": ["/opt/tools"]}
```

**Keep keys out of all these folders.** Keep each Worker file in a folder of its own, such as `/etc/factory/remote-worker.json`. The Worker covers that folder. It cannot cover a file directly in a visible folder, such as `/etc/secret`: it then refuses to start and names both paths. Do not rename or replace a covered folder during a run, because the cover stays with the old one.

## Limits

| Case | Result |
| --- | --- |
| Agents | Pi, A2A Pi, Claude Code, Codex and OpenCode. The Worker refuses a profile without `adapter`, and Gemini CLI, which needs a settings file owned by root |
| Worker runs as root, or Docker `sandbox` also on | The Worker refuses to start |
| Sandbox not available | The Worker stops with `host sandbox is not ready:` and the reason. It never runs an agent unconfined |
| Limited projects | It reports `process`, not `sandboxed`, so it gets none of their jobs. No project can be limited while it is connected |
| Program not run | The job only shows that it failed. Look in the Worker log for `host sandbox did not run a program:` |
| Stop | The agent ends at once, without time to save its session. Background programs end before the Worker reads the files |

## Sign-in

Factory does not copy logins.

| Agent | What it can read |
| --- | --- |
| Claude Code | [Saved key](managed-agents.md#trying-another-model), or `ANTHROPIC_API_KEY` and `CLAUDE_CODE_OAUTH_TOKEN` of the Worker, both if both are set. No sign-in file; `claude setup-token` makes a token. Tickets started before you turned the sandbox on keep files but forget the conversation |
| Pi | `auth.json` and `models.json` in `PI_CODING_AGENT_DIR`, **with every login in them**. Not `settings.json`: choose the model in Factory. Add a key file that `models.json` names to `read_only`. Pi cannot refresh an expiring login here; run it once outside |
| Codex, OpenCode | Saved key or the Worker's own [key](agent-adapters.md#native-credentials) |

## Git history

On GitHub and public Git projects agents can read the index, refs and objects, not Git config or hooks. Folder projects hide `.git`. The Worker adds `-buildvcs=false` to `GOFLAGS`. This repository's own tests need `/bin/sh`, Git, Go, `sleep` and `ps` on the PATH: see [Nix](../guides/nix-worker.md#start-and-upgrade).

**With or without a sandbox**, the Worker deletes the `.git` of a repository that an agent made inside the worktree. The files stay, its commits are lost. Repositories in ignored folders stay, unless the folder also holds tracked files.

## Share skills in the host sandbox

Agents do not see your own skills. Claude Code reads these files for every user of the computer, in and outside the sandbox, not in Docker. Put no secrets in them, and link only to visible folders.

| Path | Content |
| --- | --- |
| `/etc/claude-code/CLAUDE.md` | Instructions |
| `/etc/claude-code/.claude/skills/<name>/SKILL.md` | Skill |
| `/etc/claude-code/.claude/agents/<name>.md` | Subagent |
