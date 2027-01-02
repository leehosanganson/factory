# Docker sandbox execution

See the [implemented Docker sandbox and gateway](../reference/docker-sandbox.md). These are separate from the proposed [per-job Kubernetes executor](kubernetes-execution-design.md).

### Operator login

See [operator login](../guides/sandbox-login.md).

## Open questions

How should the gateway budget model tokens for streamed requests? Which toolchains should a project be able to choose for checks? Should the Worker refuse files whose names differ only by case on a case-sensitive host?
