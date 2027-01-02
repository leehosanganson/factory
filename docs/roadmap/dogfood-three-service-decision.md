# Independent evaluation before delivery

The [three-service Compose stack](../reference/three-service-compose.md), [Worker adapter](../reference/a2a-pi.md) and [ticket review controls](../features/rest-web-ui.md) are available. This proposal concerns a different action: letting a ticket opt in to delivery after independent evaluation. It does not describe what **Approve** checks today.

## Evidence for a decision

An evaluator separate from the implementer would compare the complete change with the ticket, run the relevant checks and exercise user journeys for screen changes. Record the reviewed revision, results and remaining blockers on the ticket. A successful agent exit is not independent evidence.

## Proposed merge policy

Require explicit opt-in and authorization for the repository and base branch. Keep delivery credentials outside the implementing agent. A checkbox alone cannot authorize a merge.

A merge is permitted only when all of these conditions hold:

- The card explicitly opted in, the policy remains authorized, and work targets an allowed repository through an isolated checkout and task branch.
- An evaluator separate from the implementer reviews the complete change and actual test evidence. An implementer's successful exit or self-assessment is not approval.
- Approval and all required CI checks refer to the exact current proposed head. Any change invalidates old evidence. Missing, failed, incomplete or unknown evidence blocks merge.
- Provider branch protections, required human reviews, required checks and unresolved blocking feedback are respected. Never weaken checks or bypass rules to complete a card.
- The trusted delivery path rechecks the current head, base, policy and provider state immediately before a conditional merge. A changed base requires evidence to be reconciled against the new base; ambiguous provider outcomes require read-only reconciliation, not blind retries.
- The outcome records the reviewed head, PR, check and evaluator evidence, merge commit or concrete blocker. Retries must not create duplicate changes or falsely mark delivery complete.

Keep release and deployment separate.
