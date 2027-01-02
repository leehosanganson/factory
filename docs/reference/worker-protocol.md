# HTTP Worker protocol

Rules for a program that talks to `/v1/worker/` in place of `factory worker remote`. The [contract](../../workers/CONTRACT.md) has the order of calls, the heartbeat (every 5 seconds, stop after 40) and the lease of one minute. [OpenAPI](../openapi/rest-api-v1.json) has the messages. Headers named `Factory-…` say what a side supports.

Keep the `owner_token` of a claim out of everything that people can read: it allows changes to the job.

## Assignment

| Request | Rule |
| --- | --- |
| Sign-in | `Authorization: Bearer` with the [shared secret or the key of this computer](worker-keys.md). Only the join call needs none |
| JSON | One value, without unknown or repeated fields. Claims and heartbeats at most 512 KiB |
| Claim | A new boot ID at each start and a new claim ID for each claim. All IDs: 1–128 letters, digits or `._:-`, starting with a letter or digit. Names 1–16 repositories. Repeat a claim without an answer unchanged; a changed one conflicts |
| Which job | The oldest one that this Worker can run. For a folder project it must have reported the folder as ready in the last 60 seconds |
| Later calls | Send the job ID, `generation`, `worker_id`, `boot_id` and `owner_token` of the claim. Others are refused |
| No answer, 429 or 5xx | Send the same claim, heartbeat or finish again after 1 second. Each call has 15 seconds |
| Finish | `succeeded`, `failed`, or `canceled` only when someone asked for a stop; `succeeded` is then refused. A refused or uncertain [delivery](publishing.md#delivery) is `failed`. `evidence` is required: [checks](project-checks.md#what-a-check-printed) and at most 4 limitations from a fixed list |
| Task hand-in | Claim with `hand_in: true` and `Factory-Hand-In-Tasks: 1`. Only if the claim returns `hand_in_tasks: true`, send [tasks.md](agent-results.md#new-notes-and-tickets) as one `hand_in.files` entry of kind `tasks` on success |
| Report | Claim with `Factory-Hand-In-Report: 1`. Only if the claim returns `hand_in_report: true`, send the agent's [report](agent-results.md#report-about-the-turn) as `evidence.report` |
| Older Controller | It answers 400 to a field it does not know. Send the finish again without the optional fields |
| Reply | At most 8192 bytes, also for a failed run. Never put logs in it |
| `Factory-Steps: 1` | Claude Code and Pi outside Docker report what kind of step they are in, never commands or text |
| `Factory-Ticket-Steps: 1` | This Worker can do both steps of a [build and check](ticket-build-check.md). In Docker the image needs the label `factory.ticket-steps=1` |

Only the person who started a job sees its model, its isolation and the facts below. An operator who may open a notebook also sees them in the review of a result for it. A report about isolation (`process` or `sandbox`) is dropped after 10 minutes.

### What did a run

A claim can have these headers. The Controller keeps them with the run, and they never change. The [job](../openapi/rest-api-v1.json) shows them in `run` as `worker_profile`, `worker_profile_version`, `program` and `program_version`.

| Header | Form |
| --- | --- |
| `Factory-Worker-Profile` | `Linux/1.0.0`: the name and version of a [described Worker](../../workers/README.md). A name has at most 40 letters, digits, spaces and hyphens |
| `Factory-Agent-Versions` | `claude=claude/2.1.358, second=codex`: for each agent its name in the configuration, its adapter and its version, if that is known. At most 16 agents and 1600 bytes |

A fact without this form is left out, and the claim still works. Versions have three numbers. The version is the one that the Worker knew at the claim.

A run has no version when:

- it used your own program;
- a script starts the agent, except npm packages, scripts in Factory's own image and Nix scripts that start a file in the Nix store;
- the agent did not say a version within 10 seconds;
- it started before the Worker had read one, just after a start or an update;
- the Docker sandbox used another image than the one that Factory published.

**Known gap:** when a compiled launcher or an npm package starts another program, and only that program is updated, the old version can stay for up to 10 minutes.

## Ticket replies

| Claim | Context |
| --- | --- |
| `project_replies` | The agent gets a throw-away copy of the project, with its normal tools and isolation. The copy has the unpublished edits of the ticket if this Worker holds them |
| `reply_jobs` | For an older Controller. Pi or Claude Code in an empty folder, without tools |
| Both | No earlier conversation, questions, checks or publication. At most the job timeout. The Worker deletes the copy afterwards, or after a crash at its next start. Only a project reply can add notes and tickets |
| Failure | The reply fails when the person lost access, the project is gone, or it waited more than 10 minutes |

With `Factory-Criteria: 2` the agent ends its answer with one line for each success criterion, `ID: done` or `ID: not done: reason`, and then the marker from the prompt. A list with a mistake ticks nothing. The Worker removes these lines from the reply and the pull request.

## Project context

| Capability | Access and limits |
| --- | --- |
| `project_notes`, `Factory-Database-Notes: 1` | The project's notes. **Only those that everyone who can open the project of the job can open**, checked at each call. 1 MiB of pages per call, pictures in pieces of 512 KiB with size and SHA-256 |
| `past_tickets` | The newest 50 approved or done tickets of the project, under the same rule. Request and answer at most 4 KiB each, 256 KiB together |
| Notes not available | 503: repeat the claim. If the local copy fails, the run goes on without notes and the Worker logs it |
| Copies on the Worker | Beside the checkout, in Docker in `/work/job/notes`. Read-only in the host sandbox. Deleted before the checks. After a crash a copy can stay until the next run of the ticket; delete left notebook run folders yourself |
| Finish | Lists the notes the agent got and those left out. The Controller cannot test this list |

## Database notebook proposals

| Phase | Constraint |
| --- | --- |
| Support | `Factory-Working-Notes: 1` and `Factory-Notes-Hand-In: 1`. A Worker with only the first gets no such ticket, because it would lose the new notes, tickets and proof: update it. In Docker the image needs the label `factory.working-notes=1`: if tickets wait for it, update the image and restart the Worker. `Factory-Note-Sources: 1` adds documents, `Factory-Note-Research: 1` [web research](worker-config.md#web-research) |
| Copy for the agent | At most 200 pages and 500 pictures: otherwise 413 and no run. Documents only of this ticket, in pieces of 2 MiB. A 404 means that access ended: stop and delete the copy |
| Research | Only when the person asked. Sent before the agent starts: pages 1–10, 256 KiB of Markdown each |
| Earlier result | The last changes that nobody has decided on yet. Reading them decides nothing |
| Change | One call for each page ID or new path, text as base64. Only an identical repeat is accepted |
| New pictures | At most 10 MiB each and 500 together with the copy. No replacing or removing; names differ also without regard to case. Pieces of 256 KiB in order, the last with `done`, all to the same Controller. After a restart or 2 minutes of silence begin again at offset 0 |
| Complete | Send the number of changes and of pictures. They must match. Nothing is applied until a person decides |
| Storage | Only people who may review see the new pictures. Uploads that were never completed go after 7 days. A complete result stays until someone decides, or the ticket, notebook or project is deleted |
