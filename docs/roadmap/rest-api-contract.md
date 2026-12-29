# Job lifecycle and future safeguards

The [HTTP API](../openapi/rest-api-v1.json), [server operations](../features/rest-server-operations.md) and [Worker protocol](../features/rest-worker.md) describe the running system. A [ticket](../features/thread-model.md) can exist without a Job. A Job records one run, not approval of its result.

A successful agent exit alone does not establish success. When the saved policy requires publication, the Worker must report a matching pull or merge request. Other runs can return a download, a change to review in a projects folder, a note suggestion or a reply. Publishing a change is not merging it.

## Requirements for future executors

- Keep admission, idempotency, project access, bounded execution, cancellation and verification evidence consistent across execution modes. Do not let task text choose host commands, paths or credentials.
- Preserve the distinction between an interrupted run and a failed publication. Neither an expired lease nor an unanswered write makes replay safe. See [attempts and provider writes](attempt-workspace-provider-write-contract.md) and [recovery](worker-recovery-cancellation-contract.md).
- Treat [independent evaluation](dogfood-three-service-decision.md) as separate work. Do not turn Job success into permission to merge, release or deploy.
