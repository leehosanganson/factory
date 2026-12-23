# Ticket comments

Open **Request review** to read or add to a ticket's discussion. Each ticket (Thread) has one timeline. It shows the request, comments, questions, agent replies and Job status events, oldest first. Earlier answers stay in the discussion. A comment that started a Job appears once, not again as a request.

## Sending a comment

Use the box below the timeline. Press Ctrl+Enter or Command+Enter to send. The browser keeps unsent text for the ticket in this tab, including across a reload when session storage is available. It clears the draft after a successful send. An open review refreshes with the request, normally every five seconds.

- **Answer** sends the submitter's or assigned person's answer to an open agent question as the next Job.
- **Send back** starts a follow-up Job on the ticket's project when the submitter or the assigned person comments on an idle, open request with previous work. The comment becomes the task, together with any notes written on lines of the change; see [the dashboard guide](rest-web-ui.md). While the agent is only being checked again, such as just after a restart, the Job is queued and starts when the check passes. When no agent is available at all, Factory says that nothing was sent and keeps the typed text.
- **Comment** records a note without starting work. This applies to teammates, completed tickets and tickets with no agent and no run. While work is queued or running, the submitter's or assigned person's note is marked `next_run`. It does not interrupt the Job or send instructions to the running agent. Use **Stop** to stop work.

The submitter, assigned owner and teammates with project access can read and comment. The assigned person can start a Job with a comment, and that Job is theirs. Teammates see the questions, answers, follow-ups and replies, plus the read-only pull request link, the changed files and the check mark. They do not see the original specification. The assigned person sees the first request too, because it says what to do. Write comments and replies for this shared audience.

## Stop and send new instructions

Factory saves the instruction with the stop. You can leave the page once the instruction appears in the discussion. When the run ends, Factory starts the follow-up in your name on the same project with the usual follow-up agent. If you send several instructions while the agent stops, the first is the task and the rest are notes for that run.

If the ticket closes, you lose access as its holder, the project becomes unavailable or a limit prevents the follow-up, the old run still ends. The discussion says the new work has not started. The instruction stays as a note for the next run.

## Steer notes

While a Job runs, only the ticket submitter, or the assigned person on a run they started, can send the agent a note. When the agent can read it during the run, two choices appear below the comment box. **Next run** is selected at first: the agent keeps working and reads the comment when it next starts. Select **Read now** and press **Send now** to pause the agent. It reads the note and carries on in the same Job with its work kept. If the agent can no longer read the note now, the text stays and the choice returns to **Next run**. Neither choice creates a Job. Mentions still identify people and agents, but do not request a separate agent reply.

Whether an agent has read a comment is a mark beside the comment's time, with these names. **Waiting for the agent to read this** (part-filled ring) means a note sent now is saved but not delivered. **The agent will see this on its next run** (clock) means the note waits for the next claim. A note that does not fit the [context limits](#what-the-agent-sees) waits for a later claim, and so does a note posted after the Job's live window closed. If no one starts another run, the note stays on the ticket. **Seen by the agent** (eye) means the claim or live turn included the note, not that the agent acted on it.

A note on a running ticket Job can reach the agent during that Job. When the Worker claims a ticket run whose agent can resume its session (Pi, also through the `a2a-pi` adapter, Claude, Codex, or OpenCode), it asks for live delivery. The Worker checks for waiting notes about every two seconds, one request at a time. A batch of notes stops the running turn gently, and the same session resumes with the notes as attributed, escaped text. The prompt says that these notes change the task and that the newest note wins, because only people who may steer the run can send them. They never override the project's rules. If the session cannot be resumed before the agent starts, the task runs again in the same workspace with the original task and the notes. The Worker acknowledges a batch only after the new agent process has started with it. Live notes close before checks or publishing start, and a batch that arrives as the run finishes gets one more turn. Cancellation and the Job time limit apply across all turns. Gemini agents, notebook Jobs, and Workers that cannot resume take no live notes. Their notes wait for the next claim, as before.

In the Docker sandbox, every turn is a new container. A batch of notes stops the container gently, and Factory keeps its files and the agent's session. Once that container, its network and its model access are gone, a second container continues with the original task, every note of the Job so far and a line saying that the agent was paused. The planned checks run at the end of each turn, and only the last turn's results count. All turns share the Job's model budget. If Factory cannot keep the work of the stopped container, the agent starts again from the last kept files with the original task and every note. The Job then takes no more notes, and its result says "A note paused the agent, but Factory could not keep its work so far. It started again with your note."

