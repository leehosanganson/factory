# Tickets and runs

A ticket (`Thread` in the API) holds a task, an owner, an agent, a [discussion](comments.md) and its runs. A run is a `Job`. A successful run never approves or completes its ticket: a person does, except when its pull request is merged.

## Status

| API status | Meaning |
| --- | --- |
| `todo` | No run yet, or a person has the current step |
| `in_progress` | A run is queued or running |
| `needs_answer` | An agent asked a question |
| `need_attention` | A run was interrupted and an operator must check it |
| `done` | The last run ended; `completed_at` says whether the ticket itself is complete |

The latest run decides the status. A successful run that waits for review is `done` but not complete.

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

Assigning an agent to an idle, open ticket **starts a run at once** as the person who assigned it, also after earlier runs. The run gets the first run's task, or the ticket's task when there is none.

| Situation | Result |
| --- | --- |
| A run is going, or a question waits | Only the next agent changes |
| The ticket waits for another ticket | The start is saved and follows later |
| `"start": false` | The agent is set and nothing starts |
| The agent is cleared | No run is canceled, except a queued build or check, which is skipped |
| The agent is not ready | The run waits in the queue |

Two agents can share a ticket: [build and check](../reference/ticket-build-check.md).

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

A ticket can hold up to 30 ordered tasks, each for one person or nobody. A ticket with an open task cannot be completed or approved.

**Known gaps:** tasks exist only in the API and the agent tools, not in the web app. An agent cannot be given one, and a ticket cannot have both tasks and a build and check.

API: [assign](../reference/ticket-assignment.md), [states](../reference/ticket-api.md).
