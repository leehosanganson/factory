# Ticket delivery and recovery

[Approval](../features/review.md) decides what to keep. Retrying delivery sends existing work; restarting runs the agent again.

## Checks

| Result | Interpretation |
| --- | --- |
| No files changed | An answer alone can succeed without a pull request. An unresolved earlier send can still fail it. If publication is required, neither changes nor an answer means failure |
| No checks | Not a pass. Check [project settings](project-connections.md#project-checks). Only readers of changed lines see retained output. Only an operator can see configured commands |
| Documents only | Reading replaces the check prompt only for a complete list of fully readable `.md` or `.markdown` changes with no deletions and no checks |
| Exclusions | Hidden paths, instruction files such as `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `QWEN.md`, `SKILL.md`, variants and names ending in `instructions.md`. Also directories named `agents`, `commands`, `instructions`, `prompts`, `rules` or `skills` |

## Merge on the host

| Decision | Effect |
| --- | --- |
| GitHub Approve | Requires available merge credentials and a live eligible review. A running job or question blocks approval. Check which run supplied the change: a failed, stopped or empty follow-up can leave an earlier pull request eligible |
| Reviewer asked for changes | `409 changes_requested`: approval is refused until the host review changes. Send back or settle it on the host |
| Source moved | Review the new commit on the host. Checks refer to the recorded commit. Without a recorded commit, merge on the host and close separately |
| Destination moved | Verify the new destination before approving again. Factory checks the displayed base before calling GitHub; GitHub cannot make that comparison atomic with the merge. The source commit is guarded in the merge call |
| Host unavailable | A saved review or publication link is not current approval or proof of branch protection. If the merge succeeded but recording failed, refresh with the connection active |
| External GitHub or GitLab merge | Automatic completion needs a reviewable ticket, every delivery of the latest run merged at its recorded source commit and no outstanding criteria. Comments and older links do not count. A revert does not reopen the ticket |
| Background checks | Startup and roughly every minute; recheck open requests after at least 5 minutes, closed unmerged ones after 30, longer on host backoff. Checks never merge or tick criteria |

See [who can merge and each answer](ticket-api.md#merge). For [HTTP API](../openapi/rest-api-v1.json) callers, send `If-Match` with the quoted latest job ID even for an earlier change. Omitting it can approve a newer result. Use the displayed destination (`Factory-Expected-Base`) or confirmed folder branch (`Factory-Open-Branch`) as specified there.

## Update or send back

- **Update** can bring the base branch into an open GitHub pull request when both changed a file but GitHub reports no conflict. Only an eligible ticket holder with a supporting Worker can start it. Opening the ticket never does. No comparison is not proof that the base stayed put.
- On `409 behind`, refresh and update, or use GitHub if unavailable. Review the new result before approval. A new commit may need a fresh [paired check](../features/thread-model.md#build-and-check-on-one-ticket). A failed update can leave the earlier publication eligible.
- A correction continues from the review branch including later commits. A closed, merged, unreadable or unexpectedly changed review can stop it. Check access and Worker version before starting over.

## Delivery problems

Only the submitter or current owner on an open ticket can request these operations, not an operator by role alone. The computer must be online. Downloads may still work offline.

| State | Action |
| --- | --- |
| Refused | Fix permissions or connection. **Try again** sends without rerunning the agent. A commit can arrive even when the description update fails; no automatic recheck after refusal |
| Uncertain | After up to three automatic checks, use the read-only host check. A crash after recording intent does not show whether sending started. No answer: check again. A missing request or correction permits retry but does not prove the original cause |
| Possible secret | Review up to 20 findings (kind, path and line, not value), omitted counts and incomplete scans. Prefer sending back to remove secrets. Ordinary retry cannot release the hold |
| Send anyway | Requires an online Worker with [secret checks](publishing.md#secret-check-before-sending). Explicitly authorizes the reviewed commit only, records who and when, and can expose credentials to the host |
| Send or check queued | Starting again or completing can cancel it before a Worker takes it. Closing does not resolve earlier external effects |

## Moving work between computers

- Leave a correction queued for the original computer to retain local work. A published GitHub change can follow the agent automatically if the branch still contains the delivered commit. Ignored and unpublished files do not follow. Confirm uncertain first delivery before sending again.
- On PostgreSQL, **Start afresh** keeps the queued correction and history but **abandons local changes for this run**. It uses a clean copy or the current review branch, not the old edits. It does not copy or delete the old computer's files. Uncertain local folders can be set aside. No notebook support.
- Only a holder who can read the run can confirm, for the first waiting correction and its project. Confirm each move separately. If preparation fails before the agent starts and the Worker reports it, the previous computer still holds the files. Without a report, assume possible changes on the new computer.

## Interrupted runs

| Store | What needs investigation |
| --- | --- |
| SQLite | Running at startup |
| PostgreSQL | Running without a current lease by database time |
| Memory | No durable startup record |

1. Operator: check Settings → Activity, including older interrupted runs. Unavailable recovery data or a count of zero does not establish process exit.
2. Inspect history, confirm the process stopped on the computer and check provider effects. Do not dispose of a run that may have published changes here.
3. Mark failed or stopped only after investigation. Neither stops processes nor repeats work. On concurrent change reread first. Steps: [Interrupted work](../guides/interrupted-work.md).
