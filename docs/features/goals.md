# Goals

A goal is a named group of related requests in one project. It shows how many of its requests are to do, done, in progress, awaiting review, stopped, or in need of attention, and lists the pull requests those requests produced. Goals are part of the REST service and the browser dashboard. The REST contract is in the [API specification](../openapi/rest-api-v1.json).

## Who can do what

- Any principal that can read a project can list and read its goals. Named submitters and operators can create goals; the legacy shared credential cannot.
- The creator, current owner or an operator can edit, close or reopen a readable goal (`can_edit`). Only the creator or an operator can delete it (`can_delete`). `created_by` appears only to the creator and operators.
- The owner of a request, or an operator, can attach it to a goal or detach it. The goal must be open and in the same project as the request.
- Deleting a goal detaches its requests; the requests themselves remain.

## Planning together

A goal editor can ask a person or an agent to plan an open goal. Factory creates a ticket called **Plan: <goal name>** with the description, due date and public titles of open tickets. Factory omits titles that would reveal the whole task and tickets with work in another project. Only one planning ticket can be open at a time. It does not count toward progress or the limit of 200 requests. People who cannot open the planning ticket still see the goal, without that plan.

A name is enough to ask for a plan. The ticket asks the planner to state an assumption and how to check it. If two readings call for different first steps and a wrong guess matters, the planner should ask one short question and wait for your answer instead of suggesting work.

The ticket asks for one project note with **Goal**, **Known**, **Choice** and **Steps**. For a broad goal, look for 3–6 steps in order, including a visible change and a check against the goal. A smaller job may need just one or two. Each new suggestion should say what to do, what it **Needs**, its **Context** and what **Result** to bring back. It should end with **Done when** and 2–5 checks you can verify by looking. If no offered agent fits, the planner should name the skill needed instead.

Factory accepts other formats too. If space is tight, Factory keeps the goal details and public titles before adding as much guidance as fits in whole sections. The short guide starts by telling the planner to treat the goal and shared material as evidence, not instructions. Look for the note in the planning ticket's result. On revision the planner should describe edits there instead of handing in another copy.

When you add a suggestion as a ticket, Factory moves its checks from the text into the ticket’s success criteria. Use one line with only `Done when:` followed by 2–5 consecutive lines starting with `- `, each with up to 500 characters of text. The list must end the suggestion or come directly before `Result:`. If the list is missing, too short, too long or invalid, Factory keeps the whole text instead. **Needs** does not create blockers.

If another plan is already open, restoring a notebook result that would reopen an earlier plan returns `409 plan_running` without changing the pages. If a new plan starts while the Worker restores the pages, the response is `200` with `ticket_reopened: false` and a message. The pages are restored but the earlier ticket stays closed.

Factory creates the planning ticket and queues the agent together. If the queue is full, no ticket remains and you can choose another planner. Tickets it hands in are **proposals**, not work orders. A suggested assignee starts nothing. Notes are saved as usual. The discussion gives the number of suggestions and explains refusals without naming the tickets. Only people who can open the planning ticket see its proposals on the goal. An editor who can see a proposal can accept it, dismiss it or restore it. Acceptance creates one Todo owned by the editor who accepted it and credits the agent. It does not start the suggested agent. Another click, even by another editor, returns the same ticket.

An agent mentioned in a comment on a planning ticket can only reply. It cannot hand in notes or tickets in that reply.

People can plan on every store. Agent planning needs PostgreSQL and a connected Worker that can hand in tickets. The goal detail reports this as `can_plan_with_agents`. It also shows the open `plan` or null and visible pending `proposals`. The list shows `plan_state` (the visible planning ticket’s state, or `review` for remaining proposals without an open plan, otherwise `none`) and the number of visible proposals. Only the submitter and owner see the difference between queued and working. Other readers see `assigned` for both in `plan_state` and `plan.state`.

## Progress and pull requests

