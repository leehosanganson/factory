# Publishing changes

Only trusted native [profiles](agent-adapters.md) publish. [No-publish runs](worker.md#runs-without-publication), public links and [folder projects](worker-config.md#projects-folder) do not open reviews.

## Static repositories

| Field | Requirement |
| --- | --- |
| `provider` | Match Controller `backend` (github/gitlab), `repositories` mapping, `base_branch` and GitLab HTTPS `base_url`. Worker uses private `token_file` and local `ca_file`. Mismatch stops run |
| `commit_name`, `commit_email` | Required human identity. Default title from first task line, ≤100 characters/256 bytes, commit includes Factory-Job trailer |
| [PR text](agent-results.md#pull-request-text) | Defaults may publish task, reply, file counts and check commands (≤120 characters). No secrets in arguments. GitHub poller issues linked without closing; not webhook or GitLab |
| Success | Required publication needs confirmed result except questions, hand-ins or accepted nonblank answer without edits. Required checks still apply to answers. Earlier uncertain write blocks no-change success. Upgrade both ends or expect `no_changes` |

## GitHub projects

| Connected project | Rule |
| --- | --- |
| Support | PostgreSQL remote Worker, `github_projects`, native profile, neither side GitLab. No built-in workers. One Controller token. Disconnect cancels queued jobs, **not running jobs**, and leaves clones |
| Claim | Connected display name or login and GitHub noreply address override static identity. Publishing claim includes project token for attempt only. Private Git helper restricted to HTTPS github.com; no token in prompt, agent environment, argv, stored config or logs |
| Checkout | Disposable cache under `<state>/factory/rest-server/projects/<alias>`. Base only, no tags. Filtered fetch can fall back to shallow or receive full history. **Reset and clean -ffdx discard local and ignored files**. Broken or redirected checkout replaced |
| History | Refresh failure need not stop execution. Offline old contents not guaranteed. [Checks](project-checks.md) have fallback lists; Docker agents lack branch history |
| Required checks | Add Checks and Commit statuses read to Pull requests, Contents and Metadata read. Actions read for failure output, otherwise name/link only. Explicit denial can bypass waiting; transient failures retry from 30s doubling to 10 minutes |
| Workflow edits | Owner decides whether to grant Workflows read/write or classic `workflow` scope. No automatic grant. Approve App installation changes and refresh token; retry saved commit or download instead |

## Git link projects

`git_projects`: public HTTPS only, native profile, no token or push. Fresh default tip without tags, hooks, helpers, redirects or submodules. Reject non-public addresses; **DNS can change before Git resolves again**. Initial clone and optional history share 2 minutes and 500 MiB. History failure can leave shallow copy; only successful clone replaces cache.

## Continuation

| Operation | Constraint |
| --- | --- |
| Follow-up | Keep original Worker and project unless moving review, confirmed fresh start or safe missing-copy recovery. Notebook affinity follows last success. Wait or create new ticket without files |
| GitHub | `Factory-Continue-PR: 1` supports corrections; 2 adds Update. Upgrade Controller, Worker and helper. Same ticket, project, repository and base |
| Update | One queued per result. Clean matching copy: temporary merge of published commits. Already included succeeds without checks or push. Otherwise check merge and publish merge commit only. Required failure preserves ticket. Conflicts or unsent work use correction path |
| Correction | Fetch branch, not tag. Keep local edits; advance only safely. Require open original request, matching branches and history containing confirmed commit. Recheck before non-force push. Branch movement can stop delivery. No replacement of closed or merged PR |
| Move | Named moved agent, last file-bearing run confirmed, `Factory-Move-PR: 1` plus continuation. Verify current open head and ancestry; no ignored files transferred. Read up to 3 × 1s, 250ms apart within 5s; fetch ≤2 minutes within job timeout |
| Ownership | Reported preparation failure before agent start keeps previous owner. Retry access/network failures there. Started or unreported move assigns new owner. `Factory-Ticket-Start: 1` resumes matching interrupted installs; update both sides. Unknown existing start record requires confirmation |
| Start afresh | `ticket_identity`: queue again and confirm. Older `no_files` may recover automatically without unpublished work. Require `Factory-Fresh-Copy: 1` and `fresh_copy` for unknown copies. Never bypass review validation. Start at latest verified head |
| Replacement | Same disk, ≥1 GiB free before preparation and installation. Existing private Worker-owned folder renamed `.kept-<ticket ID>-<job ID>` only when ready. Unsafe paths or collision stop it. Restore attempted on failure. Kept copies never automatically removed for space |
| GitHub text | Edits only intact factory:start/end section and unchanged Factory title. **Concurrent human edits can be lost** |

## Delivery

| Phase | Rule |
| --- | --- |
| Intent | Policy fixed at claim. Before dispatch persist commit for original branch or `factory/job/<job-id>`. Live ownership, no pending stop. Identical retries only. Confirm provider, repo, branch and commit together |
| Refusal | `not_sent` clears unused intent; confirmed refusal fails. Older peers may downgrade workflow refusal to push refusal or refusal to uncertainty. Inspect; never blindly replay |
| Uncertain | Lost push response, failed review call or expired lease with intent: **check first**. Previous head may lag: reread after 250ms doubling to 4s within 20s, never repeat write |
| `Factory-Delivery: 1` | Submitter or ticket owner may check or retry without access to another person's request/download. Same Worker, checked commit and text, no agent. Read-only checks require exact open head, unchanged commit may require matching job marker. No edits, approval or merge |
| Automatic checks | After 5s, 15s, 45s; persist across restarts. Manual check advances queue. Confirmed absence after last permits resend, failed lookup does not. Dispatch expires after 2 minutes; lost automatic attempt counts, lost manual result uncertain |
| New run or completion | Cancels queued delivery; taken blocks with 409 delivery_busy. Pause holds queue. No delivery on completed ticket |

## Secret check before sending

- Betterleaks scans new lines across unsent history, names, headers, messages and PR text locally, not ticket replies. No repository overrides. Excludes already published content, common lockfile bodies, recognized images and submodules. Binary data and passwords can escape detection. False positives possible. No protection from agents.
- History-only findings can trigger squash and rescan preserving merge parents. Stop on findings or incomplete scan (4 MiB/file, 32 MiB total, 30s or errors).
- `Factory-Secret-Check: 1` plus delivery: held commit, count, completion and ≤20 locations/kinds. Send back shares locations only with access. **Send anyway** overrides for exact commit and description; lost local text uses plain title. Normal retry rescans. Older Controllers refuse, older Workers may skip scan; built-in cannot override.

## Private copies

After failure, stop or timeout allow 30s for private zip (≤8 MiB, one retry). Folder projects and notebooks excluded. Controller sweeps daily after closure (`work_copy_days` 1–365, default 7); reopening resets clock. Ordinary downloads remain.

Downloads can omit suspect paths and additions, not necessarily existing secrets. **Retry sends original commits, including omitted paths**. Bundle contains flattened final work, not original history. In a clone containing the README's base commit, fetch to FETCH_HEAD:

```sh
git fetch change.bundle factory-change
```
