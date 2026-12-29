# Extending execution modes

See [Worker processes](../features/rest-worker.md) for HTTP and direct PostgreSQL execution, [server configuration](../features/rest-server-config.md) for local execution and [Docker sandbox execution](../features/docker-sandbox-execution.md) for a configured remote Worker. A user can choose an available agent, not an arbitrary executable or host path.

The proposed [per-job Kubernetes executor](kubernetes-execution-design.md) must preserve the [Job lifecycle](rest-api-contract.md), including the publication requirement when configured. A new execution mode must fail closed when unavailable. It must not silently fall back to running untrusted work on the host.
