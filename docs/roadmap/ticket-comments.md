# Ticket discussion design

The Thread owns the discussion. Jobs remain the record of execution. A discussion entry can link to a Job without copying its status, evidence or result. Agents participate in the timeline, not through a separate chat panel or an Ask agent button.

## Six pull requests

1. **Comments and one timeline.** Store person comments and idempotency keys. Merge Job events at read time. A submitter's answer or send-back comment can start a Job in the same transaction. See [current behavior](../features/ticket-comments.md).
2. **Run context (done).** Each non-notebook claim takes a bounded, attributed snapshot of waiting notes. The prompt treats comments as untrusted input and excludes comments used as tasks. The timeline shows delivery. See [selection and limits](../features/ticket-comments.md#what-the-agent-sees).
3. **Notifications (done).** [Comment notifications](../features/ticket-comments.md#comment-notifications) group activity by recipient and ticket within five minutes. Opening a notice rechecks access.
4. **Mentions (done).** The server saves up to ten distinct [mentions](../features/ticket-comments.md#mentions) per comment. The timeline marks them and mentioned people get a grouped notice. Mentions grant no access and do not start project work.
5. **Agent replies (done).** [Agent mentions](../features/ticket-comments.md#agent-replies) can request a reply. The agent works in its own copy of the project, and only its text comes back. The timeline projects `agent_reply` from `factory_agent_replies` links and Job results rather than extending the comment table’s `CHECK` constraint.
6. **Mid-run steering (next-run slice done).** [Steer notes](../features/ticket-comments.md#steer-notes) wait for a claim on all harnesses. Live delivery starts with Pi. Only the authorized person can steer. Use `steer_note` and explicit delivery states (`pending`, `delivered`, `next_run`) so a retry cannot silently send instructions twice. Keep Stop and redirect separate.

Step 6 follow-up (Worker side done): a Worker polls the authenticated Worker API for pending notes, stops the running turn for a batch, resumes the session with the notes and acknowledges delivery once the new process starts. Sandboxed runs take notes too: the Worker stops one container and continues in another, and it acknowledges the batch once the new container has started. Fence each note durably before sending so a lost acknowledgement or Worker restart cannot repeat it. Fall back to `next_run` when live delivery is known to be impossible. The `next_run` marker means the note is waiting for a claim, not that it has been delivered.

## Live steer state machine

A steer note keeps `delivery` (`next_run`, `delivered`) as today and adds `live_state`, `live_generation` and `live_batch` on the entry. `delivery` stays `next_run` until a claim or a live acknowledgement delivers the note, so no existing reader changes meaning. The `delivery` CHECK constraint is not widened, which avoids rebuilding the SQLite table and its board triggers.

States, as stored in `live_state` (NULL means an ordinary note that waits for a claim):

- `waiting`: the note targets a running Job whose current attempt announced `live_notes`. Nothing has been sent. Shown as "Waiting for the agent to read this".
- `sending`: a Worker took the note in batch `live_batch` under claim generation `live_generation`, before it touched the agent. Shown as "Waiting for the agent to read this". Only that generation can acknowledge it.
- `live`: the same batch was acknowledged as delivered to the agent. `delivery` is `delivered` and `delivered_job_id` is the Job. Shown as "Seen by the agent".
- `uncertain`: a `sending` batch was lost, because its generation ended, its Job stopped running, the acknowledgement was refused, or the Job was cancelled while it was in flight. The note waits for the next claim, which delivers it as ordinary context. Shown as "The agent may have missed this. It also goes to the next run."

Who moves each state:

- The store sets `waiting` when a steer note is saved for a Job whose current attempt has the capability. Otherwise the note stays `next_run` with a NULL `live_state`, as today.
- The Worker moves `waiting` to `sending` by calling take with its attempt handle. The store does this in one transaction that also checks the attempt generation, owner token, lease, Job status, and that no cancellation is requested. Take takes every waiting note of the Job, so notes that arrive together share one interruption. Repeating take while a batch is `sending` for the same generation returns the same batch.
- The Worker moves `sending` to `live` with an acknowledgement that names the batch. The store refuses an acknowledgement unless the attempt holds that batch in `sending` or `live`, so an acknowledgement for an `uncertain` batch, a batch returned to `next_run`, or a stale generation fails with a conflict. Repeating the acknowledgement of a `live` batch is a no-op.
- The Worker moves `sending` back to NULL, meaning ordinary `next_run`, when it reports that the batch was not delivered before any agent input was sent. This is the safe fallback. The note keeps its place for the next claim.
- Take converts a Job's `waiting` notes to ordinary `next_run` (NULL) and returns nothing when the interruption limit is reached. The limit is 3 batches per Job, counted by the highest `live_batch`. The Worker also sends a close request, which converts `waiting` to NULL, before checks or publishing begin. A close that the store cannot record is retried a few times with a growing delay; if it still fails, the Worker logs it, and the notes read as waiting until the Job ends.
- A non-final take settles first. It returns nothing until the newest waiting note is 5 seconds old, or the oldest is 15 seconds old, so notes that arrive together share one interruption. A final take, sent when the agent's turn has ended, does not wait.
- A new claim for the same Job (a new generation) converts any `sending` note to `uncertain`, then delivers `next_run` and `uncertain` notes through the ordinary claim, which clears `live_state`. An `uncertain` note reaches the claim prompt with `delivery="may-have-been-seen"` and a sentence telling the agent that an earlier run may already have received it. The field is sent only to Workers that announced `live_notes`; other Workers never receive it.
- Reads write nothing. A `sending` note whose attempt is gone (its generation changed, its lease expired, or its Job is no longer running) reads as `uncertain`, and a `waiting` note whose Job has no live lease reads as an ordinary `next_run` note. The same rule works with a read-only database role. Finishing an attempt, a claim, a take and a close store the change in their own transactions.

Crash points, and what each one guarantees:

- Crash before take commits: no note is `sending`. Nothing reached the agent. The notes stay `waiting` and the Job's next attempt or the next claim delivers them.
- Crash after take commits, before the Worker sends: the batch stays `sending` for a dead generation and is read as `uncertain`. It goes to the next claim, labelled, never silently dropped.
- Crash after the agent received input, before the acknowledgement: the same as above. It can reach the agent twice, but the timeline says it could not be confirmed.
- Acknowledgement lost: the Worker retries it with the same batch. The first success sets `live`, and the retry is a no-op. If the Job ended first, the store refuses the acknowledgement, and the note is `uncertain`.
- Worker restart: its lease expires. A running Job is not reclaimed, so its `sending` notes read as `uncertain` as above, and the Job's own finish stores that state.
- Cancellation: take refuses while cancellation is requested, so a waiting note never starts a batch after a cancel. A batch already sent is `uncertain` after the Job ends. The cancellation still ends the Job. The Job time limit still covers the whole Job, and it is not extended by a note.
- Completion: take and finish both check the attempt fence in the store's transaction. Whichever commits first wins. If the finish wins, take refuses and the note becomes ordinary `next_run` through the ordinary terminal read.
- Sandboxed run, crash between two containers: the next run starts from the worktree and session as they are, with the first container's work once Factory has kept it. The batch reads as `uncertain`, as above.
- Sandboxed run, second container does not start: the Worker reports the batch as not delivered, the note returns to `next_run`, and the Job fails.
- Sandboxed run, the stopped container's work cannot be kept: the agent starts again in a new container from the last kept worktree, with the original task and every note of the attempt. The batch is acknowledged once that container has started. The attempt takes no more notes, and the result carries a limitation that says so.
- Two notes close together: they are taken together in one batch, so the agent sees one interruption.

Fallback and limits: a note that cannot go live waits for the next claim, as it does today. Live delivery is never attempted for notebook Jobs or for a Worker without the capability. Pi, Claude, Codex and OpenCode can resume a session, on the Worker's host and in the Docker sandbox. A person's stop and the Job time limit win over a note at any moment, also while a sandboxed run hands back its work. Gemini cannot resume and is excluded.
