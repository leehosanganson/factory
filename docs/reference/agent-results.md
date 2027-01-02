# Agent results

Use only the claim's permitted outputs. Update Worker and Docker helper together. [Worker API](../openapi/rest-api-v1.json).

## Checking another agent's work

| Check | Constraint |
| --- | --- |
| `Factory-Ticket-Steps: 1` | Named native agent outside Docker. Disposable copy; no publication or write hand-in. Host sandbox makes checkout read-only, state writable. **Unconfined checks can write** |
| Input | Exact PR commit fixed at claim or `check_commit` failure. Unpublished edits require builder computer, never fresh replacement. Notes use saved proposal including pictures and deletions; missing fails. Without changes use current notes and answer |
| Continuation | `Factory-Ticket-Files: 1` separates conversation position from prior files. A standalone Check leaves none |
| JSON | ≤8192 bytes or smaller harness limit, proof ≤2048 bytes per criterion. Failed criterion requires `needs_changes`. Missing, duplicate, contradictory or truncated results require human decision |

```json
{"answer":"good","results":[{"id":"criterion-id","passed":true,"proof":"The field has a label."}]}
```

## Pictures and clips with a result

Use sample data only: names and text checked for secrets, **not pixels or sound**. Reference plain files directly under `hand-in/evidence/` in answer or PR tables:

```text
| Requirement | Method | Observation | Lasting test |
| Mobile layout | Open at 390px | ![Choice](evidence/phone.png) | board.spec.ts |
```

| Media | Limit |
| --- | --- |
| PNG, JPEG, WebP, GIF, WebM, MP4 | Signature checked, no links. 12 files, 4 MiB each, 16 MiB total, 40 reported names including refusals. Captions and requirements ≤512 bytes |
| Delivery | Read before checks, upload after accepted finish within 10s including retry. Warning on failure; first batch per claim wins, reclaim clears it. Older peers may omit. No comment proof |
| Publication | Public links remain; local links become captions. Ticket reference does not prove successful upload |

## Pull request text

| `hand-in/pull-request.md` | [Publication rules](publishing.md) |
| --- | --- |
| Optional | Single-link regular UTF-8 file ≤512 KiB, separate from note limits. First nonempty line is title (optional `# `), rest Markdown/HTML. Secrets removed; imitation markers blocked; long bodies shortened |
| Title | ≤100 characters and 256 bytes. No job marker or CI skip directives (skip ci, ci skip, no ci, skip actions, actions skip, skip-ci, ci-skip in brackets, case insensitive). Invalid file uses defaults |
| Public text | Job and AI attribution, known issue and checks. Criteria may be published: use public wording. Missing evidence marked unchecked; later independent Check doesn't rewrite it |
| `{number}` | Omitted at commit/open, one fill attempt after confirmation. Retry finding open request attempts text update (title only without usable file) |
| GitHub corrections | Usable new hand-in can update text alone retaining earlier checks. Otherwise retain previous authored body and title or regenerate defaults for changed files. Older Workers and GitLab require file changes |
| Edit refusal | 4xx leaves delivered commit without updated text; edit manually. Exceptions: 408, 429 and GitHub 403 with Retry-After or zero remaining quota are uncertain, as are lost replies, stale reviews and server errors |

## Files from an agent

| `hand-in/files/` | Requires `Factory-Return-Files: 1` and `return_files` grant, PostgreSQL and file store |
| --- | --- |
| Ticket or project reply | PNG, JPG, WebP, GIF, AVIF, MP4, WebM, FIG, PDF or ZIP. No links. Relative path ≤512 bytes; same path updates asset |
| Limits | 40 files, 50 MiB each, 200 MiB total. Docker: 16 MiB each and 64 MiB entire result including code and state |
| ZIP including FIG | Scan original and entries for known credentials. ≤1000 entries, 200 MiB expanded. No nesting, links, encryption or unreadable entries |
| Before finish | 1 MiB pieces, two minutes to upload. Only checksum-complete files visible. Delivered files survive failure or stop; interrupted unsent files unrecoverable |

**Stop writes and back up and restore file storage with the database** (setup files directory or configured S3). Database holds metadata only. Keep older objects for comments. Removing project folder retires assets for daily cleanup.

## New notes and tickets

| `hand_in: true` both ways | No extra credentials or sandbox access |
| --- | --- |
| `hand-in/notes`, `hand-in/tickets` | Direct Markdown files only, no links or second names. Title first. Optional YAML front matter: note `type: decision` or `type: research`. ≤5 notes, 10 tickets, 512 KiB combined text, 255-byte names, 40 reported files |
| Assignment | Only with choices in private `Factory-Agent-Prompt: 1` instructions. Older Controllers may create tickets instead of comments. For a new ticket omit `ticket` and start body with title; one file per ticket |

```text
---
ticket: A-61
assign: Builder
---
Please check the date picker on a phone.
```

- After agent success, before checks: read, redact and remove hand-in. Controller checks permissions and limits at finish. Decisions survive retries; stop before processing creates nothing, later stop cannot cancel. Interrupted jobs can leave created notes.
- Notes unavailable (503): retry up to two minutes. Failed ticket attachment can still leave created items. Older Controllers may omit hand-in; retry capability every 10 minutes. Older helpers can miss link refusals and Gemini file access.
