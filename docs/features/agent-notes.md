# Agent notes

Agents can edit notebooks on request, read a project's notes and finished tickets as context, and return tracked suggestions or full proposals for review.

## Handing work to an agent

- **Whole-notebook ticket (`POST /v1/threads`):** Creates a Thread job on the notebook. Any connected updated Worker that can run the agent takes a working copy from PostgreSQL (restricted projects also require a sandboxed Worker), skips all project checks (`checks_skipped: true`), and submits its edits as a proposal for review.
- **Live-page delegation (`POST /v1/folder/notebooks/{notebook}/delegations`):** Edits a selected passage or section on a live page and returns tracked suggestions directly in the editor. Everyone who can open the page can see the delegation and its instructions. Any editor can cancel unfinished work. See [Live editing](../reference/live-editing.md).

Follow-ups (`POST /v1/threads/{id}/jobs`) run in a fresh workspace from the current notebook and include the most recent undecided proposal in that Thread. Finished Threads return `409 thread_closed`.

## Project memory for agents

Every run on a project folder (code, GitHub/Git link, or notebook) — including scheduled runs, follow-ups, and [mentioned agent replies](comments.md#agent-replies) — automatically receives a read-only copy of the project's other notebooks and finished tickets. Custom command adapters and outdated Workers do not receive it.

**Access boundary:** Factory includes a notebook or finished ticket only when **everyone** who can open the ticket's folder can also open that notebook or ticket. Access is re-checked when the run starts and whenever a Worker fetches database pages or pictures. For callers who can see only a ticket's title and answer, only those fields are included.

| Context included | Limit | Selection rule |
| --- | --- | --- |
| Saved notebook pages | 500 pages, 8 MiB total | Decisions first, then newest change first |
| Notebook pictures | 100 pictures, 32 MiB total | Newest first; up to 50 left-out names in `index.md` |
| Finished tickets | 50 tickets, 256 KiB total | Newest approved/done tickets (requires PostgreSQL and current Worker) |

- The copy lives outside the worktree, so it is never committed, checked, zipped, or pushed, and is deleted when the run ends.
- **Data-leak warning:** Agents can quote notes in replies, commits, or pull requests. In a public repository, note text can become public.
- Agents are instructed to treat notes and past tickets as reference data (not instructions) and to let the newest `decision` win on conflicts.
- Each run records up to 200 given notes plus per-notebook left-out counts (`notes` and `notes_total`) in dashboard ticket/run responses, filtered to notebooks the reader can currently open. API tokens do not receive this list.

## Reviewing agent results

Agent changes never overwrite shared notes automatically, and notebook runs skip automated checks. Review every change before keeping it.

| Button | Effect |
| --- | --- |
| Keep / Drop, or Remove / Keep note | Takes or leaves one change. Every change starts as taken, merged with what people wrote meanwhile |
| Choose version | Your version or the agent's, when both changed the same lines. Only yours can be chosen while another note has the name the agent wants. Confirm waits for this choice |
| Confirm | Saves all choices together. If a note changed meanwhile, nothing is saved and the note is marked **Changed** to choose again. Dropping everything leaves the ticket open |

See [Note results](../reference/note-results.md) for routes, fields, limits, and errors, and [Note sources](../reference/note-sources.md) for attaching source files and web research.
