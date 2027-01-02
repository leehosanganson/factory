# Review a ticket

Ready to review means a run finished, not that tests passed. Check the exact commit or files, the destination and any [earlier result](../reference/ticket-delivery.md) still awaiting approval.

## Approval

| Action | Who and effect |
| --- | --- |
| Approve | Submitter, current owner or operator. Can immediately merge the displayed GitHub pull request, [apply a folder change](../reference/project-connections.md#projects-folder) or accept an answer |
| Keep notebook changes | Sender or operator with access. Review the [proposed pages](agent-notes.md#reviewing-agent-results) again if the selection changed |
| Complete without approval | Submitter, owner or operator. Does not merge. Closed tickets cannot retry pending delivery |
| Send back | Submitter or owner. Starts another run on the ticket with your comment and review notes. Remote GitHub corrections reuse the pull request |
| Start again | Submitter or owner where offered. Repeats the attempt's task, not an unsent draft. Recheck [imported issues](../guides/github-issues.md) |

- Open criteria alone do **not** prevent manual approval or completion. Open [tasks](thread-model.md#tasks-in-a-ticket) do (`409 tasks_open`). [Paired checks](thread-model.md#build-and-check-on-one-ticket) have additional requirements.
- The app asks before approval with failed, incomplete or missing checks or unsent notes. An operator outside the ticket may lack private check details. **The merge API does not enforce this warning.** Deliberately disabled checks, readable document-only changes, unchanged answers and notebooks can need no warning.
- **Check this work** starts another run, not just a status read. Not offered for saved folder changes. Review [check exclusions and output](../reference/ticket-delivery.md#checks).
- Send notes with care: the message includes file, line number, quoted text and note, up to 4,000 characters combined. Unsent notes stay in this tab, tied to the old result even after another run.

## Downloads

- A zip is a copy, not a backup. It can omit files such as `.env`. **Retrying delivery can still send omitted files.** Check the manifest and review code on the host or in the archive. Apply `changes.patch` with `git apply`. For a website, back up first, copy `files` to matching paths, check removals in `READ-ME.txt` before deleting and test the pages.
- [File access and preview limits](../reference/web-proxy.md#files) differ for proof, returned files and downloads.

## Failed and lost runs

- Without a stated reason, the operator finds more in the Worker log. Unfinished changes are not approvable. A failed or stopped follow-up can leave an earlier successful change available.
- **Stopped** can precede process exit. Queued work cancels immediately. [Stop and send new instructions](ticket-comments.md#stop-and-send-new-instructions) waits for the run to end. Local changes may be unavailable after sandbox cancellation; notebook runs start from the current notebook, not stopped edits.
- **Interrupted** does not mean stopped. Check the process and publication before retrying. Factory never automatically replays the run. A new attempt does not settle the old one. See [operator recovery](../reference/ticket-delivery.md#interrupted-runs).
