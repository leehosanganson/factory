# Roadmap

Status: planned. Last checked: 2 January 2027.

Target direction only; shipped behavior is in the [documentation index](../README.md) and product boundaries are in the [product brief](product-brief.md).

## Phase 1: development MVP

Ordered by [issue #1120](https://github.com/leehosanganson/factory/issues/1120). Release test, a target and not a shipped workflow: on a clean install, one agent delivers a reviewed change on ticket 1, and a fresh agent on another computer applies the recorded project decision to ticket 2 without access to the first agent's chat.

1. **Protect the work ([#981](https://github.com/leehosanganson/factory/issues/981)).** Finish database notebooks so a notebook restores with its pictures and history while the original Worker is offline.
2. **Require project memory ([#1195](https://github.com/leehosanganson/factory/issues/1195)).** Find permitted decisions with sources, propose a correction, and check retrieval after approval. Test that correcting or revoking a decision changes what the next agent uses. Keep private projects isolated; treat retrieved text as evidence, never as permission.
3. **Run one feature workflow ([#1290](https://github.com/leehosanganson/factory/issues/1290)).** Follow [Making a feature](../../CONTRIBUTING.md#making-a-feature): keep story, approved design, technical plan, assigned work, tests, and review together. Resume after interruption at the first missing result without repeating writes.
4. **Ship ready-to-run Workers ([#1291](https://github.com/leehosanganson/factory/issues/1291)).** Prove the same outcome with Claude Code and Pi on clean profiles with no author dotfiles.
5. **Follow the pull request ([#1292](https://github.com/leehosanganson/factory/issues/1292)).** Recover from failed CI checks and reviewer requests on the same PR and verify the new revision. A human controls merge.
6. **Rehearse the release ([#1293](https://github.com/leehosanganson/factory/issues/1293)).** Record exact install steps, revisions, test results, permitted memory sources, restore checks, and manual interventions. An untested step stays open.

## Phase 2: personal productivity

[Daily life in Factory](https://github.com/leehosanganson/factory/issues/1211) (personal planning, calendar sync, life organization) follows Phase 1 without deferring project notes, access controls, or agent memory, and without removing existing calendar features.

## Where work remains

- **Self-hosting first.** Make Factory easier to update, to restore and to keep working when a computer is offline.
- **Stateless server and Workers.** [Target architecture](architecture.md) and [storage design](storage-design.md): move notes, accounts, and unfinished work off Worker/server local disks.
- **Independent evaluation.** [Independent evaluation proposal](dogfood-three-service-decision.md): verify exact diffs and checks before opt-in delivery, separate from current Approve controls.
- **Safe remote recovery.** [Worker recovery contract](worker-recovery-cancellation-contract.md): require stop proof and side-effect disposition before reassigning interrupted work.

## Options, not commitments

[Managed hosting and LLM service](hosting-and-llm-model.md) depend on demand. [Fleet coordination](fleet-manager-design.md) and [a Kubernetes Pod per job](kubernetes-execution-design.md) are separate design questions; neither is required to [run Factory on Kubernetes](../features/kubernetes.md).
