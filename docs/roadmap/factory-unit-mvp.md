# Controller and Worker architecture

The Controller and standalone Workers are available. See [implemented features](../features/README.md) for the web app, [Workers](../features/rest-worker.md) for execution and [server operations](../features/rest-server-operations.md) for recovery. The HTTP Worker pulls work from the Controller. It is distinct from the older Worker that connects directly to PostgreSQL.

The open design questions are [how to authenticate each Worker](worker-identity-credential-contract.md), [when it is safe to move work](worker-recovery-cancellation-contract.md) and [how to evaluate changes independently](dogfood-three-service-decision.md). See the [roadmap](roadmap.md).
