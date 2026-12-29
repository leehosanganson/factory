# Docker sandbox execution

See the [implemented Docker sandbox and gateway](../features/docker-sandbox-execution.md). These are separate from the proposed [per-job Kubernetes executor](kubernetes-execution-design.md).

### Operator login

See [operator login](../features/docker-sandbox-execution.md#operator-login).

## Open questions

How should the gateway budget model tokens for streamed requests? Which toolchains should a project be able to choose for checks? Should the Worker refuse files whose names differ only by case on a case-sensitive host?
