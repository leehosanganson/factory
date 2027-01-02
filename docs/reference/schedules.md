# Schedules

When a schedule creates a ticket, when it waits or skips, and who can change it. Schedules need [SQLite or PostgreSQL](server-storage.md#database). With memory storage they answer 503 `durable_store_required`.

## Time

| Setting | Rule |
| --- | --- |
| `cron` | Five fields, at most 128 characters: minute, hour, day of month, month, weekday. Numbers, `*`, ranges, lists and `/step` after `*` or a range. No names. |
| Weekday | 0 to 7. Both 0 and 7 are Sunday. |
| Day of month and weekday both set | Either one matches. |
| Time zone | IANA name. Default `UTC`. 09:00 stays 09:00 on its clock all year. Run times are stored in UTC, with the zone name beside them. |

The time must occur within eight years. A bad value gets 400 `invalid_cron` or `invalid_time_zone`.

| Clock change | The schedule runs |
| --- | --- |
| The time does not exist | At the next moment that does |
| The time occurs twice | The first time only |

## Who does the work

Each run creates a ticket.

| Assignee | What happens |
| --- | --- |
| A named agent | The ticket starts a job for that agent. |
| `automatic` | The ticket starts a job for any ready agent. |
| A person | The ticket waits for that person, and their Inbox shows it as **Assigned to you**, unless they pressed **Run now** themselves. No job starts. If the person is gone, it says `needs_assignee`. |

## Waiting and skipping

| Situation | Result |
| --- | --- |
| The server was down | **Missed times are not made up.** `skipped_occurrences` counts them. |
| The queue is full | The oldest time waits in `pending_occurrence_at`. Later ones are skipped. |
| `automatic`, and no agent is ready | Skipped. |
| A named agent is not ready | The job waits in the queue for that agent and takes a place there. |
| A named agent, and an earlier run is still queued | Skipped. |
| An agent, and the last scheduled ticket is not completed, even after a failure | Skipped. `open_thread_id` names that ticket: complete it to go on. |
| A person | Never waits or skips for an open ticket. |

**Run now** ignores an open ticket. Moving the schedule to another project also lets it go on.

A schedule pauses itself when its owner (`owner_access`) or assignee (`assignee_access`) can no longer open the project. `pause_reason` says which. It stays paused until someone resumes it.

## Permissions

| Caller | Can |
| --- | --- |
| Submitter | Create schedules, and see and change their own |
| Operator | See and change all |
| Shared key `legacy-shared` | Not create a schedule or run one now: 404 |

`/v1/schedules/{id}/history` takes API tokens only.

## Requests

| Request | Needs | Result |
| --- | --- | --- |
| Create | `Idempotency-Key` | 201 new, 200 repeated |
| Change or delete | `If-Match` with the revision | 428 without it, 409 `revision_conflict` when it changed |
| Run now | No body | 201. For an agent: 503 `execution_not_ready`, or 409 `schedule_blocked`. |
| List runs or history | `limit`, 50 by default and at most 100 | Runs: newest first. History: oldest first. |
