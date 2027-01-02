# Mac Worker

For projects that need a Mac. The agents run directly on it. **There is no sandbox on the Mac.**

## What is in it

Only the Worker program. The system, the agents and the tools are **your own packages**. [worker.json](worker.json) has the oldest version of each agent that Factory was tried with, under `accepts`. An older one gives a warning.

- **System:** macOS.
- **Processor types:** Apple silicon (arm64). There is no package for a Mac with an Intel processor, and nobody has tried one.
- **Agents:** the ones you installed: Claude Code, Codex, OpenCode, Pi or Gemini CLI.
- **Tools:** the ones you installed. With nix-darwin, bash and git are always there, and you add others with `extraPackages`.
- **User:** with nix-darwin, `factory-worker`, unless you name another. Without it, your own user.

To compare your computer with this, run [`factory worker check`](../../docs/reference/worker.md#check-a-computer) as the Worker's user.

## What an agent can reach

- **Everything that the Worker's user can read and change:** other projects, logins and keys, and the Worker's secret. With your own user, that includes your home folder.
- **Your whole network**, also services that listen only on this Mac.
- All processor time, memory and disk space.

A separate user, as nix-darwin makes, keeps your home folder out of reach. To give each job a container, the Mac can [use Docker on a Linux computer](../../docs/guides/nix-worker.md#docker-access). The agents then run there and not on the Mac.

You cannot [limit a project to some people](../../docs/reference/project-access.md) while this Worker is connected, because that needs the Docker sandbox on every Worker.

## Set it up

1. Install `git` and at least one agent.
2. Let the Mac in on your server. This works with a [Kubernetes](../../docs/guides/kubernetes-worker.md) or [NixOS](../../docs/guides/nixos-worker.md) server, and not yet with the Docker one.
3. Follow [Another computer](../../docs/guides/add-a-computer.md#another-computer), or [Mac mini with nix-darwin](../../docs/guides/nix-worker.md#configure).
4. Look for the Mac in **Settings → Compute**.
