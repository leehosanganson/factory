# Publishing changes

How a Worker sends a change to GitHub or GitLab. The Worker pushes, not the agent: the token never goes into the prompt, the agent's environment, arguments, Git config or logs.

Nothing is sent for [runs without publication](worker.md#runs-without-publication), public Git links, [folder projects](worker-config.md#projects-folder) and profiles without an [adapter](agent-adapters.md).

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
| Support | An HTTP Worker with an agent that has an `adapter`. Not with a GitLab backend on either side, and not with built-in workers. The Controller has one GitHub token for all projects. Disconnecting a project cancels its queued jobs, **not running ones**, and leaves the clone on the Worker |
| Token and author | The Worker gets the token with each publishing job and forgets it afterwards. Git sends it only to `https://github.com`. Commits carry the name and GitHub noreply address of the connected account, not `commit_name` |
| Checkout | A clone of the base branch under `<state>/factory/rest-server/projects/<alias>`. **Each run resets it and deletes all local and ignored files**: do not work in it |
| History | Agents can compare with the base branch, not in the Docker sandbox, which has no `.git`. Old file contents may be missing offline |
| Waiting for GitHub checks | The token also needs **Checks: Read** and **Commit statuses: Read**. Without them Factory does not wait, and logs the missing permission. **Actions: Read** adds the output of a failed check. After other errors it tries again, 30 seconds to 10 minutes apart |
| Changes in `.github/workflows/` | GitHub can refuse them (`workflow_permission`) until the token has **Workflows: Read and write**, or the classic scope `workflow`. Grant it only if agents may change your CI. Then choose **Try again**: it sends the saved commit |

## Git link projects

A public HTTPS link, without a token and without a push. Each run takes the newest commit of the default branch, without tags or submodules. The clone has 2 minutes and 500 MiB.

The Worker refuses links to private addresses. **This is not a full protection**: the name can point elsewhere by the time Git looks it up again. Restrict the network of the Worker if that matters.

## Continuation

The next run of a ticket waits for the computer that has its files. If that computer is gone, move the agent, choose **Start afresh**, or make a new ticket.

| Case | Rule |
| --- | --- |
| Correction (**Send back**) | Goes on with the files and unfinished changes, and pushes to the same pull request. It must be open, on the same branches, and still contain the commit that Factory sent |
| Someone pushed to the branch | The Worker takes the new commits into a copy without local changes. Otherwise it stops and keeps the work. It never force-pushes |
| **Update** | Merges the base branch into the pull request, runs the checks and pushes the merge. An agent starts only when there is a conflict or unsent work |
| Closed or merged pull request | Stays as it is. Factory opens no other one for that run |
| [Moved agent](managed-agents.md#admin-changes) | The new computer fetches the open pull request. **Unpublished changes and ignored files stay on the old one.** It has 5 seconds to read the pull request and 2 minutes to fetch it |
| The move fails before the agent starts | The old computer keeps the ticket. Correct the access or the pull request, then **Start again** |
| **Start afresh** | Needed when the ticket's folder is missing or not usable (`ticket_identity`). Starts at the newest commit of the pull request, or from the project. It leaves unpublished changes behind and needs 1 GiB of free space |
| The old folder after a fresh start | Renamed to `.kept-<ticket ID>-<job ID>` beside it. Factory never deletes it: take what you need, then remove it |
| Text on GitHub | Factory changes only its own section and an unchanged title. An edit by a person at the same moment can be lost |

Update the Controller, the Worker and the sandbox image together: older versions leave updates and moves waiting.

## Delivery

| Phase | Rule |
| --- | --- |
| Before the push | The Worker tells the Controller which commit it sends. New work goes to the branch `factory/job/<job-id>`. Target and branch come from the Controller, not from the Worker or the agent |
| Refused | The run fails with the reason. The branch did not change |
| Uncertain | The answer was lost, or the Worker stopped after it named the commit. **Check the provider before you send again**, or you can get a second pull request |
| **Check** and **Try again** | For the person who started the run and the ticket owner. **Check** only reads. **Try again** sends the saved commit and text from the same Worker, without an agent |
| Automatic checks | 5, 15 and 45 seconds after an uncertain result. If the last one finds that the change is missing, you can send again. A failed lookup does not allow that |
| New run, or ticket completed | Cancels a waiting delivery. While one is being sent: 409 `delivery_busy`. A completed ticket sends nothing |

## Secret check before sending

The Worker looks for secrets in everything that it is about to send, with the rules of Betterleaks, and for the [values it knows](worker.md#values-that-a-worker-removes). The project cannot change the rules. **This is a net with holes, not a guarantee**:

- It reads new lines, file names, commit messages and the pull request text, in all unsent commits.
- It does not read ticket replies, content that is already published, pictures and submodules. In common lockfiles it looks only for the values it knows.
- It can miss passwords and secrets in binary or encoded data. It does not stop an agent that sends a secret itself.
- A secret that is only in an earlier commit: the Worker sends one new commit without it. Otherwise it sends nothing. It also stops when it cannot finish the scan: over 4 MiB in a file, 32 MiB in total or 30 seconds.
- The ticket shows at most 20 places and kinds, never the secret. **Send anyway** sends exactly that commit. An older Worker may not scan at all.

## Private copies

When a run or its publication fails, or it is stopped or times out, the Worker uploads a ZIP of the unfinished change, at most 8 MiB, within 30 seconds. Not for folder projects and notebooks. The Controller deletes it `work_copy_days` after the ticket is closed: 1–365, default 7.

The ZIP leaves out files and lines that look like secrets, and its README names up to 20 of those files. It can still hold secrets that were there before. **Try again sends the original commits, with what the ZIP left out.** To take the change into your own clone, which must have the base commit that the README of the ZIP names:

```sh
git fetch change.bundle factory-change
```
