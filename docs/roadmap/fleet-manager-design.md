# Fleet coordination

The [Controller and Workers](../features/rest-worker.md) already handle claims across computers, including work that must return to the computer holding its files. That is not coordination across independent Controllers.

Before adding cross-Controller placement or automatic replacement, define shared ownership, [Worker identity](worker-identity-credential-contract.md), [access to work in progress](storage-design.md) and [evidence that a previous attempt stopped](worker-recovery-cancellation-contract.md). A shared database alone proves none of these.
