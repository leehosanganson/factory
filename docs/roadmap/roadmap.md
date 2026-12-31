# Roadmap

Start with [implemented features](../features/README.md) for what you can use. The [product brief](product-brief.md) explains why the work belongs in projects, not chat.

## Phase 1: a development MVP

The [pinned plan](https://github.com/leehosanganson/factory/issues/1120) sets the order. The release test is two tickets, not one. On a clean installation, one agent delivers a reviewed change. A fresh agent on another computer applies the right project decision to the next ticket without the first agent's chat. This is the target, not a description of a shipped workflow.

1. **Protect the work.** Finish [database notebooks](https://github.com/leehosanganson/factory/issues/981). Restore a notebook with its pictures and history while the original Worker is offline.
2. **Make [project memory](https://github.com/leehosanganson/factory/issues/1195) a requirement.** Find permitted decisions with sources, propose a correction and verify retrieval after approval. Test that correcting or revoking a decision changes what the next agent uses. Keep private projects separate. Treat retrieved text as evidence, never as permission.
3. **Run [one feature workflow](https://github.com/leehosanganson/factory/issues/1290).** Use the [contributor process](../../CONTRIBUTING.md#making-a-feature) as the reference. Factory should keep the story, approved design, technical plan, assigned work, tests and review together. After interruption, resume at the first missing result without repeating a write.
4. **Ship [ready-to-run Workers](https://github.com/leehosanganson/factory/issues/1291).** Demonstrate the same outcome with Claude Code and Pi on clean profiles. A harness is the program the Worker uses to run an agent. Neither harness should need the author's dotfiles.
5. **[Follow the pull request](https://github.com/leehosanganson/factory/issues/1292).** Recover from a failed check and a reviewer request on the same PR. Verify the new revision. A person controls the merge.
6. **[Rehearse the release](https://github.com/leehosanganson/factory/issues/1293).** Keep the installation instructions, exact revisions, test results, permitted memory sources, restore comparison and every manual intervention. An untested step stays open.

## Phase 2: personal productivity

[Daily life in Factory](https://github.com/leehosanganson/factory/issues/1211), personal planning, calendar sync and life organisation follow the development MVP. This does not defer project notes, access controls or agent memory, or remove existing calendar features.

## Where work remains

- **Self-hosting first.** Make it easier to update, restore and keep working when a computer is offline. [The architecture we want](architecture.md) shows the goal: a server and Workers that you can throw away. The [storage proposal](storage-design.md) separates the remaining risks to notes and unfinished changes from downloads already kept by the Controller.
- **Review and delivery.** The [independent evaluation proposal](dogfood-three-service-decision.md) would check the exact change against the ticket and required repository checks. It is separate from a person approving a result today.
- **Safe recovery.** A lost connection does not prove that an agent stopped or that a remote write failed. The [recovery proposal](worker-recovery-cancellation-contract.md) covers what would be needed before moving interrupted work to another computer.

## Options, not commitments

[Managed hosting and model service](hosting-and-llm-model.md) depend on demand. [Fleet coordination](fleet-manager-design.md) and [a Kubernetes Pod per job](kubernetes-execution-design.md) are separate design questions. Neither is required to [install Factory on Kubernetes](../features/kubernetes.md).
