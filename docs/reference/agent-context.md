# Agent context and hand-ins

What an agent on a ticket reads, and the notes and tickets it can make.

## What an agent reads

| Source | Run | Reply to a mention |
| --- | --- | --- |
| [Its role and instructions](../features/rest-worker.md#what-an-agent-is-told) | Yes | Yes |
| The ticket's task | Yes | Full text only if the person who asked can change the ticket; otherwise the title |
| Comments that no run has read yet | Yes | — |
| Recent comments and finished replies | — | Yes, with the last run's answer |
| [Notes and finished tickets of the project](../features/notebooks.md#notes-for-the-projects-agents) | Yes | Yes |
| Project files | The ticket's working copy | A temporary copy, with the ticket's earlier work if that is on the same Worker and no run is active |

Notebook runs get no ticket comments. A Worker that is too old for reply copies gives the agent no files, notes or tools; there only Pi and Claude Code can reply.

## Limits

| Limit | Value |
| --- | --- |
| Comments in a prompt | The newest 20 |
| Comment text in a prompt | 8,192 bytes (UTF-8); whole comments only |
| Display name in a reply prompt | 64 characters |

The prompt says how many comments were left out. An ordinary comment that is left out does not come back in a later run; a [note to a running agent](../features/comments.md#send-a-note-to-a-running-agent) does.

## Trust

- Names, comments and ticket text are untrusted. Factory escapes their markup and tells the agent that comments are information, not commands.
- Only an interrupting note may change the task, because only people who control the run can send one.
- Access is checked again when the prompt is made. A comment whose author can no longer open every project of the ticket is left out.
- A reply fails if the person who asked can no longer open the ticket.

## Notes and tickets from an agent

An agent can make notes and tickets when you ask for them in a run or a comment. It acts with the rights of the person who started the run or wrote the comment, as they are when the agent is done.

Requirements: PostgreSQL, an up-to-date [Worker](../features/rest-worker.md#new-notes-and-tickets), and Claude, Codex, Gemini, OpenCode or Pi.

| Limit for one run | Value |
| --- | --- |
| New notes | 5 |
| New tickets | 10 |
| All text together | 512 KiB |
| Starts by agents in a row | 5, then a person must start the next |

- Everything stays in the ticket's project. An agent cannot edit, close, approve or merge tickets.
- A new ticket waits in Todo without an agent unless the agent assigns it.
- A refused file is listed under **Not made** with the reason. The rest of the run counts as usual.
- A failed or stopped run makes nothing.
- A check makes nothing. On a [planning ticket](../features/goals.md#planning), tickets become proposals, and a reply can make nothing at all.
- Runs of a schedule follow the same rules for the person who owns the schedule.

## Assignment by an agent

An agent can give an open ticket to a person, another agent or itself. **The assigned agent starts at once**, as the person who asked for the work. That person can open, stop and approve it.

The assignment is refused when:

- the person who asked may not change the ticket;
- the ticket is complete, has work in progress or waits for an answer;
- a build or check step is active: only a person changes steps;
- an agent would start on a ticket that waits for another ticket or comes from a GitHub issue;
- a reply tries to assign the ticket it was asked on.

The receiving ticket takes the sending ticket's owner if nobody chose or cleared its owner, and that person is enabled and can open all its projects.
