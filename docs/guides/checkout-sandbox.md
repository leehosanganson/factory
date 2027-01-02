# Run agents in a sandbox

How a [stack from a checkout](checkout-stack.md) runs each job's agent in its own Docker container. See [Docker sandbox](../features/docker-sandbox-execution.md) for how it isolates a run.

The container sees only a copy of the job's files, has a read-only root filesystem, and reaches no network but the model gateway. The gateway holds the API keys, so the agent never sees them.

**The Worker holds the Docker socket: anyone who controls the Worker container controls this computer.** For a shared or public service, point the Worker at a Docker host used only for sandboxes, for example with `DOCKER_HOST` and TLS client certificates in your own Compose override. The gateway must run on that host too.

## Turn it on or off

It needs Docker Engine on Linux. Do this while no job runs: the Worker restarts.

Run `make up SANDBOX=on` to enable the sandbox or `make up SANDBOX=off` to run agents inside the Worker.

- The sandbox is on for a new stack. An older stack whose `.env` has no `FACTORY_SANDBOX` stays without it.
- The choice stays in `.env` as `FACTORY_SANDBOX=1` or `0`.
- `make up` stops when Docker does not fit; it never falls back to running agents inside the Worker.
- If you wrote a `sandbox` block in `remote-worker.json` yourself, `make up` refuses to replace it.

## Keys

Agents use the API key saved under **Users → Agents → Model**. Your Claude Code login file is not used in the sandbox. Gemini CLI takes only an API key there, not Google sign-in or Vertex AI.

The Worker can pass an agent's own login, such as `CLAUDE_CODE_OAUTH_TOKEN`, as an [operator login](../features/docker-sandbox-execution.md#operator-login). **The job's code can then read it**, so use that only with repositories you trust.

## Use your own image

The sandbox has Bash, Git, Node, ripgrep, fd and the [coding agents](../../workers/standard/README.md). If your checks need another toolchain, build an image on top and name it on every `make up`. This example adds Go and Python:

```sh
docker build --tag factory-sandbox-go:local examples/sandbox-image &&
make up SANDBOX=on SANDBOX_IMAGE=factory-sandbox-go:local
```

## If something is wrong

| Problem | What to do |
| --- | --- |
| The sandbox network overlaps one of yours | Change `FACTORY_SANDBOX_SUBNET` in `.env`, then run `make up` |
| "No such image", or the Worker stops after `docker image prune --all` | Run `make up` |
| Old images stay after you deleted a checkout | `docker image ls factory-sandbox-agent`, then `docker image rm factory-sandbox-agent:pin-<ID>` |
| The stack does not become healthy | `make logs` |
