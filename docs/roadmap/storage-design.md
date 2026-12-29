# Keeping work safe when a Worker disappears

[Job downloads](../features/rest-server-config.md#job-downloads) already use a server folder or S3-compatible storage. [Live editing](../features/live-editing-contract.md) can resume from a durable database. Neither protects the whole [notes folder](../features/notebooks.md#where-notebooks-live) or an unpublished worktree if the Worker loses its disk. A temporary heartbeat failure can be retried, but a claim can still expire.

## Proposed changes

1. **Notes.** Keep Markdown and version history in the database, with pictures and uploads in the file store. Keep export to plain files. Give agents a working copy and review their changes before applying them. Preserve references from older versions when cleaning up files.
2. **Migration.** Move one notebook at a time, with no outstanding result awaiting review. Verify counts and checksums before switching. Keep the original folder intact until restoration is tested. Support both SQLite and PostgreSQL before retiring folder storage.
3. **Shared notes.** Link a note rather than copy it. Show who gains access before confirming a link and remove that access when the link is removed.
4. **Unfinished changes.** Save a validated copy before another Worker can continue the ticket. Keep credentials and private agent state out of it. Follow the [recovery rules](worker-recovery-cancellation-contract.md) before starting another attempt.

## Open decisions

Should the database replace editable files as the source of truth for notes? Should new code projects require a code host? How long should unpublished work survive, and how should an operator restore the database and files together?
