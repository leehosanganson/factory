# Kubernetes Worker

For people who already have a cluster. It is part of the Kubernetes setup. **Jobs have no sandbox of their own:** they all run in the Worker's one Pod.

## What is in it

The image `factory-worker`, the same one as in [Standard](../standard/README.md): Alpine Linux 3.25 for Intel and AMD (amd64) and ARM (arm64), with bash 5.3, docker-cli 29, git 2.56 and node 24. It runs as user 65532. The Docker program is there for Standard. It has nothing to connect to here.

Factory sets up Claude Code. You can [add the others](../../docs/features/kubernetes.md#connect-an-agent).

| Agent | Version |
| --- | --- |
| Claude Code | 2.1.358 |
| Codex | 0.180.0 |
| Gemini CLI | 0.74.1 |
| OpenCode | 1.19.6 |
| Pi | 1.12.0 |

There is no Go, Python, C compiler or Make.

## What an agent can reach

- **Everything in the Worker's Pod:** every project, the agents' logins and keys, and the secret that the Worker uses for the server.
- **The internet** over IPv4, Factory's Controller, and the cluster's DNS. [The network rule](../../deploy/kubernetes/base/network-policies.yaml) blocks the private addresses 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10 and 169.254.0.0/16, and all of IPv6. Most home networks and clusters use these. If your network or your Pods have other IPv4 addresses, an agent can reach them. The rule works only if the network plugin of your cluster enforces it.
- **Not your cluster's own controls.** The Pod gets no Kubernetes account, runs without extra rights and cannot change its own system files. It may use up to 4 GiB of memory.

You cannot [limit a project to some people](../../docs/features/server-install.md#limiting-who-can-open-a-project) while this Worker is connected, because that needs the Docker sandbox on every Worker.

## Set it up

1. Read [what you need](../../docs/features/kubernetes.md#what-you-need).
2. Follow [Start with Factory, Kubernetes](../../docs/features/start.md#kubernetes). It starts the server and this Worker together.
3. [Connect an agent](../../docs/features/kubernetes.md#connect-an-agent).
