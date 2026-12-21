# Ticket discussion design

The Thread owns the discussion. Jobs remain the record of execution. A discussion entry can link to a Job without copying its status, evidence or result. Agents participate in the timeline, not through a separate chat panel or an Ask agent button.

## Six pull requests

1. **Comments and one timeline.** Store person comments and idempotency keys. Merge Job events at read time. A submitter's answer or send-back comment can start a Job in the same transaction. See [current behavior](../features/ticket-comments.md).
2. **Run context (done).** Each non-notebook claim takes a bounded, attributed snapshot of waiting notes. The prompt treats comments as untrusted input and excludes comments used as tasks. The timeline shows delivery. See [selection and limits](../features/ticket-comments.md#what-the-agent-sees).
3. **Notifications (done).** [Comment notifications](../features/ticket-comments.md#comment-notifications) group activity by recipient and ticket within five minutes. Opening a notice rechecks access.
4. **Mentions (done).** The server saves up to ten distinct [mentions](../features/ticket-comments.md#mentions) per comment. The timeline marks them and mentioned people get a grouped notice. Mentions grant no access and do not start project work.
5. **Read-only agent replies (done).** [Agent mentions](../features/ticket-comments.md#agent-replies) can request a tool-free reply. The timeline projects `agent_reply` from `factory_agent_replies` links and Job results rather than extending the comment table’s `CHECK` constraint.
6. **Mid-run steering (next-run slice done).** [Steer notes](../features/ticket-comments.md#steer-notes) wait for a claim on all harnesses. Live delivery starts with Pi. Only the authorized person can steer. Use `steer_note` and explicit delivery states (`pending`, `delivered`, `next_run`) so a retry cannot silently send instructions twice. Keep Stop and redirect separate.

Step 6 follow-up: a Worker with a live Pi session should poll the authenticated Worker API for pending notes, send them through Pi RPC and acknowledge delivery. Fence each note durably before sending so a lost acknowledgement or Worker restart cannot repeat it. Fall back to `next_run` when live delivery is known to be impossible. The `next_run` marker means the note is waiting for a claim, not that it has been delivered.
