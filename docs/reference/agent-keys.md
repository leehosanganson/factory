# Agent keys and tools

The keys, limits and tools of [connected agents](../guides/connected-agents.md).

## Endpoint

| Item | Value |
| --- | --- |
| MCP endpoint | `POST /ui/api/mcp`, Streamable HTTP without sessions or a server stream |
| Protocol versions | `2026-07-28`, `2025-11-25`, `2025-06-18` |
| Authentication | `Authorization: Bearer <key>`; cookies do not count |
| Scope of a key | This endpoint only; not the web app or the REST API |
| Largest request | 1 MiB |
| Calls | 120 in a minute for each agent |

| Status | Cause |
| --- | --- |
| 401 | Missing or ended key |
| 403 | A request from another web origin |
| 429 | Too many calls; wait for `Retry-After` |

## Keys

`/ui/api/v1/account/agents` lists and creates keys; `/ui/api/v1/account/agents/remove` removes one. Both need a browser session.

| Field | Values |
| --- | --- |
| `name` | 1–40 characters without a comma, `@`, `<` or `>` |
| `access` | `read` (default), `memory` or `write` |
| `project_id` | Limits the key to one project; omit it for all |

| Error | Cause |
| --- | --- |
| 403 `account_required` | The sign-in uses an access token, not an account |
| 409 `too_many_agents` | The person has 10 agents |
| 503 `durable_store_required` | The server keeps its data in memory |

Keys start with `factory_memory_` (memory), `factory_limited_` (read, or one project) or `factory_` (no limit). Factory stores only their SHA-256. Older servers refuse limited keys instead of giving them more access. Keys from before the limits keep full access to all projects.

## Tools

One project: a key for one project also has the tool, for that project only.

| Tools | Access | One project |
| --- | --- | --- |
| `project_memory`, `search_memory`, `read_memory` | All | Yes |
| `remember` | Memory, write | Yes |
| `list_projects`, `list_tickets`, `get_ticket`, `list_tasks`, `list_people`, `list_goals`, `get_goal` | Read, write | Yes |
| `list_notebooks`, `search_notebooks`, `list_pages`, `read_page` | Read, write | Yes |
| `weekly_summary`, `list_calendar` | Read, write | No |
| `list_schedules`, `get_schedule` | Read, write; admin only | No |
| `create_ticket`, `update_ticket`, `comment_on_ticket`, `complete_ticket`, `stop_run` | Write | Yes |
| `add_criterion`, `set_criterion_checked`, `add_task` | Write | Yes |
| `create_goal`, `update_goal`, `create_page`, `edit_page` | Write | Yes |
| `create_project`, `update_project`, `move_folder`, `create_notebook` | Write | No |
| `create_event`, `update_event`, `delete_event` | Write | No |
| `create_schedule`, `update_schedule`, `delete_schedule`, `run_schedule` | Write; admin only | No |

A key for one project acts as an ordinary user, also when its person is the admin.

## Rules

| Subject | Rule |
| --- | --- |
| Start a run | Assign an agent, or send `start_work` with a comment. `no_publish: true` [runs without publishing](../features/tickets.md#run-without-publishing) |
| `complete_ticket` | Refused if any run is unfinished or succeeded. A person approves results |
| Build and check | An agent cannot start, change or clear a [step](ticket-build-check.md) |
| GitHub issue | The agent sees "GitHub issue" instead of the live title; a person reviews the report |
| Backlog | `backlog` on `create_ticket` and `update_ticket`; only unstarted tickets that you own or nobody owns |
| Criteria | Send the line's `revision` from `get_ticket`; a changed line is refused. Ticking all lines completes nothing |
| Tasks | An agent can list and add [tasks](../features/tickets.md#tasks-in-a-ticket), always at the end and only for people |
| `edit_page` | Makes a suggestion; no Inbox notice yet. Agents cannot see or add pictures |
| Repeating event | Only the whole series can change |
| Link to a ticket | Name its asset ID when you create a page or ticket. You must be able to change that ticket, or nothing is made |
| New project | Visible only to its creator and the admin until a person chooses its main folder |
| Schedules | Shows the last 5 runs |

| Limit | Value |
| --- | --- |
| Criteria on a ticket | 30 |
| One criterion or task | 500 characters |
| Comment | 4,000 characters |
| Labels on a ticket | 5, each at most 24 characters |
| Project name, notebook title | 80 characters |
| `search_notebooks` query | 200 characters |
| `list_tickets` `limit` | 1–100, default 50 |
| Text from one page, one ticket | 30,000 and 8,000 characters |
