# Web API proxy

The embedded app calls `/ui/api/v1/` with a [session cookie](../features/sign-in.md#dashboard-sessions). Use the [HTTP API](../openapi/rest-api-v1.json) directly for token clients.

| Gate | Rule |
| --- | --- |
| Listener | Disabled by default. Set `web_ui.enabled: true` and `web_ui.operator_id` to an enabled named operator. `/` and `/ui` redirect to `/ui/` on the API listener |
| Sign-in limits | Connection address, or rightmost `X-Forwarded-For` from the trusted proxy. Have the proxy append the real client address |
| Request | Explicit paths, methods, query forms and web roles only. Disallowed routes, invalid path encoding or rejected query forms return `404`. API validation still applies |
| Non-GET | `X-CSRF-Token` from the session and `Origin` exactly `https://` plus the request Host including port. Otherwise `403`. Preserve the external Host through the reverse proxy |
| Password change required | `403 password_change_required` before access |
| Streams | End on session loss, expiry, account removal or required password change |

## Route groups

Paths below follow `/ui/api/v1/`. A route being available to a role does not grant access to every project, ticket or run.

| Browser session | Access |
| --- | --- |
| Submitter and operator | People, user work, projects, tickets, comments, [assets and digest](../features/assets.md), [calendar](../features/calendar.md), goals, templates, notes, notifications and browser push |
| Both | Individual job detail, cancellation, downloads, previews, publication retry and check. Ticket events stream and presence accept no query |
| Operator only | Job list and standalone creation, history and job events, interrupted run disposition, operations, Worker sessions, harness settings, [project connections](project-connections.md) and schedules including manual runs |
| Neither | Provider reconciliation, issue provenance, schedule history endpoint, Worker protocol |

| Query (each key once) | Keys |
| --- | --- |
| Submitter ticket list | `limit`, `cursor`, `scope=project`; omit scope for own tickets |
| Operator ticket list | `limit`, `before_sequence`, `snapshot_sequence` |
| Worker sessions | `limit` and optional pair `before_created_at`, `before_id` |
| Operations | No query, even empty `?` |
| Templates, goals | `project` |
| Digest | `week_start`, `tz`, `notebooks` |

## Schedules

| Setting or action | Effect |
| --- | --- |
| Web access | Operator only. API owners have separate rights. Requires SQLite or PostgreSQL (memory: `durable_store_required`, 503) |
| Definition | Project, task, agent or person, five-field cron and time zone. Minimum interval one minute. The web app shows 20 recent schedules, 5 runs per schedule |
| Create | Retry unchanged with the same idempotency key. Changing the form starts another request |
| Edit, pause, resume, remove | Use the current revision in `If-Match`. Reread after conflict before replacing a newer version. Removal does not cancel admitted work |
| Run now | Admits immediately under normal checks, **even while paused** |

## Ticket access

A holder is the submitter or current owner. An operator can inspect jobs separately but is not automatically a holder.

| Reader | Information and actions |
| --- | --- |
| Project members | Title and discussion, including questions, answers, follow-up requests and successful replies. Review links, documents, check summaries, proof, and **changed files with up to 4 KiB of changed lines each**. Notes given to the run, only from notebooks they can open. **All of these can contain secrets.** Members can comment but cannot redirect or stop others' work by membership alone |
| Holder | Also the original request. Agent, progress and failed replies only for runs they can read in full. The submitter can read and stop the ticket's runs; another owner can read full details and stop runs they started, not every run. Access to one's own mention reply can survive reassignment with discussion access |
| Operator | Opens tickets of every project. Can inspect and stop runs outside their own tickets. Job routes then show no request, reply or changed files; the discussion still shows successful replies. Review and download controls have [separate rules](../features/review.md). Recovery status in job detail is for web operators only |
| User work | Up to 20 tickets and 5 finished items. Only within the viewer's access |
| Success criteria | Submitter, owner or operator, including after completion. 30 lines, 500 characters each. Editing text clears the check. An agent can report completed lines on success; not when stopped or asking a question |

## Files

| Resource | Rules |
| --- | --- |
| `jobs/{id}/download` and `jobs/{id}/files` | Finished run with stored archive. Submitters need access to that job. Operator status alone never grants access: operators need personal access, including an initial assignment run they started. Missing or inaccessible: `404` |
| Recorded output | Task reply 8 KiB. Up to 50 changed files, paths up to 512 bytes. Diff 4 KiB per file, 32 KiB total. A missing preview does not indicate no changes |
| Archive | 8 MiB maximum. Upload failure need not fail the run. For a truncated new document the app can read up to 100,000 characters and 2,000 lines from the archive |
| File preview | `path` of a listed text change, relative to the project. 1 MiB (`413` above), non-text `415`. Plain text by default. `view=page` requests sandboxed HTML in a frame, not a live website. No cache |
| Ticket proof | Successful replies or failed replies readable in full, excluding unanswered questions. A saved URL does not bypass ticket access |
| Returned files | Project access required. Comments keep separate versions. Changed links to the latest on this ticket; removing a mention leaves the asset intact |
| `/ui/api/picture?url=…` | Session required, no project check. Public GitHub attachments, user images and raw HTTPS links without query. No credentials or private addresses, including redirects: pictures in private repositories do not show. No SVG. 10 MiB, 4 concurrent reads, 8 seconds including queue, 5 minutes private cache |

## Control-plane container

| Image | Default |
| --- | --- |
| Controller | `/factory server --config /etc/factory/server.json`, port 8080, embedded app, no Git or harness. Requires PostgreSQL and local workers explicitly disabled |
| Worker | `/factory worker --config /etc/factory/worker.json`, direct PostgreSQL access, Git included |

Both run as UID 65532. Image roles are operational checks, not isolation. Outside those roles the regular server defaults to in-process workers.
