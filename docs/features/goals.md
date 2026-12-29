# Goals

A goal is a named group of related requests in one project. It shows how many of its requests are to do, done, in progress, awaiting review, stopped, or in need of attention, and lists the pull requests those requests produced. Goals are part of the REST service and the browser dashboard. The REST contract is in the [API specification](../openapi/rest-api-v1.json).

## Who can do what

- Any principal that can read a project can list and read its goals. Named submitters and operators can create goals; the legacy shared credential cannot.
- The creator, current owner or an operator can edit, close or reopen a readable goal (`can_edit`). Only the creator or an operator can delete it (`can_delete`). `created_by` appears only to the creator and operators.
- The owner of a request, or an operator, can attach it to a goal or detach it. The goal must be open and in the same project as the request.
- Deleting a goal detaches its requests; the requests themselves remain.

## Planning together

A goal editor can ask a person or an agent to plan an open goal. Factory creates a ticket called **Plan: <goal name>** with the description, due date and public titles of open tickets. Factory omits titles that would reveal the whole task and tickets with work in another project. Only one planning ticket can be open at a time. It does not count toward progress or the limit of 200 requests. People who cannot open the planning ticket still see the goal, without that plan.

If another plan is already open, restoring a notebook result that would reopen an earlier plan returns `409 plan_running` without changing the pages. If a new plan starts while the Worker restores the pages, the response is `200` with `ticket_reopened: false` and a message. The pages are restored but the earlier ticket stays closed.

Factory creates the planning ticket and queues the agent together. If the queue is full, no ticket remains and you can choose another planner. Tickets it hands in are **proposals**, not work orders. A suggested assignee starts nothing. Notes are saved as usual. The discussion gives the number of suggestions and explains refusals without naming the tickets. Only people who can open the planning ticket see its proposals on the goal. An editor who can see a proposal can accept it, dismiss it or restore it. Acceptance creates one unassigned Todo for the editor and credits the agent. Another click, even by another editor, returns the same ticket.

An agent mentioned in a comment on a planning ticket can only reply. It cannot hand in notes or tickets in that reply.

People can plan on every store. Agent planning needs PostgreSQL and a connected Worker that can hand in tickets. The goal detail reports this as `can_plan_with_agents`. It also shows the open `plan` or null and visible pending `proposals`. The list shows `plan_state` (none, working or review) and the number of visible proposals.

## Progress and pull requests

