# Host sandbox

[Enable bubblewrap](../guides/host-sandbox.md) on Linux ≥5.4. Off by default. Depends on kernel namespace isolation; not a network or resource boundary.

| `host_sandbox.enabled: true` | Effect |
| --- | --- |
| Profiles | Pi, A2A Pi, Claude Code, Codex, OpenCode. No generic commands, Gemini (cannot verify root settings) or simultaneous Docker sandbox |
| Access | Reports `process`, not `sandboxed`. No restricted jobs; connected process Workers prevent restricting projects |
| Writes | Own worktree and ticket state. Checks can write per-project Go, npm and XDG caches reused by later checks. No CPU, memory or disk caps beyond user limits |
| Network | Internet, LAN and **all localhost services**. Connectable sockets in visible paths. Abstract sockets blocked with Linux ≥6.12 and Landlock; otherwise warning and execution refused with exposed X server |
| Metadata | Host, users, resource usage, kernel, network connections, socket, key and mounted folder names (including project names) visible. Key operations blocked on x86/ARM, otherwise fresh keyring |
| Hidden | Other processes, home except mounts below, other jobs, Worker secrets and checkouts, /run including Docker and session sockets except resolver target and current-system |
| Stop | Immediate, no session save grace. Background children end before inspecting files. For launch failure check Worker log for `host sandbox did not run a program` |

## Read-only mounts

- System: /usr, /bin, /sbin, /lib, /lib32, /lib64, /etc, Nix store and profiles, /run/current-system, Factory, agent program directory. Checks see check executable and link target, not automatically siblings.
- Home: .nvm, .npm-global/{bin,lib}, .local/bin, .local/share/pipx/{venvs,shared}, .local/pipx/venvs, .cargo/bin, .rustup/toolchains, .volta/{bin,tools}, go/bin, .nix-profile.
- `host_sandbox.read_only`: extra absolute existing files or directories. No root, home, ancestors or directories containing Worker files. **Keep keys out of all visible paths.**
- Store config, secrets and projects in dedicated subdirectories. Worker covers protected directories even within mounts; impossible covers, conflicts and missing parent paths can prevent startup. Checked per execution. **Never replace or rename covered directories during runs**: protection stays with old directory.

## Sign-in

Agents can transmit exposed credentials anywhere. Factory does not copy personal logins.

| Agent | Access |
| --- | --- |
| Claude Code | [Saved key or environment](agent-adapters.md), both local key and token if both set without saved key. No login file. Enabling sandbox loses earlier conversation, not files |
| Pi | Set `PI_CODING_AGENT_DIR` to expose auth.json and models.json including **all logins**, not settings.json. Choose model explicitly. Mount referenced key file separately. Refresh expiring logins outside sandbox |
| Codex, OpenCode | [Normal key selection](agent-adapters.md) |

## Git history

GitHub and public Git projects expose read-only index, refs and objects without config or hooks. Local folders hide .git. Worker adds `-buildvcs=false` to GOFLAGS. For Factory tests provide /bin/sh, Git, Go, sleep and ps on PATH; see [Nix](../guides/nix-worker.md).

**Even without confinement**, nested .git metadata can be removed after execution. Files remain, nested commits are lost. Ignored folders exempt unless they contain tracked files.

## Share skills in the host sandbox

Machine-wide under `/etc/claude-code`: CLAUDE.md, `.claude/skills/<name>/SKILL.md` and `.claude/agents/<name>.md`. Visible to all host Claude users, not Docker. Link only to visible locations; never include secrets.
