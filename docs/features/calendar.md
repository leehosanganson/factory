# Calendar

The calendar combines events, dated tickets and upcoming [schedule](../reference/web-proxy.md#schedules) runs. Events have no assignee, status or run.

## Events

| Field | Rule |
| --- | --- |
| `title`, `place`, `notes` | Title required. Place, notes and project (`repository`) optional |
| `start`, `end` with `all_day: true` | Dates, last day included, same dates everywhere |
| Timed event | Local times such as `2026-12-25T12:00` in `time_zone`. End after start |
| `repeat` | `day`, `weekday` (Mon–Fri), `week`, `month` or `year`. Skip nonexistent dates, including 29 February in ordinary years |
| `repeat_until` | Last allowed start date, inclusive |

Repeats follow local time. A clock gap shifts the event forward by the gap. Occurrences cannot overlap.

## Who sees what

| Action | Who |
| --- | --- |
| Read | Everyone signed in unless tied to a project. Then only project readers; hidden events appear absent |
| Create | Named user. Adding to a project requires permission to start work there |
| Edit or delete | Creator or operator with access (`can_edit`) |
| Read tickets and schedules | Same access as outside Calendar |

[Connected agents](../guides/connected-agents.md) can read the calendar and manage events within their permissions.

## One day of a repeating event

- Identify the occurrence by its original start day in the event's zone. An absent occurrence returns `404`.
- Delete one occurrence to skip it. Editing one skips it and creates an independent event.
- Editing the series retains skips that still belong. Deleting the series removes every repeat, not independent events.
- Moving a ticket keeps its duration. Schedule runs cannot move.

## Endpoints

See [HTTP API](../openapi/rest-api-v1.json): `/v1/calendar` and `/v1/events`. Reuse the `Idempotency-Key` on create retries. Supply the revision you read in PUT bodies or DELETE queries (optional only for whole-event deletion); on `409 conflict` reload before saving.

## Limits

| Item | Limit |
| --- | --- |
| Years; duration | 1900–2999; 31 days |
| Title, place, notes | 200, 200, 4,000 characters |
| Events per creator; skips per series | 2,000; 366 (`409 event_limit`) |
| Range | 1–62 days in requested zone, `from` inclusive, `to` exclusive |
| Overlapping occurrences and tickets | 2,000 and 500 (`truncated`). One ticket date counts as one day |
| Active schedule | 200 upcoming runs each (`more`), in its own zone; includes task first line and assignee |

## Storage

SQLite and PostgreSQL retain events. Memory loses events on restart and has no schedules.
