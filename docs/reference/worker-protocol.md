# HTTP Worker protocol

Use the [contract](../../workers/CONTRACT.md) for polling, lease and version rules and [OpenAPI](../openapi/rest-api-v1.json) for messages. Never expose owner tokens in user data.

## Assignment

| Request | Rule |
| --- | --- |
| Authentication | One [Worker bearer](worker-keys.md), shared or individual. Join exchanges a code without bearer (2 KiB) |
| JSON | `application/json`, one strict value without duplicate fields. Claims and heartbeats ≤512 KiB or lower API limit; special payload routes have separate limits |
| Claim | Fresh boot ID per start. Claim, boot and Worker IDs: 1–128 ASCII alphanumeric or `._:-`, first alphanumeric. Retry with identical Worker, boot and executable repository set (1–16 aliases); changes conflict |
| Selection | Oldest eligible queued job. Folder needs latest ready sync from same boot within 60s, except active retries |
| Mutations | Match job, positive generation, Worker, boot and 64 lowercase hex owner token. Heartbeat `execution_ready` affects readiness only after validation; not proof of authentication |
| Transport errors, 429, 5xx | Retry claims, heartbeat and finish after 1s. HTTP timeout 15s. Preserve identity and result. If cancellation races completion without confirmed stop, inspect rather than claim cancellation |
| Finish | `succeeded`, `failed` or requested and confirmed `canceled`. Pending cancellation blocks success. [Delivery](publishing.md) refusal or uncertainty still fails. Required evidence: one [check naming scheme](project-checks.md), ≤4 allowed limitations of ≤128 bytes each |
| Compatibility | Older Controllers may receive retries without optional fields including failed reply (same sanitized 8192-byte limit as success; never logs), failure code, usage, isolation, sandbox failure limitation or former IDs |
| `Factory-Steps: 1` echoed | Claude Code or Pi outside Docker: code and age only, no commands or text. Extra heartbeat ≤once/5s; pauses under 5s retain tool; no replay |

Only submitter dashboard gets job model/service from saved claim and execution mode from finish. Agent isolation reports (`process` or `sandbox`) expire after 10 minutes; missing or conflicting reports hide the value. Old Controllers may lose the field until Worker restart.

## Ticket replies

| Claim | Context |
| --- | --- |
| `project_replies` | Ready Claude, Codex, Gemini, OpenCode or Pi. Disposable project copy with usual tools and isolation. Idle ticket on same Worker can contribute local edits; otherwise current project. Notebooks always current |
| Older `reply_jobs` | Pi or Claude in empty folder without tools; fallback with older Controller |
| Both | Check agent, model and program on one connected Worker. No previous session, questions, checks or publication. Whole reply within job timeout; remove copy even on failure. Only project replies can propose notes and tickets |
| Failure | Lost access, missing project or queue over 10 minutes fails reply; expired or missing project claim returns 204 |

Update both sides for `Factory-Criteria: 2`. Only final stage reports open lines as `ID: done` or `ID: not done: reason` immediately before the exact final random marker. Malformed, truncated or oversized reports check nothing. Answer lines for ticket IDs and marker are stripped from reply, submissions, PR and normal log output, **not stderr**.

## Project context

| Capability | Access and limits |
| --- | --- |
| `project_notes`, `Factory-Database-Notes: 1` | Folder notes require ready report; database notes need no folder. Only notes accessible to everyone with job folder access. Recheck attempt, location and access per call. Whole pages ≤1 MiB per batch, pictures ≤512 KiB per piece; verify size and SHA-256 |
| `past_tickets` | PostgreSQL only. Same audience rule, same project, approved or done, excluding current. Hide request for answer-only readers. Newest 50, request and successful answer each ≤4 KiB, total 256 KiB. Older Controller: retry capability after 10 minutes |
| Store unavailable | 503; retry same claim. Local copy failure logs warning and continues without notes |
| Local copies | Outside checkout, read-only under host confinement, `/work/job/notes` in Docker. Remove before checks (upgrade old image), at reply cleanup or next ticket run after crash. Remove abandoned notebook run folders manually |
| Finish | Notes and omissions only, not past tickets or reply context. Form validated, membership unverified. Older peers omit evidence |

## Database notebook proposals

| Phase | Constraint |
| --- | --- |
| Native claims | `Factory-Working-Notes: 1` requires Docker image label `factory.working-notes=1` when sandboxed; update image and restart. `Factory-Note-Sources: 1` for documents, `Factory-Note-Research: 1` for [web research](worker-config.md#web-research) |
| Temporary copy | Fixed by job and generation. Over 200 pages or 500 pictures: 413, no partial copy. Ticket documents only, ≤2 MiB pieces alongside copy. Recheck before execution; 404 stops and removes copies |
| Research | Only on request, before execution while authorized. Pages 1–10, ≤256 KiB Markdown each, same-number retries identical only |
| Previous proposal | Last successful changes for ticket and notebook. Read originals or proposal without deciding. Settled returns no pages |
| Change | One per page ID or new path, base64 content. Identical retries before completion only |
| New pictures | No replacement or removal; unique ignoring case, ≤500 total, ≤10 MiB each. One Controller; stable upload ID (32 lowercase hex), name, size and SHA-256. Ordered base64 pieces ≤256 KiB from offset zero, final `done`. Restart at zero after restart or 2 minutes idle |
| Complete | Match both counts and finish uploads. Repeat identical counts only. Review lists all paths including renames beyond 50-file evidence limit. No automatic application |
| Retention | Only authorized reviewers see pending pictures. Publish only pictures in kept notes. Abandoned uploads swept after attempt and 7 days. Complete proposals persist until decision or ticket, notebook or project deletion |
