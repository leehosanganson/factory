# Bring GitHub issues to Backlog

Check [project access and the shared GitHub token](../reference/project-connections.md#github) first. GitHub does not check each reader's personal permissions.

## Import without starting work

1. Open GitHub issues from a project or Backlog. You need access to every project receiving issues from that source and permission to create tickets in the destination.
2. Select open issues and add them to Backlog. Expect one unassigned ticket per issue, no run and no GitHub write. Applying an intake label later does not start that ticket or make another.
3. If only some imports succeed, retry the rest. Deselect closed issues. A failed read does not mean the list is empty.
4. Open the ticket and review the current title and report, including nested and numbered checklist items. Only someone allowed to act on the ticket can review it. Failed refreshes leave old text visible. Oversized edits can update open/closed state without replacing text.
5. Check the issue again before starting, assigning an agent, answering, sending back or approving. It must still be open at the reviewed version. Ordinary comments that cannot reach or start an agent, date edits and closing remain possible without GitHub.

| Change | Effect |
| --- | --- |
| Queued run | Saves the reviewed title and report. Restarting uses the reviewed version, not the failed run's text |
| Mention | Agent gets saved title; report only if the person mentioning it can read ticket text |
| Issue edited, closed or missing | Cancels a waiting start. Reopening alone starts nothing. Edits during work do not interrupt it or change its input |
| `409 issue_changed` | Refresh and review again |
| `400 issue_too_large` | Shorten the issue before importing |
| `429 github_rate_limit` | Wait before retrying |

## Start work from a label

**Anyone allowed to apply the label can submit the issue text to an agent.** Restrict label access first.

1. As operator, use Settings → Issue intake on PostgreSQL. Choose the connected project and label (default `factory`, no comma). Each project has one label: enabling another turns the first off. Ensure the token can read issues and remove labels.
2. Check [intake ownership](../reference/intake-owner.md) before enabling. The Controller registers the repository and label as a poller.
3. Check the next poll and the ticket. A new labeled open issue becomes work for the enabling operator. After creation Factory removes the label, without closing or commenting on the issue.

| [Intake API](../openapi/rest-api-v1.json) | Rule or remedy |
| --- | --- |
| `/v1/intake` | Operator browser session only. SQLite and memory: `503 durable_store_required` |
| Polling | About once a minute with jitter. Failure backoff shared across projects, base capped at 15 minutes |
| `409 intake_owner_conflict` | Resolve webhook, CLI poller or orphan registration with the CLI first |
| `issues_forbidden`, `token_rejected` | Check Issues permissions or replace the token |
| `rate_limited` | Wait for GitHub |
| `owner_no_access` | Restore project access. Labels remain; other projects continue |
