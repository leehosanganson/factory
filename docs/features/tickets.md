# Tickets and runs

A ticket (`Thread`) holds work, an owner, an agent, a [discussion](comments.md) and runs (`Job`). A person completes it unless its pull request merges.

## Status

| API status | Meaning |
| --- | --- |
| `todo` | No run yet, or a person has the current step |
| `in_progress` | A run is queued or running |
| `needs_answer` | An agent asked a question |
| `need_attention` | A run was interrupted and an operator must check it |
| `done` | The last run ended; `completed_at` says whether the ticket itself is complete |

A run awaiting review is `done`, not complete. An unanswered question outranks later work on other tasks.

## Permissions

| Action | Creator | Current owner | Operator | Others with project access |
| --- | --- | --- | --- | --- |
| Read the title, results and discussion | Yes | Yes | Yes | Yes |
| Read the first task text | Yes | Yes | With an API token only | No |
| Comment | Yes | Yes | Yes | Yes |
| Change, assign, approve or complete | Yes | Yes | Yes | No (404) |
| Start work with a comment | Yes | Yes | Only as creator or owner | No |
| Send a note to a running agent, or stop it with one | Every run | Runs they started | Only as creator or owner | No |

People without project access get 404. Assignment gives no access to other tickets or projects. Access to the details of each run: [Who can use a Thread](../reference/ticket-api.md#permissions).

## Assign an agent

Assigning an idle, open ticket starts work as the caller, with the first run's task or ticket text.

| Situation | Result |
| --- | --- |
| A run is going, or a question waits | Only the next agent changes |
| The ticket waits for another ticket | The start is saved and follows later |
| `"start": false` | The agent is set and nothing starts |
| The agent is cleared | No run is canceled, except a queued build or check, which is skipped |
| The agent is not ready | The run waits in the queue |

## Run without publishing

`"no_publish": true` starts one agent on a code project without a commit or pull request, for a design or an investigation. Set it when the run starts.

- Changed project files may be lost. Ask the agent to return the files you need.
- Approval accepts only the answer. An earlier pull request stays as it is.
- Corrections, answers, retries and runs that the agent hands on keep the choice. A separate new run publishes again.
- Not for notes, a build and check, or a pull request update.

## Wait for other tickets

An unstarted ticket can wait for up to 20 unfinished tickets of the same project. It cannot start or complete until the last one is completed or removed.

- A run that awaits review, a failed run and a closed goal do not release it.
- Assigning an agent saves the start. Factory then starts it as the person who asked, after checking their account and access again. Work for a person never starts by itself.
- Changing the owner, clearing the agent or `"start": false` cancels the saved start.
- Reopening a blocker holds only a ticket that has not started.

## Tasks in a ticket

Choose **Add a task** on a ticket. Write one line, choose **Who** and press Enter. A ticket holds up to 30 tasks, each for nobody, a person or an agent. Agent tasks need PostgreSQL and a compatible Worker.

- **When** waits for all earlier tasks by default. Choose **No wait** or select the tasks that must finish first. Moving a task changes its place, not what it waits for.
- **Start** gives agents their turns, one at a time. **Stop** pauses the list. Answer a question above the tasks. If a run fails, choose **Try again**.
- Choose **Complete task** when you finish your part. Somebody may need to start the agents again. Open tasks block approval and completion, even after merge.
- Removing a task passes its waits to the tasks that needed it. A task with runs cannot be removed: skip it.
- Agents can [append tasks](../reference/agent-results.md#new-notes-and-tickets) without approval. Each names its author. After ten additions by agents, including removed tasks, a person must assign the rest.
- Open agent tasks block assignment and direct runs except a requested pull request update while no task runs.
- Failed checks and requested changes on a task's pull request neither reopen it nor start corrections. A person arranges the fix.
- [Build and check](../reference/ticket-build-check.md) has separate correction rules and two read-only tasks.

API: [assign](../reference/ticket-assignment.md), [states](../reference/ticket-api.md).
