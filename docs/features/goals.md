# Goals

A goal is a named group of related requests in one project. It shows how many of its requests are to do, done, in progress, or need attention, and lists the pull requests those requests produced. Goals are part of the REST service and the browser dashboard. The REST contract is in the [API specification](../openapi/rest-api-v1.json), at version 1.24.0.

## Who can do what

- Any principal that can read a project can list and read its goals. Named submitters and operators can create goals; the legacy shared credential cannot.
- Only the goal's creator or an operator can change, close, or delete it. The goal response includes `can_edit` so the dashboard shows edit controls only where they apply. `created_by` appears only to the creator and operators.
- The owner of a request, or an operator, can attach it to a goal or detach it. The goal must be open and in the same project as the request.
- Deleting a goal detaches its requests; the requests themselves remain.

## Progress and pull requests

Progress is computed from the goal's requests each time it is read; no counters are stored. The totals are the number of requests, the number to do (`todo`), the number done, the number in progress, and the number that need attention. A ticket nobody has started yet (a request with no run) counts only as to do, never as in progress or done, and its row has status `todo` for every viewer. A request waiting for an answer from its owner counts as in progress, so every viewer sees the same counts.

Pull requests are listed for requests that finished successfully. Teammates see a request's title only when it differs from the whole task; otherwise the title is blank. The goal page shows the same progress and pull requests to every viewer who can read the goal.

## Endpoints

- `GET /v1/goals`, optionally with one `project` query value; without it, every readable goal is listed.
- `POST /v1/goals` creates a goal from `project`, `name`, and an optional `description`.
- `GET /v1/goals/{id}` returns the goal, its progress, its requests, and its pull requests.
- `PUT /v1/goals/{id}` changes the name, description, or closed state. `DELETE /v1/goals/{id}` removes the goal.
- `PUT /v1/threads/{id}/goal` attaches a request with `{"goal_id": "<id>"}`, or detaches it with `{"goal_id": null}`. Omitting `goal_id` is rejected.

The browser dashboard uses the same routes under `/ui/api/v1`. Writes from the browser carry the session CSRF token.

Limits and errors:

- A goal holds up to 200 requests. Attaching another returns `409 goal_limit`.
- Factory holds at most 500 goals across all projects. Creating another returns `409 goal_limit`.
- A closed goal rejects new attachments with `409 goal_closed`.
- A request attached to a goal in a different project is rejected with `409 goal_project_mismatch`.
- Changing a goal you did not create returns `403 goal_forbidden` unless you are an operator.

## Dashboard

- The **Goals** link in the workspace rail opens the list, with a project filter and a **Show closed goals** toggle. **New goal** opens a form for the project, goal name, and optional description; the form says everyone on the project can see the goal.
- If the goal list cannot be loaded, the page says "Factory could not load your goals. Try again." with **Try again**. A goal page that cannot be opened says it may not exist or may not be visible to you, and offers no retry.
- A goal page lists its progress, requests, and pull requests. Its creator and operators also see **Edit goal** (pencil), **Close goal** or **Reopen goal**, and **Delete goal** (trash can).
- The new-request composer has an optional **Goal** picker, with **No goal** first. The goal is attached after the draft is created and queued, so a failed attach leaves the request in place and shows a notice. If the goals cannot be loaded, the picker says so and offers **Try again**, which loads them again; the button is disabled while the load runs.
- A request page shows its goal as a link. The request's owner, or an operator, can pick a different open goal under **Change goal** and press **Save**. Save stays disabled until a different goal is chosen.

## Storage

Goals are durable in the SQLite and PostgreSQL stores, added by migration `0029_goals.sql` and `0030_goals.sql` respectively. The memory store keeps goals only for the life of the process.