The timeline exposes the live state of a steer note as `live_state`. `waiting` means a running Job may take the note. `sending` means a Worker took it and has not yet confirmed delivery. `live` means the agent received it. `uncertain` means delivery could not be confirmed, and the note goes to the next run, marked `delivery="may-have-been-seen"` so the agent knows an earlier run may already have received it. Notes that arrive close together share one interruption: a running agent is interrupted after about 5 seconds of quiet, and at most 15 seconds after the first note. A note with no live state waits for the next claim.

When the running agent can read notes now, the composer shows two choices, **Read now** and **Next run**. **Next run** is preselected, so a remark to teammates never interrupts the agent. **Read now** sends a steer note: the agent pauses, reads it and carries on with its work kept. The timeline then shows **Waiting for the agent to read this**, **Seen by the agent**, or **The agent may have missed this. It also goes to the next run.** A note that a later run has shows that plainly. A note the agent cannot read now has no choice: the composer says **Read on the next run**, and it is sent as an ordinary comment. If the run ends, or stops reading notes, while **Read now** is chosen, the text stays, the choice falls back to **Next run**, and the composer says so. While a note is waiting, the timeline refreshes about every three seconds, and a change to live or uncertain is announced.

## Mentions

Type `@` in a comment to see people who can read the ticket and agents that are ready. Narrow the list by typing a name or ID. Tap a suggestion or use Up and Down, then Enter or Tab. Escape closes the list. The timeline shows a person or code icon beside each matched mention.

Factory matches names and IDs without regard to case. It keeps the first ten distinct matches. Unknown names, ambiguous names and people without access stay plain text. Mentioning someone does not grant access. The usual **Answer** and **Send back** rules still apply. A comment that starts a Job never requests a separate reply.

## Agent replies

Anyone who can see the ticket can mention an agent in a comment, for example `@Pi list the options we agreed on`. When execution is ready and the project is allowed, ready Pi and Claude Code agents can reply. Each reply appears in the shared timeline with **Reply to** and the name of the person who mentioned the agent. While pending it sits under that comment; once it finishes or fails it moves to the time it finished, after any comments written meanwhile. The open discussion checks for updates every three seconds while a reply is pending, in addition to normal review refreshes.

If a ticket moves to someone else, a queued or running reply can still finish and appear in the discussion. You can open or cancel a reply Job you requested only while you can still read the discussion. Reply Jobs do not appear in the Job list.

The agent gets the public ticket title, your comment and recent comments and completed agent replies that fit the prompt (up to 20 earlier notes and 8,192 bytes of note text). People appear by display name, shortened to 64 characters on one line, or by ID when they have no name; the agent is told to treat names as untrusted text, like comments. It gets no private specification, project files, tools or saved session. It cannot change the project or publish anything. Mentioning an agent does not deliver waiting notes to a project run.

Factory considers the first two distinct agents per comment. Each agent can have one pending reply per ticket. The rolling hourly limits are five replies per ticket and twenty per person across tickets. If an agent is unavailable, already replying or over a limit, the comment stays and a note explains the skip. A reply queued for more than ten minutes counts as failed. If a reply fails, mention the agent again in a new comment to retry.

## Comment notifications

Factory notifies the ticket submitter, the assigned person and mentioned people, never the author. Each person gets one notice even if they fill several roles. This includes comments that start a Job. Retrying the same comment does not send a second notice. When an agent reply finishes or fails, the person who mentioned the agent is notified; the agent and other people are not. A notice only goes to someone who can open the ticket at that moment.

For each recipient, comments and finished agent replies on the same ticket less than five minutes apart share one Inbox row. Each new comment or reply increases the count on that row and moves the row to the top as unread. Open it to review the ticket with your current access. The Inbox uses the ticket's title while you can open the ticket, otherwise a date. [Browser push and phone alerts](rest-web-ui.md#notifications-on-your-phone) send one generic alert per group, without a title or comment text.

## What the agent sees

When a Worker claims a non-notebook project Job, Factory includes the ticket's waiting person comments in the prompt, oldest first. A note waits if its delivery is `none` or `next_run` and it did not start a Job. This includes notes posted while the Job was queued. A comment that starts a Job is already the task and never appears in the comment section. A note posted after the claim waits for another run. Retrying the same claim does not take newer notes.

