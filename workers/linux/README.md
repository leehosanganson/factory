# Linux Worker

For people who want agents to use the programs on their own Linux computer. The agents run directly on it, without Docker.

## What is in it

Only the Worker program. The system, the agents and the tools are **your own packages**. [worker.json](worker.json) has the oldest version of each agent that Factory was tried with, under `accepts`. An older one gives a warning.

- **System:** NixOS, or another Linux. The sandbox needs Linux 5.4 or later.
- **Processor types:** Intel and AMD (amd64) and ARM (arm64).
- **Agents:** the ones you installed: Claude Code, Codex, OpenCode, Pi or Gemini CLI. Gemini CLI cannot run in the sandbox.
- **Tools:** the ones you installed. With NixOS, bash and git are always there, and you add others with `extraPackages`.
- **User:** with NixOS, `factory-worker`, unless you name another. Without it, your own user.

To compare your computer with this, run [`factory worker check`](../../docs/reference/worker.md#check-a-computer) as the Worker's user.

## What an agent can reach

**With the sandbox**, which [bubblewrap](https://github.com/containers/bubblewrap) makes for each job:

- Its own job's files, and the installed programs and `/etc`, which it can read but not change.
- Its own key or login.
- **Your whole network**, also services that listen only on this computer.
- All processor time, memory and disk space that the Worker's user may use.

It cannot see your other projects, your home folder or the Worker's secret. [The full list](../../docs/reference/host-sandbox.md) has the exceptions.

**Without the sandbox**, an agent can also read and change everything that the Worker's user can, such as other projects, logins and the Worker's secret.

`factory worker install` turns the sandbox on. With NixOS or a settings file of your own it is off until you turn it on.

You cannot [limit a project to some people](../../docs/reference/project-access.md) while this Worker is connected, because that needs the Docker sandbox on every Worker. This sandbox does not count.

## Set it up

1. Install `git`, bubblewrap and at least one agent.
2. Choose your guide. For the computer of your Docker server, it is [This Linux computer](../../docs/guides/docker-host-worker.md). For another one, it is [Another computer](../../docs/guides/add-a-computer.md#another-computer), also when that one [uses NixOS](../../docs/guides/nix-worker.md#configure).
3. [Turn on the host sandbox](../../docs/guides/host-sandbox.md), if your guide has not done it.
4. Look for the computer in **Settings → Compute**.
