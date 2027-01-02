# Calendar

The calendar brings together what has a date: events such as a meeting or a holiday, the tickets with a start or due date, and the coming runs of schedules. This page describes the server; [Calendar in the dashboard](rest-web-ui.md#calendar) describes the page. The REST contract is in the [API specification](../openapi/rest-api-v1.json).

## Events

An event is something that takes place and is not work: it has no status, no assignee and no run. It needs a `title`, a `start` and an `end`. A `place`, `notes` and a project are optional.

- **Whole days.** With `"all_day": true`, `start` and `end` are days, such as `2026-12-25`, and the event includes the last day. It has no time zone, so it is on the same day for everyone.
- **Clock times.** Otherwise they are times on the clock in `time_zone`, such as `2026-12-25T12:00` in `Europe/London`. The end must be after the start.
- **Repeats.** `repeat` is `day`, `weekday` (Monday to Friday), `week`, `month` or `year`. An event on day 31 passes over the shorter months, and one on 29 February takes place only in leap years. `repeat_until` is the last day it may start again.
- **Summer time.** Repeats follow the clock: lunch at 12:00 stays at 12:00. A time that a clock change leaves out moves forward by the gap.

An event lasts at most 31 days, and one that repeats must end before it takes place again.

## One day of a repeating event

`PUT /v1/events/{id}/occurrences/{date}` changes one day only: that day is left out of the repeating event, and a single event takes its place. `DELETE` on the same address only leaves the day out. The other days stay as they are. The date is the day the event starts, in its own time zone. If the event is not on that day, the answer is `404`.

If you later change the repeating event, the days you left out stay out, as long as they still are days of it. A single event made from one day is separate from then on.

## Who sees what

- An event with a project, given as `repository`, is seen by the people who can open that project. For everyone else it does not exist: every route answers as for an event that was never made.
- An event without a project is seen by everyone who can sign in.
- Its creator and an operator can change or delete it, and `can_edit` says so. To put an event into a project, you must be able to start work there.
- Tickets and schedules follow the same rule as on the Board: a range never names a project, ticket or schedule that is hidden from you.

## Endpoints

- `GET /v1/calendar?from=2026-11-30&to=2027-01-11&time_zone=Europe/London` returns everything in a range of at most 62 days. `to` is not included, and `time_zone` says when the days begin.
- `POST /v1/events` makes an event. With an `Idempotency-Key`, sending the same request again returns the first event instead of a second one.
- `GET /v1/events/{id}` reads one event. `PUT` replaces it as a whole, and `DELETE` removes it with every repeat.

Every event has a `revision`, which each change raises. Send the one you read with a change, in the body of a `PUT` or as `?revision=` of a `DELETE`. If someone was faster, the answer is `409 conflict` and nothing changes. A `DELETE` of the whole event works without it too.

The range answer has three lists:

- `events`: each time an event takes place, with the event itself. An event that began before the range and still runs is included.
- `tickets`: the tickets you can read whose days from start to due date touch the range. One date alone counts as that day. Each names its project.
- `runs`: when active schedules run, never before now, with the first line of the task and who does it. A schedule runs by the clock of its own time zone. Nothing else of a schedule is shown.

The browser dashboard uses the same routes under `/ui/api/v1`. The [board event stream](rest-server-operations.md#board-event-stream) sends a `calendar` event when something you can see changes, and the client then reads the range again. A [connected agent](../guides/connected-agents.md) can read the calendar and keep events for you.

## Limits

- A title and a place hold up to 200 characters, notes up to 4,000.
- One person keeps at most 2,000 events, and one repeating event leaves out at most 366 days. More returns `409 event_limit`.
- A range returns at most 2,000 times of events and 500 tickets, and `truncated` is then true. One schedule shows at most 200 runs, and its `more` is then true.
- Years from 1900 to 2999.

## Storage

Events are durable in the SQLite and PostgreSQL stores, added by migration `0056_events.sql` and `0057_events.sql` respectively. The memory store keeps events only for the life of the process, and has no schedules, so `runs` is empty there.
