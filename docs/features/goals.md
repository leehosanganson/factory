# Goals

A goal groups the tickets of one project under one outcome and counts their progress. A person or an agent can plan its tickets. Routes: `/v1/goals` in the [HTTP API](../openapi/rest-api-v1.json).

## Who can do what

| Action | Who |
| --- | --- |
| Read a goal | Anyone who can open its project |
| Create a goal | A named submitter or operator, not the shared API key |
| Edit, close, reopen or plan it; accept, dismiss or restore proposals | Its creator, its owner, an operator |
| Delete it | Its creator, an operator |
| Add or remove a ticket | The ticket's submitter or owner, an operator |
| Send a plan back | Someone who can edit the goal and the planning ticket |

- Counts, dates, tickets and pull requests leave out every ticket the reader cannot open. The same goes for plans and proposals.
- The owner must be an enabled person who can open the project. Removing an account leaves its goals assigned to it.
- Deleting a goal keeps its tickets. Closing one keeps them attached and blocks new ones.
- A [connected agent](../guides/connected-agents.md) can read, create and edit goals and attach tickets. It cannot delete or plan goals or handle proposals.

## Progress

Each ticket except a planning ticket counts once, by its [state](rest-server-operations.md#ticket-state).

| Count | Tickets |
| --- | --- |
| `backlog` | In the backlog |
| `todo` | No work started |
| `in_progress` | Queued, working, or waiting for GitHub |
| `needs_attention` | Failed, or needs an answer or a decision |
| `review` | Run finished, not approved |
| `stopped` | Run stopped |
| `done` | Completed or approved by a person |

A private question counts as `needs_attention` only for the ticket's submitter and owner. Others see `in_progress`. A ticket that [waits for others](thread-model.md#waiting-for-other-tickets) keeps its own state.

## Planning

1. An editor picks a planner. Factory creates the ticket **Plan: <goal name>** with the description, due date and titles of open tickets, and queues an agent at once.
2. The agent hands in a note and proposed tickets. Proposals start no work.
3. An editor accepts proposals. Each becomes a Todo ticket owned by that editor. Its suggested agent is not started.
4. To change the plan, send it back with a comment. New proposals join those still open.

Rules:

- Planning by an agent needs PostgreSQL and a connected, current Worker with a ready agent. A person can plan with any store.
- A goal has one open plan at a time.
- The planning ticket leaves out titles that would reveal a whole task, and tickets with work in another project.
- An agent mentioned on a planning ticket can only reply. It cannot hand in notes or tickets.
- A proposal's checks become the ticket's success criteria when the line `Done when:` is followed by 2–5 lines that start with `- `, up to 500 characters each, and then by nothing or `Result:`. Otherwise they stay in the text.

## Limits and errors

| Limit | Value |
| --- | --- |
| Goals on one server | 500 |
| Tickets in one goal | 200 |
| Name | 1–80 characters |
| Description | 1,000 characters |

| Error | Cause |
| --- | --- |
| `403 goal_forbidden` | You may only read the goal |
| `409 goal_limit` | The server or the goal is full |
| `409 goal_closed` | The goal is closed |
| `409 goal_project_mismatch` | The ticket is in another project |
| `409 plan_running` | The goal has an open plan. Or a notebook restore would reopen an older plan |
| `409 plan_goal_fixed` | A planning ticket cannot move |
| `409 plan_changed` | The plan you sent back is no longer open |
| `409 agent_unavailable` | The chosen agent cannot plan now |

Accepting several proposals can succeed in part: check both `tickets` and `failed` in the answer.

The memory store loses goals when the server stops. SQLite and PostgreSQL keep them.