In goal detail, `goal.blocked_count` counts visible tickets [waiting for other tickets](thread-model.md#waiting-for-other-tickets). Each ticket’s `blocked_count` counts its unfinished blockers. This does not change progress.

The server counts each request once using its [ticket state](rest-server-operations.md#ticket-state). Only explicit completion or approval counts as `done`. Work ready for review and stopped work have their own counts (`review` and `stopped`). The `needs_attention` count includes failed runs and requests that need attention. Working and queued requests count as `in_progress`. A request waiting for a private answer also counts as in progress for everyone, so the counts cannot reveal a hidden question. An open ticket with no run uses the ticket text for its title. It counts as `todo` until its owner starts work, then as `in_progress`.

Pull requests are listed for requests that finished successfully. Members see each request's title; otherwise the title is blank. The goal page shows the same progress and pull requests to every viewer who can read the goal.

## Endpoints

- `GET /v1/goals`, optionally with one `project` query value; without it, every readable goal is listed.
- `POST /v1/goals` creates a goal from `project`, `name`, and optional `description`, `owner` and `due_date` fields.
- `GET /v1/goals/{id}` returns the goal, its progress, its requests, and its pull requests.
- `POST /v1/goals/{id}/plan` takes `assignee_kind` (person or agent) and `assignee` (ID). Supply an `Idempotency-Key`. An open plan, closed goal or unavailable agent returns 409.
- `POST /v1/goals/{id}/plan/send-back` takes `plan_id` (the planning ticket’s `thread_id`) and a `comment` and requires an `Idempotency-Key` header. A new comment returns 409 and starts nothing if the ticket is no longer the open plan or a run is queued or running. Retry the same comment with the same key on the same plan to avoid starting another run. The planning ticket's submitter or assigned person can use it like [Send back](ticket-comments.md#sending-a-comment). New suggestions join the pending ones. The goal's `plan` has `can_send_back`, which is true for the people who can use it once an agent has worked on the plan.
- `POST /v1/goals/{id}/proposals/accept` takes an array of proposal IDs in `ids` and an `Idempotency-Key` header. Each ID counts once. Check both `tickets` and `failed`. If the goal fills up, the remaining proposals stay pending.
- `POST /v1/goals/{id}/proposals/dismiss` and `POST /v1/goals/{id}/proposals/restore` take the same `ids` field. Both check access to the original planning ticket, even after completion, and return 404 if nothing changed. Dismissal records who dismissed the proposal and when.
- `PUT /v1/goals/{id}` accepts any of `name`, `description`, `closed`, `owner` and `due_date`. An omitted field keeps its stored value, so people changing different fields do not undo each other. For the owner or date, an empty string or `null` clears it. `DELETE /v1/goals/{id}` removes the goal.
- `PUT /v1/threads/{id}/goal` attaches a request with `{"goal_id": "<id>"}`, or detaches it with `{"goal_id": null}`. Omitting `goal_id` is rejected.

The owner is one enabled submitter or operator, given by principal ID. The response includes `owner` (empty if unassigned), `owner_name` (a display name, “Someone” if unknown, or empty if unassigned) and `due_date` (a calendar date in `YYYY-MM-DD` form or `null`). Neither field is set by default through the API. Removing someone leaves their assignment in place, but they cannot be picked again.

The browser dashboard uses the same routes under `/ui/api/v1`. Writes from the browser carry the session CSRF token.

Limits and errors:

- A goal holds up to 200 requests. Attaching another returns `409 goal_limit`.
- Factory holds at most 500 goals across all projects. Creating another returns `409 goal_limit`.
- Changing or clearing a planning ticket’s goal returns `409 plan_goal_fixed`. Deleting the goal still works. A late hand-in cannot start work.
- A closed goal rejects new attachments with `409 goal_closed`.
- A request attached to a goal in a different project is rejected with `409 goal_project_mismatch`.
- Changing or deleting a readable goal without the corresponding permission returns `403 goal_forbidden`.

## Dashboard

- The **Goals** link in the sidebar opens the list, with a project filter and a **Show closed goals** toggle. **New goal** opens a form for the project, goal name, optional description, owner and due date. You start as owner and can pick another person or **No one**; the hint on the goal name says everyone on the project can see it.
- The list shows what each goal needs next, its owner and its due date. What comes next is the first of these that is true: tickets that need attention, proposals to review, a plan that is being made, results to review, then work in progress and to do. A goal without tickets says **Assign a planner** to people who may edit it. Open goals come first, soonest due first and undated last. Ties put goals needing attention first. Only open goals past their due date say **Overdue** in amber. Closed goals are marked when shown. If the list or a goal cannot load, choose **Try again**.
- A goal page shows a bar with how much is done, such as **2 of 5 done**, and the nonzero request counts by status icon; hover over a count for its meaning. Its requests follow, with work that needs you first: requests that need attention, then ready to review, working or queued, to do, stopped and done. Every request you can open is a link; the response says which in `can_open`. It lists pull requests when available. Each request shows when it last changed. For a request you can open that is already loaded on the board, the row also shows the known agent and owner as faces. Editors can change the owner and date in place, use **Edit goal**, and close or reopen the goal. Only the creator and operators see **Delete goal**.
- **Planner** on an open goal gives its planning to a person or, where the server can, an agent. From then on the goal page shows who plans, with a link to the planning ticket, and how far the plan is. If a working plan is outside the loaded board tickets, the visible goal page checks for changes about every 15 seconds. When an agent planner waits for an answer, **Answer** opens that ticket. When it failed, stopped or finished, **Send back** takes a comment and starts it again; only the person who asked for the plan or holds its ticket sees it.
- **Proposed tickets** lists what the planner suggests. Select a title to read its text in place. Tick what you want and choose **Add tickets**; nothing is ticked beforehand, and nothing starts by adding it. When some cannot be added, the others are, and each one left keeps its tick and says why. The cross on a row dismisses it, with **Undo**. The face on a row is the person or agent that the planner has in mind. A closed goal, and people who may not edit the goal, show the proposals to read only.
- The **+** beside **Tickets** opens **New ticket** with the goal and its project filled in. If you already have an unsent draft there, it stays as it is and offers to move to the goal.
- **This week** links to your open goals in **Coming up** alongside dated notes. The current week includes overdue goals and those due today through seven days from today in your time zone (`due_goals` in `GET /v1/digest`).
- The **New ticket** dialog has an optional **Goal** picker when the project has an open goal, with **No goal** first. The goal is attached after the draft is created and queued, so a failed attach leaves the request in place and shows a notice. If the goals cannot be loaded, the picker says so and offers **Try again**, which loads them again; the button is disabled while the load runs.
- A ticket shows its goal below the status. The ticket's owner, or an operator, can select it, or **Add ticket fields** and then **Goal** when there is none, pick a different open goal under **Change goal** and press **Save goal**. The button stays disabled until a different goal is chosen.

## Storage

Goals are durable in the SQLite and PostgreSQL stores, added by migration `0029_goals.sql` and `0030_goals.sql` respectively. Migrations `0046_goal_owner.sql` (SQLite) and `0047_goal_owner.sql` (PostgreSQL) leave existing goals without an owner or due date. Planning tickets use SQLite migration `0061_goal_plans.sql`. PostgreSQL migration `0068_goal_plans.sql` adds planning tickets and proposals. The memory store keeps goals only for the life of the process.
