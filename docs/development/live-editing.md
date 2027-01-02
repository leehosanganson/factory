# Live editing development

Source map, client write pipeline invariants, fixture tests, and explicit non-goals for collaborative note editing. For the wire contract, see [Live editing protocol](../reference/live-editing.md) and [Live editing API](../reference/live-editing-api.md).

## Source map and contract tests

| Path | Responsibility |
| --- | --- |
| `internal/livepage/contract.go`, `session.go`, `comments.go`, `errors.go` | Wire types, UTF-16 ChangeSet engine, in-memory session, suggestion/comment range mapping |
| `internal/api/livepages.go`, `livedelegations.go`, `live_database_delegations.go` | HTTP/SSE handlers, persistence hooks, checkpoint timers, delegation watchers |
| `internal/jobs/live_page.go`, `live_page_sqlite.go`, `live_page_postgres.go` | Durable live session state, 1,000-step log, comments, and delegations store |
| `frontend/src/live/contract.ts`, `transport.ts`, `session.ts`, `tracked.ts` | TS wire types, fetch/SSE transport, client write pipeline, CodeMirror decorations |
| `docs/roadmap/live-editing-fixtures/` | Shared JSON fixtures (`example-emoji-step.json`, `example-suggestions.json`, etc.) |
| `frontend/e2e/live-mock.ts`, `frontend/e2e/live-merge.test.mjs` | Playwright route mock and seeded interleaving fuzz test |

`make test` and `make frontend-check` both decode every fixture in `docs/roadmap/live-editing-fixtures/` and apply `example-emoji-step.json` in Go and TypeScript. A wire change on only one side fails CI; update fixtures and docs in the same pull request.

## Client write pipeline

Every local edit moves through these states while keeping the editor typeable:

| State | Meaning | UI behaviour |
| --- | --- | --- |
| `pending` | Typed locally while another step is in flight | None |
| `sent` | POSTed, awaiting answer | Shows quiet "Sending" after 2 s (`slowAfterMs`) |
| `confirmed` | Accepted by `200` or echoed `steps` event matching `step_id` | Status shows "Saved" after the next `saved` event |
| `failed` | Permanently refused (`invalid_changes`, `read_only`, `step_too_large`, `page_too_large`, or CSRF/unknown permanent refusal) | Stays marked with "Not sent", **Copy**, and **Discard** |
| `queued` | Held while offline or after `resync` | Shows waiting count with **Send**, **Review**, and **Discard** |

- `409 stale_rev` is not a failure: `LiveSession` rebases pending edits over the missed steps and resends with a new `step_id`.
- `429 rate_limited`, `503 notebook_unavailable`, and transient network errors retry with back-off while the stream is up.
- **Offline send gate (invariant):** After 10 seconds without a live stream (`offlineAfterMs`), or when reopen/POST fails while disconnected, all unsent and subsequent edits become `queued`. On reconnect, **never auto-send queued edits**: require explicit **Send** (rebase and send as one step), **Review** (inspect as tracked changes), or **Discard**. Remote steps continue arriving while changes wait.

## Out of scope

- CRDTs, Yjs, or peer-to-peer editing (the API process owns the authoritative session).
- Multiple API replicas serving one live page simultaneously.
- Live token-by-token agent typing before harnesses support edit streaming.
- Editing existing comment messages, comment mentions/notifications, per-character authorship history, and live editing of non-Markdown files.
- Automatic submission of offline-queued edits.
- Relaxing Content Security Policy or sharing the job event stream pool.
