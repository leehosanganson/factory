# Standard Worker

For most people, with a Linux computer that runs Docker. It is part of the Docker setup, so there is nothing to add.

## What is in it

Two images, both Alpine Linux 3.25, for Intel and AMD (amd64) and ARM (arm64):

- `factory-sandbox-agent` is where the agents work. Factory starts a new container from it for each job. It has bash 5.3, fd 10.5, git 2.56, node 24, ripgrep 16.0 and tini 0.19.
- `factory-worker` takes the work from the server, starts those containers and saves the results. It has bash 5.3, docker-cli 29, git 2.56 and node 24.

Both have the same agents. Factory sets up Claude Code unless you choose others with `FACTORY_HARNESS`.

| Agent | Version |
| --- | --- |
| Claude Code | 2.1.358 |
| Codex | 0.180.0 |
| Gemini CLI | 0.74.1 |
| OpenCode | 1.19.6 |
| Pi | 1.12.0 |

There is no Go, Python, C compiler or Make. A project that needs them needs [your own image](../../docs/features/compose-local-control-plane.md#run-agents-in-a-sandbox) or the [Linux Worker](../linux/README.md).

The images run as user 65532. In the Docker setup, `factory-worker` starts as root to find Docker, and then becomes the user you set as `FACTORY_UID`.

## What an agent can reach

- **A copy of its own job's files.** Not your other projects, your home folder or the Docker socket. It can write only in a temporary folder, and the container is removed when the job ends.
- **Its AI service, through Factory's gateway.** Not the rest of the internet and not your home network, so it cannot download packages. The gateway keeps your key outside the container, unless you choose to [use your own login](../../docs/features/docker-sandbox-execution.md#operator-login) there.
- **Limited power:** one processor, 4 GiB of memory and 256 processes, unless you change it.

The Worker itself holds the Docker socket. Whoever controls the Worker controls the computer. A sandbox limits what an agent can reach, and is no promise that any code is safe.

## Set it up

1. Install [Docker Engine](https://docs.docker.com/engine/install/) with its Compose plugin.
2. Follow [Start with Factory, Docker](../../docs/features/start.md#docker). It starts the server and this Worker together.

More: [Docker Compose guide](../../docs/features/docker-compose.md), [how the sandbox works](../../docs/features/docker-sandbox-execution.md).
