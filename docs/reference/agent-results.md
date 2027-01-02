# Agent results

What an agent can leave in the folder `hand-in/` of its run, and what Factory does with it. Factory reads only what the job allows. Update the Worker and the sandbox image together: an older image can lose a hand-in.

## Checking another agent's work

| Check | Constraint |
| --- | --- |
| The checking agent | Named. It gets a throw-away copy and publishes nothing. In the host sandbox the copy is read-only, and in the Docker sandbox only its words and [report](#report-about-the-turn) come back. **Without a sandbox nothing stops it from writing elsewhere** |
| What it checks | The commit at the head of the pull request when the job starts. If that cannot be fetched, the run fails with `check_commit`. Unpublished changes are only on the computer of the builder, so the check waits for it. Files that the project tells Git to ignore are not part of them |
| Answer | JSON of at most 8192 bytes, each `proof` at most 2048. `answer` is `good` or `needs_changes`; it must be `needs_changes` when a criterion failed. Anything missing or contradictory goes to a person |

```json
{"answer":"good","results":[{"id":"criterion-id","passed":true,"proof":"The field has a label."}]}
```

## Report about the turn

Each run or check of a ticket can leave one `hand-in/report.json`. It is plain text, and the limits count characters. **It changes no status, check, criterion or approval.** Replies to mentions have none.

| Field | Form |
| --- | --- |
| `state` | `finished`, `partial` or `needs_you`. Only `needs_you` makes the ticket wait for an answer |
| `result` | What can be used now, 240. Optional with `needs_you` |
| `left` | What is missing, 160. Required with `partial` |
| `details` | Optional, 4000 |
| `blocker`, `tried`, `need` | Required with `needs_you`: 160, 160 and 120. `need` is the question on the Board and in the Inbox |
| `steps`, `choices`, `pick` | Optional with `needs_you`. `steps` has 240; `choices` 2 to 5 with a different `label` (60) and a `meaning` (160); `pick` the number of the preferred one |

```json
{"state":"needs_you","result":"The form works.","blocker":"The address of the test server is not in the project.","tried":"Searched the project and its notes.","need":"Which address should the form use?","choices":[{"label":"Test server","meaning":"Use test.example.org."},{"label":"No address","meaning":"Leave the field empty."}],"pick":1}
```

A missing report, or one outside this form, is left out: the ticket shows the agent's answer. `choices` of a wrong number, size or type leave the question without them, and a wrong `pick` is left out. Known secrets are removed from each field. Whoever may read the answer of the run may read its report.

## Pictures and clips with a result

**Factory does not look for secrets inside pictures, films or sound**, so show sample data only. Reference plain files directly under `hand-in/evidence/` in answer or PR tables:

```text
| Requirement | Method | Observation | Lasting test |
| Mobile layout | Open at 390px | ![Choice](evidence/phone.png) | board.spec.ts |
```

| Media | Limit |
| --- | --- |
| PNG, JPEG, WebP, GIF, WebM, MP4 | Signature checked, no links. 12 files, 4 MiB each, 16 MiB total, 40 reported names including refusals. Captions and requirements ≤512 bytes |
| On the ticket | Uploaded within 10 seconds after the result. If that fails, the ticket has the text without the picture |
| In the pull request | A link to a file becomes its caption. Public links stay |

## Pull request text

The agent can write `hand-in/pull-request.md`. Without a usable file Factory writes its own text.

| Subject | Rule |
| --- | --- |
| File | UTF-8, at most 512 KiB, no link. The first line is the title, with or without `# `. The rest is Markdown. Known secrets are removed |
| Title | At most 100 characters. No words that skip CI, such as `[skip ci]` |
| **Becomes public** | The task, the success criteria and the reply of the agent can appear, with the job ID, a note that AI made it, the issue and the check commands. Write them as public text |
| `{number}` | Becomes the number of the pull request after it is open |
| A later run | On GitHub a new file can change the text alone. Without one the earlier text stays. GitLab changes the text only together with files |
| GitHub refuses the text | The commit is delivered. Edit the text there yourself |

## Files from an agent

Files in `hand-in/files/` become files of the ticket. The server needs PostgreSQL and a [place for files](server-storage.md#files).

| Subject | Rule |
| --- | --- |
| Kinds | PNG, JPG, WebP, GIF, AVIF, MP4, WebM, FIG, PDF or ZIP. No links. The same path again is a new version of the file |
| Limits | 40 files, 50 MiB each, 200 MiB together. In the Docker sandbox 16 MiB each, and 64 MiB for everything the run returns, code included |
| ZIP and FIG | At most 1000 entries and 200 MiB unpacked. No ZIP inside, links or encryption. Searched for keys that Factory knows, **not for other secrets** |
| Upload | Two minutes, before the run ends. Files that arrived stay, also when the run then fails. The others are lost |

**Back up the file storage together with the database, with the server stopped.** The database has only their names and sizes. See [Server storage](server-storage.md#files).

## New notes and tickets

An agent can add, never change or delete: the files go to the Controller, which checks what the job may do.

| Subject | Rule |
| --- | --- |
| `hand-in/notes/*.md` | At most 5. The first line is the title. `type: decision` or `type: research` in front matter sets the type |
| `hand-in/tickets/*.md` | At most 10. Without `ticket` the file is a new ticket and its first line the title. With `ticket` it is a comment on that one. `assign` names an agent from the list in its prompt, **which then starts** |
| `hand-in/tasks.md` | Up to 10 lines on this ticket, including in a mention reply. Use `- [Name] Do this` with one listed person or agent, or `- [] Do this` for nobody. Each task waits for those above it. No tasks on goal planning tickets |
| Together | 512 KiB of text. No links |

```text
---
ticket: A-61
assign: Builder
---
Please check the date picker on a phone.
```

Only a run that succeeds adds them, and known secrets are removed first. After that, stopping the job does not take them back.