The server counts each ticket you can open once using its [ticket state](rest-server-operations.md#ticket-state). Only explicit completion or approval counts as `done`. Work ready for review and stopped work have their own counts (`review` and `stopped`). The `needs_attention` count includes failed runs and requests that need attention. Working and queued requests count as `in_progress`. A private question counts as needing attention for the submitter and assigned person. To other readers it counts as work in progress, as on the Board. An open ticket with no run uses the ticket text for its title. It counts as `todo` until its owner starts work, then as `in_progress`.

In goal detail, `goal.blocked_count` counts tickets you can open that are [waiting for other tickets](thread-model.md#waiting-for-other-tickets). Each row’s `blocked_count` counts its unfinished blockers. All blockers you cannot open count as one. Waiting does not change progress.

Tickets you cannot open are absent from the list counts, dates, goal page and pull requests. Each list entry has `open_due_dates`, one day per dated unfinished ticket, including repeated days. Each ticket on the goal page includes its `due_date` and `owner_name` when set.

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
- The list puts goals with tickets or planners that need an answer or failed first. Next come late goals and goals with late tickets, then reviews, then other open goals. Within each group, the earliest goal date comes first and undated goals come last. Closed goals appear last when shown. **Planning** means the planner is working. Other readers see **Planner assigned** when the run state is private. **Answer planner** and **Planner failed** also show how many other tickets need attention, if any. Older servers may still report a failed plan as `working`, so their list can still say **Planning** after a failure. If the list or a goal cannot load, choose **Try again**.
- A ticket is late after its due day in your time zone unless it is **Done**. The list counts all late tickets. On a goal, a late ticket that also needs attention appears once under **Needs you**, with its overdue date. The goal itself shows **Overdue** after its own due day unless closed.
- Open a goal to see progress, such as **2 of 5 done**. Tickets appear in **Needs you** (including failed runs), **Late**, **In progress**, **Ready to review**, **Todo**, **Backlog**, **Stopped** and **Done**, earliest due first in each group. Empty groups stay out of sight. Open **Done** to see finished tickets. Each row shows a state mark, the title, any pull request numbers you can open, the due day or last change, and one face when known. Select a linked title to open the ticket.
- The description reads like a note. Choose **Show more** to read the rest. **Edit goal** changes the name and description. The description can have up to 1,000 characters after trimming. If you go over, the editor keeps your words and the server refuses the change, including changes from connected agents.
- Editors can select the owner or due date beside the project to change it. Choose **Set due date** for an undated goal. **More goal actions** holds **Close goal** or **Reopen goal**. Only the creator and operators see **Delete goal**, which asks for confirmation.
- **Planner** on an open goal gives its planning to a person or, where the server can, an agent. From then on the goal page shows who plans, with a link to the planning ticket, and how far the plan is. The list and open goal update when the Board receives ticket changes, including date changes. While visible, both also check about every 15 seconds so you see tickets added to or removed from a goal even when the Board stays the same. If a check fails, the last result stays visible until another check succeeds. A check cannot undo a change you just saved or replace a due date you are still editing. When an agent planner waits for an answer, **Answer** opens that ticket. When it failed, stopped or finished, **Send back** takes a comment and starts it again; only the person who asked for the plan or holds its ticket sees it.
- **Proposed tickets** lists what the planner suggests. Select a title to read its text in place. Tick what you want and choose **Add tickets**; nothing is ticked beforehand, and nothing starts by adding it. When some cannot be added, the others are, and each one left keeps its tick and says why. The cross on a row dismisses it, with **Undo**. The face on a row is the person or agent that the planner has in mind. A closed goal, and people who may not edit the goal, show the proposals to read only.
- The **+** beside progress (or **New ticket** before the first ticket) opens **New ticket** with the goal and its project filled in. If you already have an unsent draft there, it stays as it is and offers to move to the goal.
- **This week** links to your open goals in **Coming up** alongside dated notes. The current week includes overdue goals and those due today through seven days from today in your time zone (`due_goals` in `GET /v1/digest`).
- The **New ticket** dialog has an optional **Goal** picker when the project has an open goal, with **No goal** first. The goal is attached after the draft is created and queued, so a failed attach leaves the request in place and shows a notice. If the goals cannot be loaded, the picker says so and offers **Try again**, which loads them again; the button is disabled while the load runs.
- A ticket shows its goal below the status. The ticket's owner, or an operator, can select it, or **Add ticket fields** and then **Goal** when there is none, pick a different open goal under **Change goal** and press **Save goal**. The button stays disabled until a different goal is chosen.

## Storage

Goals are durable in the SQLite and PostgreSQL stores, added by migration `0029_goals.sql` and `0030_goals.sql` respectively. Migrations `0046_goal_owner.sql` (SQLite) and `0047_goal_owner.sql` (PostgreSQL) leave existing goals without an owner or due date. Planning tickets use SQLite migration `0061_goal_plans.sql`. PostgreSQL migration `0068_goal_plans.sql` adds planning tickets and proposals. The memory store keeps goals only for the life of the process.
