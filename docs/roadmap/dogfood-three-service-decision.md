# Independent evaluation before delivery

Status: planned. Last checked: 2 January 2027.

Proposal for opt-in automated merge after independent evaluation. Separate from existing [Compose stack](../reference/three-service-compose.md), [Worker adapter](../reference/a2a-pi.md), and manual **Approve** controls in the [web UI](../features/rest-web-ui.md).

## Evaluator contract

An evaluator independent of the implementing agent inspects the complete diff against the ticket, runs required checks, and exercises user journeys for UI changes. It records the reviewed commit SHA, check results, and blockers on the ticket. A clean implementer exit or self-assessment is never independent evidence.

## Opt-in merge policy

Require explicit per-ticket opt-in and repository/base-branch policy authorization. A UI checkbox alone cannot authorize a merge. Delivery credentials must remain outside the implementing agent.

Merge is allowed only when every condition holds:

| Requirement | Rule |
| --- | --- |
| Authorization | Ticket opted in, policy still active, target repo allowed, work executed in an isolated checkout and task branch. |
| Independence | Separate evaluator reviewed the full change and real test evidence. |
| Exact revision | Approval and all required CI checks match the exact current head SHA; any new commit invalidates prior evidence. Missing, failed, incomplete, or unknown evidence blocks merge. |
| Provider rules | Branch protections, required human reviews, required checks, and blocking feedback are honored; never weakened or bypassed. |
| Pre-merge recheck | Trusted delivery path rechecks head SHA, base branch, policy, and provider state immediately before conditional merge. A moved base requires re-evaluation; ambiguous provider outcomes require read-only reconciliation, never blind retries. |
| Audit & idempotency | Record reviewed head, PR, check/evaluator evidence, merge commit, or concrete blocker. Retries must neither duplicate changes nor falsely mark delivery complete. |

Release and deployment remain separate from merge.
