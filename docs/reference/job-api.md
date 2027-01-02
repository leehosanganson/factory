# Job API

Permissions, limits and answers of the job routes. A job is one run of an agent. Most clients work with [tickets](ticket-api.md) and read jobs only for their details. The [OpenAPI file](../openapi/rest-api-v1.json) has the fields.

## Permissions

| Route | Who |
| --- | --- |
| `GET` and `POST /v1/jobs`, `/v1/jobs/{id}/history`, `/v1/jobs/{id}/events` | API token, or an admin in the web app |
| `/v1/jobs/{id}`, `/download`, `/files`, `/cancel`, `/publish`, `/publication-check` | Anyone signed in |
| `/v1/jobs/{id}/issue-provenance` | API token |
| `/v1/jobs/{id}/provider-recovery`, `/reconcile` | Operator's token |
| `/v1/jobs/{id}/disposition/{status}` | Operator's token, or an admin in the web app |

A submitter reaches their own jobs, every run on tickets they created, and the runs they started on tickets they own now. They must still be able to open the job's project and, for a ticket, the projects of all its runs. Others are 404. An operator reaches all. In the web app, the job routes show an admin no request, reply or list of changed files, and a title only for their own jobs.

## Submit

`POST /v1/jobs` with an `Idempotency-Key` answers 202: the job is queued, not done. A repeat with the same key and body returns the same job. Keys belong to one principal, so the same key from two principals makes two jobs.

| Answer | Cause |
| --- | --- |
| 409 `idempotency_conflict` | The key was used with another body. |
| 503 `queue_full` | `queue_capacity` is reached. Try again later with the same key. |
| 503 `registry_full` | Memory storage only: it is full and has no finished job to drop. |
| 503 `server_shutting_down` | The server is stopping. |

Memory storage forgets a key when it drops the finished job to make room, and when it restarts. **Repeating the request then starts a second job.**

## List

| Caller | Query |
| --- | --- |
| All | `limit`, 50 by default, 1 to 100 |
| Operator | `after` and `snapshot` together for the next page, or `newest=true` alone |
| Submitter | `cursor` for the next page |

A cursor lasts 15 minutes and not past a restart: start the list again then. A server keeps 10,000 cursors, then answers 503 `cursor_capacity`.

## Follow one job

`GET /v1/jobs/{id}/events` is a server-sent event stream. It takes no query.

| Event | Meaning |
| --- | --- |
| `queued`, `running`, `succeeded`, `failed`, `canceled` | The state changed. |
| `cancel_requested` | Someone asked to stop it. |
| `stage_progress`, `workflow_progress`, `step` | Progress. |
| `provider_observed`, `operator_disposition` | See [Interrupted work](../guides/interrupted-work.md). |
| `reset` | Events are missing: read the job and its history again. |
| `terminal_snapshot` | The job ended. |

To go on after a break, send the last ID in `Last-Event-ID`. An ID that is no longer kept gets 409 `cursor_expired`: read the job and its history, then connect without the header. An ID ahead of the history gets 400.

| Limit | Value |
| --- | --- |
| Streams | 16 for each server, then 503 `stream_capacity` |
| Length | 25 s, then connect again |
| Heartbeat | 15 s |
| Events kept for each job | `limits.max_events_per_job`, 1 to 200, 200 by default |

## Cancel

`POST /v1/jobs/{id}/cancel` has no body.

| Answer | Meaning |
| --- | --- |
| 200 | Canceled before it ran. |
| 202 | The agent was asked to stop and may still run. Follow the job until it ends. |
| 409 `job_not_cancelable` | It already ended. |

A cancel does not undo a push or close a pull request, and it keeps the workspace. If the job may already have published, it ends as `failed`: see [Interrupted work](../guides/interrupted-work.md).

## Model use

`GET /v1/usage?from=<RFC 3339>&to=<RFC 3339>` counts runs and tokens by project and by agent. Both times are required and at most 366 days apart. `from` is included and `to` is not.

`reported` says how many of the `runs` gave counts. A sum is left out when a reporting run lacks that count. The numbers cover only projects you may open.
