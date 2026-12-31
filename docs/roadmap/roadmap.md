# Roadmap

Start with [implemented features](../features/README.md) for what you can use. The [product brief](product-brief.md) explains why the work belongs in projects, not chat.

## Where work remains

- **Self-hosting first.** Make it easier to update, restore and keep working when a computer is offline. [The architecture we want](architecture.md) shows the goal: a server and Workers that you can throw away. The [storage proposal](storage-design.md) separates the remaining risks to notes and unfinished changes from downloads already kept by the Controller.
- **Review and delivery.** The [independent evaluation proposal](dogfood-three-service-decision.md) would check the exact change against the ticket and required repository checks. It is separate from a person approving a result today.
- **Safe recovery.** A lost connection does not prove that an agent stopped or that a remote write failed. The [recovery proposal](worker-recovery-cancellation-contract.md) covers what would be needed before moving interrupted work to another computer.

## Options, not commitments

[Managed hosting and model service](hosting-and-llm-model.md) depend on demand. [Fleet coordination](fleet-manager-design.md) and [a Kubernetes Pod per job](kubernetes-execution-design.md) are separate design questions. Neither is required to [install Factory on Kubernetes](../features/kubernetes.md).
