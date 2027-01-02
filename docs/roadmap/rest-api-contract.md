# Job lifecycle and future safeguards

Status: partly built (current HTTP API, tickets, and Workers are built; safeguards below govern future execution modes). Last checked: 2 January 2027.

Shipped behavior is in the [OpenAPI schema](../openapi/rest-api-v1.json), [Job API](../reference/job-api.md), [Ticket API](../reference/ticket-api.md), [Workers](../reference/worker.md), and [Tickets](../features/tickets.md).

## Core invariants

- A ticket may exist without a Job; a Job records one execution run, not human approval of its result.
- Agent exit code 0 alone does not prove success. When saved policy requires publication, the Worker must report a matching pull/merge request; other runs return a download, project-folder diff, note proposal, or reply. Publishing is never merging.

## Requirements for future executors

- Preserve identical admission, idempotency, project access, execution bounds, cancellation, and verification-evidence contracts across execution modes. Never let task text select host commands, paths, or credentials.
- Fail closed when a configured execution mode is unavailable; never fall back to running untrusted work on the host.
- Keep interrupted runs distinct from failed publications; neither lease expiry nor an unanswered write makes replay safe ([attempts and provider writes](attempt-workspace-provider-write-contract.md), [recovery](worker-recovery-cancellation-contract.md)).
- Keep [independent evaluation](dogfood-three-service-decision.md) separate; Job success never authorizes merge, release, or deployment.
