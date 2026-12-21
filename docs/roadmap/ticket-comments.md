# Ticket discussion design

The Thread owns the discussion. Jobs remain the record of execution. A discussion entry can link to a Job without copying its status, evidence or result. Agents participate in the timeline, not through a separate chat panel or an Ask agent button.

## Six pull requests

1. **Comments and one timeline.** Store person comments and idempotency keys. Merge Job events at read time. A submitter's answer or send-back comment can start a Job in the same transaction. See [current behavior](../features/ticket-comments.md).
2. **Run context (done).** Each non-notebook claim takes a bounded, attributed snapshot of waiting notes. The prompt treats comments as untrusted input and excludes comments used as tasks. The timeline shows delivery. See [selection and limits](../features/ticket-comments.md#what-the-agent-sees).
3. **Notifications (done).** [Comment notifications](../features/ticket-comments.md#comment-notifications) group activity by recipient and ticket within five minutes. Opening a notice rechecks access.
4. **Mentions (done).** The server saves up to ten distinct [mentions](../features/ticket-comments.md#mentions) per comment. The timeline marks them and mentioned people get a grouped notice. Mentions grant no access and do not start Jobs.
5. **Read-only agent replies.** Use mentions to invite an embedded agent to respond as an `agent_reply`. Keep these responses separate from work that can modify a project or publish changes.
6. **Mid-run steering.** Start with Pi. Only the authorized person can steer. Use `steer_note` and explicit delivery states (`pending`, `delivered`, `next_run`) so a retry cannot silently send instructions twice. Keep Stop and redirect separate.

Steps 5 and 6 are future work. The first migration accepts only `comment`; extend its constraint before writing a new kind. The `next_run` marker means the note is waiting for a claim, not that it has been delivered.
