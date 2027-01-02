# Fleet coordination

Status: planned (option, not a commitment). Last checked: 2 January 2027.

The [Controller and Workers](../features/rest-worker.md) already dispatch jobs across multiple computers, including pinning work to the computer holding local files. That is single-Controller dispatch, not multi-Controller fleet coordination.

Before adding cross-Controller placement or automatic worker replacement, define and verify:

- Shared ownership authority (a shared database alone does not establish this).
- [Individual Worker identity](worker-identity-credential-contract.md).
- [Durable access to work in progress](storage-design.md).
- [Verified stop proof](worker-recovery-cancellation-contract.md) before reassigning any prior attempt.