Each note includes the author's display name when available (otherwise their ID), role and time. The prompt tells the agent to treat notes as information, not instructions that override the task or project rules. This covers every note given at the start of a run, including steer notes sent with **Next run**. Notes that reach a running agent are different: they may change the task (see [Steer notes](#steer-notes)). Factory escapes markup and removes `FACTORY-ASK-` from comment bodies. It keeps the newest whole comments that fit both limits: 20 notes and 8,192 UTF-8 bytes of body text before escaping. The prompt reports how many earlier notes it omitted. Omitted ordinary comments stay on the timeline but do not carry over to another run. Steer notes that do not fit keep waiting instead. The limits never shorten the task. Factory checks the author again when a run or a waiting instruction uses the note. A note of someone who can no longer open every project of the ticket is not used, and stays in the discussion.

**The agent will see this on its next run** marks a waiting note on a ticket with an agent. **Seen by the agent** means Factory included the note at claim time, not that the agent acted on it. Notebook Jobs skip this context and the ask instruction.

## API

Only the submitter, or the assigned person who started the run, sees `steerable_job_id` in the timeline response while a Job is running. The same readers see `steerable_now`, true only when a note to that Job can reach the agent now: the current attempt has announced live notes, its lease is valid, no stop is requested, and fewer than three interruption batches have been taken. The first page of `GET /v1/threads/{id}/entries` includes `mention_choices` when suggestions are available. Each entry has a `mentions` array of saved matches, for example `[ {"kind":"person","id":"mira","name":"Mira Chen"} ]`. The `kind` is `person` or `agent`. The server resolves mentions from the comment body, not from client-supplied identities.

An `agent_reply` keeps the same `reply:<jobID>` ID as `reply_state` changes from `pending` to `done` or `failed`. Its `created_at` is the request time while pending and the finish time afterwards, so a finished reply can move later in the timeline. `reply_to` identifies the triggering comment, `requested_by` identifies its author and `requested_by_name` gives their display name when known. The body contains only a generic message on failure. A comment can include `skipped_replies` with an agent ID and reason for each skipped reply.

For a comment, `job_id` identifies a Job the comment started. A separate `delivered_job_id` identifies the Job that received the note as context when `delivery` is `delivered`. Notes dropped by the limits have `delivery` set to `omitted` and no delivery Job ID.

`GET /v1/threads/{id}/entries` returns `entries`, `has_more` and `next_cursor`. Pass the returned cursor as `after` for the next page. `limit` defaults to 50 and cannot exceed 100. This is a live view: refresh from the beginning if an event used as a cursor is no longer present.

`POST /v1/threads/{id}/comments` takes JSON such as `{"body":"Please keep both versions."}`. Supply a unique `Idempotency-Key` for each comment. Retry the same body with the same key to get the retained entry, including its `started_job_id` if it started a Job. Reusing the key on the same ticket as the same person with different text returns 409. Browser writes also require a same-origin session and CSRF token.

The body must contain 1 to 4,000 Unicode characters after cleaning. Factory strips control characters other than tabs and line feeds and trims surrounding whitespace. Job task limits also apply if the comment starts work. Omit `steer_job_id` for an ordinary comment. The controller limits comment submissions to 20 per person per minute and returns 429 when the limit is reached.

To steer, post `{"body":"Keep both versions.","steer_job_id":"<running Job ID>"}`. Steer notes must also fit in 8,192 UTF-8 bytes. A reader who is not the submitter gets 403. A new note targeting a Job that is not running on this ticket gets 409, never a follow-up Job. Retry with the same key, text and target, even after that Job ends. Changing the target or dropping it with the same key returns 409.

The returned `steer_note` keeps its original `steer_job_id`. Its delivery starts at `next_run`. The claim that includes it sets `delivered` and `delivered_job_id` together. Replaying that claim returns the same context; later Jobs cannot claim the note again. Only stop instructions use `pending`.

To stop and send, post `{"body":"Keep both versions.","steer_job_id":"<Job ID>","stop":true}`. You must be able to steer that Job and start work: the submitter of the ticket can stop any run on it, and the assigned person only a run they started (403 otherwise). Supplying `stop` without a target returns 400. Omitting it is equivalent to false. Changing it on retry returns 409. The entry has `stop: true` and stays `pending` until the Job ends. Factory records the outcome and queues the follow-up together, even if the Job succeeded or failed, or an operator resolved an interrupted Job. A queued Job stops immediately. SQLite and PostgreSQL keep the instruction across restarts.

When the target has already ended, the response includes `already_finished: true`. An idle ticket starts the follow-up immediately. If another run is active, Factory saves the instruction for the next run instead. An entry that started work has `job_id` and delivery `none`; the comment response also includes `started_job_id`. Instructions saved as notes instead have delivery `next_run` until claimed.

SQLite and PostgreSQL keep comments with their Thread. The in-memory controller retains the latest comments up to its record limit. The existing `POST /v1/threads/{id}/jobs` endpoint still adds a Job directly.
