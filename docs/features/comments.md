# Ticket comments

Each ticket has one discussion for people and agents.

## Who sees what

To read or write in the discussion, you must be able to open the ticket's project and every project its runs used. Only the creator and current owner see the first task in the discussion.

People with the ticket open see who else has it open or is typing, but never unsent words.

## What a comment does

| Situation | Effect |
| --- | --- |
| Creator or owner, idle ticket with an agent or earlier run | Starts a follow-up run with the comment as its task |
| An agent waits for an answer | Answers it and continues the work |
| A run is queued or running | Waits for the next run |
| The comment names an agent | Asks that agent for a reply; starts no run |
| The ticket waits for another ticket | 409 `thread_blocked` when it would start a run |
| Written by someone else, or the ticket is complete | Recorded only |

`"start": false` starts no run and requests no reply. A later run can still read the comment. Limit: 4,000 characters, 20 comments per person per minute.

## Send a note to a running agent

Only the creator, or the owner for a run they started, can do this.

| Choice | Effect |
| --- | --- |
| **Later** (default) | The agent reads the note at its next run |
| **Interrupt** | The agent pauses, reads the note and continues in the same run |
| Stop with an instruction | The run ends and a new run starts with the instruction |

- An interrupting note may change the task. The newest note wins, but project rules still apply.
- Notebook runs, Gemini and Workers that cannot resume a session cannot be interrupted; their notes wait.
- One run takes at most three interruptions. Notes sent within seconds share one.
- If no new run can start after a stop, the run still ends and the instruction waits as a note.
- If Factory cannot keep the work of an interrupted sandbox, the agent restarts from the last kept files. The result says so.

Exact states and API: [Live notes](../reference/live-steer.md).

## Mentions

`@` names a person, an agent or an [asset of the project](rest-web-ui.md#asset-ids). Factory keeps the first ten matches. Unknown or ambiguous names, and people without access, stay plain text. A mention never grants access.

## Agent replies

Anyone who can comment can ask an agent for a reply. The agent works in a temporary copy of the project, with the tools it has in a run.

**Privacy:** everyone who can open the ticket reads the reply. If the person who asked can change the ticket, the agent sees its full text and could repeat private parts. Factory tells it not to, but cannot guarantee that.

**Side effects:** file changes in the copy are discarded and never published. Without a sandbox, the agent has the rights of its Worker; what it does outside the copy remains.

| Limit | Value |
| --- | --- |
| Agents asked by one comment | 2 |
| Replies in progress for each agent and ticket | 1 |
| Replies in an hour | 5 for each ticket, 20 for each person |
| Time in the queue | 10 minutes, then the reply fails |

To try again, mention the agent in a new comment. What the agent reads, and how it makes notes and tickets: [Agent context](../reference/agent-context.md).

## Notifications

The creator, the owner and mentioned people get a notice of a comment, except its author. A finished or failed reply notifies only the person who asked for it. Only people who can open the ticket at that moment get one.

Notices of one ticket less than five minutes apart share one Inbox row. Push messages never contain a title or comment text.
