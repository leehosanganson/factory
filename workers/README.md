# Workers

A **Worker** is the program on a computer that runs agents for Factory. The [server](../docs/guides/start.md) keeps the projects and hands out the work. These are the Workers that Factory offers today.

<!-- The table comes from the worker.json files. Change those, then run make workers-table. -->

| Worker | Who it is for | System | Processor types | A sandbox for each job? | Agents | Tools |
| --- | --- | --- | --- | --- | --- | --- |
| [Standard](standard/README.md) | Most people, with a Linux computer that runs Docker | Alpine Linux 3.25, in Docker containers | Intel and AMD (amd64), ARM (arm64) | **Yes.** Each job gets a new container, which is removed afterwards | Claude Code 2.1.358, Codex 0.180.0, Gemini CLI 0.74.1, OpenCode 1.19.6, Pi 1.12.0 | bash 5.3, fd 10.5, git 2.56, node 24, ripgrep 16.0, tini 0.19 |
| [Kubernetes](kubernetes/README.md) | People who already have a cluster | Alpine Linux 3.25, in one Pod | Intel and AMD (amd64), ARM (arm64) | **No.** All jobs share the Worker's Pod, so an agent can read every project in it | Claude Code 2.1.358, Codex 0.180.0, Gemini CLI 0.74.1, OpenCode 1.19.6, Pi 1.12.0 | bash 5.3, docker-cli 29, git 2.56, node 24 |
| [Linux](linux/README.md) | People who want agents to use the programs on their own Linux computer | Linux, directly on the computer: NixOS, or another Linux | Intel and AMD (amd64), ARM (arm64) | **Only if you turn it on.** bubblewrap then keeps each job apart. `factory worker install` turns it on for you. Without it, an agent can read everything that the Worker's user can | Your own | Your own. The Nix setup adds bash and git |
| [Mac](mac/README.md) | Projects that need a Mac | macOS, directly on the computer | Apple silicon (arm64) | **No.** Jobs run directly on the Mac, so an agent can read everything that the Worker's user can | Your own | Your own. The Nix setup adds bash and git |

<!-- End of the table. -->

Not sure? Take **Standard**. The [Docker setup](../docs/guides/start.md#docker) already includes it.

Without a sandbox for each job, a job can read the files of other projects, and the logins and keys that the Worker's user can read. Choose such a Worker only for projects and people you trust.

- To see what is in a Worker, what its agents can reach and how to set it up, open its name in the table.
- To see what a Worker and the server expect of each other, read the [contract](CONTRACT.md).
- To give the agents more tools, such as Go or Python, start from [this example of your own image](../examples/sandbox-image/Dockerfile). It is for Standard, started with `make up` from a copy of this repository: [the guide](../docs/guides/checkout-sandbox.md) has the commands.
- To add a computer to a server you have, follow [Add a computer](../docs/guides/add-a-computer.md).

## How these pages stay true

Each folder has one description, `worker.json`. The table above is made from it, and [`factory worker check`](../docs/reference/worker.md#check-a-computer) compares a computer with it. GitHub fails a change when a description is not true, and names the difference, the files to change and the command to run.

| What is compared | With what | When |
| --- | --- | --- |
| The table, and the versions on each page | The descriptions | Every pull request that changes this folder, or anything that is not a document |
| Agent versions, base image, list of tools, user and processor types of Standard and Kubernetes | `agent-tools/package.json`, `Dockerfile` and the workflow that publishes the images | The same |
| System, versions of agents and tools, user and processor type of Standard and Kubernetes | The real images, started once | Pull requests that change the server, the images or a description, and again for both processor types before `dev` or a release is published |
| Roles, and the oldest version of each agent that Linux and Mac were tried with | What this version of the Worker can take, and the versions in the images: the oldest is never newer | The same as the first row |
| Which image runs the agents, and whether each job has a sandbox, of Standard and Kubernetes | The files in `deploy/` | The same as the first row |
| Processor types, tools that are always there, and user of Linux and Mac | `flake.nix` and the files in `nix/` | The same as the first row |
| Whether a job can have a sandbox, of Linux and Mac | What the Nix setup accepts, in `nix/tests/module-eval.nix` | Pull requests that change the Nix files or one of these two descriptions |

**What GitHub does not check:**

- **Linux and Mac:** the versions of the system, agents and tools. They are your own packages. `factory worker check` on that computer sees whether the tools are there and which version each configured agent has, not the versions of the system and the tools. The Mac setup is never run on a real Mac there, only worked out on Linux.
- **Kubernetes:** the cluster itself. GitHub checks the files and the image, not whether your network plugin enforces the rules in them.
- **What an agent can reach** on each page. People wrote that from the code. Other tests cover the Docker sandbox and the host sandbox, but none compares these words.

**How exact the numbers are:**

- **Agents:** the complete version. It changes only when someone changes it here. For Linux and Mac, `accepts` has the first version that Factory put in its own image. In this release an older one only gives a warning.
- **The description:** `version` goes up when what the Worker has or needs changes.
- **Alpine Linux, bash, fd, git, ripgrep and tini:** the first two numbers. `git 2.56` is true for 2.56.1 and for 2.56.2, because Alpine Linux adds small repairs without notice.
- **node and docker-cli:** only the first number. They can get new features without notice.

The name of the base image, `node:24-alpine3.25`, holds the Alpine version. A new Alpine release therefore changes nothing here until someone changes that name.

To change a description, edit `worker.json` and the page beside it, then run `make workers-table`. With the images on your computer, this compares both of them:

```sh
make workers-image-check WORKER_IMAGES="factory-sandbox-agent=factory-sandbox-agent:local factory-worker=factory-agent-worker:local"
```

Without `WORKER_IMAGES`, it compares only `factory-sandbox-agent`.
