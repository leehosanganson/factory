# Goals

A goal is a named group of related requests in one project. It shows how many of its requests are to do, done, in progress, awaiting review, stopped, or in need of attention, and lists the pull requests those requests produced. Goals are part of the REST service and the browser dashboard. The REST contract is in the [API specification](../openapi/rest-api-v1.json).

## Who can do what

- Any principal that can read a project can list and read its goals. Named submitters and operators can create goals; the legacy shared credential cannot.
- The creator, current owner or an operator can edit, close or reopen a readable goal (`can_edit`). Only the creator or an operator can delete it (`can_delete`). `created_by` appears only to the creator and operators.
- The owner of a request, or an operator, can attach it to a goal or detach it. The goal must be open and in the same project as the request.
- Deleting a goal detaches its requests; the requests themselves remain.

## Progress and pull requests

The server counts each request once using its [ticket state](rest-server-operations.md#ticket-state). Only explicit completion or approval counts as `done`. Work ready for review and stopped work have their own counts (`review` and `stopped`). The `needs_attention` count includes failed runs and requests that need attention. Working and queued requests count as `in_progress`. A request waiting for a private answer also counts as in progress for everyone, so the counts cannot reveal a hidden question. An open ticket with no run counts as `todo` and uses the ticket text for its title.

Pull requests are listed for requests that finished successfully. Teammates see each request's title; otherwise the title is blank. The goal page shows the same progress and pull requests to every viewer who can read the goal.

## Endpoints

- `GET /v1/goals`, optionally with one `project` query value; without it, every readable goal is listed.
- `POST /v1/goals` creates a goal from `project`, `name`, and optional `description`, `owner` and `due_date` fields.
- `GET /v1/goals/{id}` returns the goal, its progress, its requests, and its pull requests.
- `PUT /v1/goals/{id}` accepts any of `name`, `description`, `closed`, `owner` and `due_date`. An omitted field keeps its stored value, so people changing different fields do not undo each other. For the owner or date, an empty string or `null` clears it. `DELETE /v1/goals/{id}` removes the goal.
- `PUT /v1/threads/{id}/goal` attaches a request with `{"goal_id": "<id>"}`, or detaches it with `{"goal_id": null}`. Omitting `goal_id` is rejected.

The owner is one enabled submitter or operator, given by principal ID. The response includes `owner` (empty if unassigned), `owner_name` (a display name, “Teammate” if unknown, or empty if unassigned) and `due_date` (a calendar date in `YYYY-MM-DD` form or `null`). Neither field is set by default through the API. Removing someone leaves their assignment in place, but they cannot be picked again.

The browser dashboard uses the same routes under `/ui/api/v1`. Writes from the browser carry the session CSRF token.

Limits and errors:

- A goal holds up to 200 requests. Attaching another returns `409 goal_limit`.
- Factory holds at most 500 goals across all projects. Creating another returns `409 goal_limit`.
- A closed goal rejects new attachments with `409 goal_closed`.
- A request attached to a goal in a different project is rejected with `409 goal_project_mismatch`.
- Changing or deleting a readable goal without the corresponding permission returns `403 goal_forbidden`.

## Dashboard

- The **Goals** link in the workspace rail opens the list, with a project filter and a **Show closed goals** toggle. **New goal** opens a form for the project, goal name, optional description, owner and due date. You start as owner and can pick another person or **No one**; the hint on the goal name says everyone on the project can see it.
- The list shows the owner and due date. For up to 20 requests, each step in the progress bar represents one request. Amber steps at the end count requests needing attention. Larger goals use a continuous bar. Open goals come first, soonest due first and undated last. Ties put goals needing attention first. Only open goals past their due date say **Overdue** in amber. The list compares progress on bars, shows nonzero request counts by status icon and marks closed goals when shown. Hover over a count for its meaning. If the list or a goal cannot load, choose **Try again**.
- A goal page shows progress and its requests, with work that needs you first: requests that need attention, then ready to review, working or queued, to do, stopped and done. Every request you can open is a link; the response says which in `can_open`. It lists pull requests when available. Each request shows when it last changed. For a request you can open that is already loaded on the board, the row also shows the known agent and owner as faces. Editors can change the owner and date in place, use **Edit goal**, and close or reopen the goal. Only the creator and operators see **Delete goal**.
- **This week** links to your open goals in **Coming up** alongside dated notes. The current week includes overdue goals and those due today through seven days from today in your time zone (`due_goals` in `GET /v1/digest`).
- The **New ticket** dialog has an optional **Goal** picker when the project has an open goal, with **No goal** first. The goal is attached after the draft is created and queued, so a failed attach leaves the request in place and shows a notice. If the goals cannot be loaded, the picker says so and offers **Try again**, which loads them again; the button is disabled while the load runs.
- A ticket shows its goal below the status. The ticket's owner, or an operator, can select it, or **Add ticket fields** and then **Goal** when there is none, pick a different open goal under **Change goal** and press **Save goal**. The button stays disabled until a different goal is chosen.

## Storage

Goals are durable in the SQLite and PostgreSQL stores, added by migration `0029_goals.sql` and `0030_goals.sql` respectively. Migrations `0046_goal_owner.sql` (SQLite) and `0047_goal_owner.sql` (PostgreSQL) leave existing goals without an owner or due date. The memory store keeps goals only for the life of the process.
