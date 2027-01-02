# Notes

Notebooks hold shared Markdown pages and pictures for a project. People edit live together, save versions, comment on passages, and review agent changes.

## Access and editing

| Action | Who |
| --- | --- |
| Read, search, create, edit, add pictures, comment, decide suggestions | Any signed-in user who can open the notebook |
| Rename a multi-folder project or move accessible folders | Anyone who sees the project |
| Set/remove the main folder, or delete the project | Creator or admin |
| Review or act on an agent hand-off result | Submitter or admin who can open the notebook |

- Restricted notebooks return `404` to users without access.
- Live editing saves automatically (60 s idle, 1 s after the last tab leaves, on leaving a changed page, or when an agent gets its copy of a database notebook). Non-live pages use manual save and store unsaved text in tab storage (`factory-notebook-draft:*`).
- Live pages store no local draft; leaving with unaccepted typing can lose it. After >10 s offline, edits queue locally and never auto-send on reconnect (**Send**, **Review**, or **Discard**).
- Page comments live in Factory's store, never in Markdown. Agents do not read or reply to them, and they trigger no Inbox alerts. Only an author can delete a message; deleting the first message deletes the thread.

## Page types

Every page is a `note`, `decision`, or `research` page. A YAML-style head at line 1 sets the type and stays in history, downloads, and agent copies:

```markdown
---
type: decision
---
# Which paint we use
```

Pages without a valid head default to `note`. The head holds at most 59 lines between `---` markers; extra `key: value` or `#` lines stay untouched. Lines between dividers without a valid `type:` remain ordinary page text.

## Pictures

Show a notebook picture with `![Alt text](Kitchen%20plan.png)`. Only PNG, JPEG, GIF, and WebP files in the same notebook's `pages/` folder load. SVG files and external image URLs are refused.

Before upload, the browser strips metadata (such as camera and location) from PNG, JPEG, and WebP files and scales sides over 2,560 px to fit. GIF files upload unchanged.

## Finding pages

Search in **Ctrl+K** / **Assets** (`GET /v1/folder/notebooks/search?q=...`) matches all words across titles and saved text, case-insensitively, title matches first. Live edits appear in search and links once saved (on page leave, or after 60 seconds idle).

**Linked from** lists project notes and tickets referencing a page via Markdown links, `[[Title]]`, or `#asset/A-<id>` links, scanning up to 8 MiB of pages per notebook.

## Limits and gaps

| Limit | Value |
| --- | --- |
| Page size | 256 KiB UTF-8 |
| Pasted table | 20 columns. Cells beyond column 20 are left out |
| Pages per notebook | 200 |
| Picture size / count | 10 MiB / 500 per notebook |
| Folder notebook total | 200 MiB and 5,000 files |
| Open page comments / messages / length | 200 / 100 per thread / 4,000 characters |
| Multi-folder projects per person | 100 (requires SQLite or PostgreSQL) |

- Every Worker serving a folder notebook must mount the same projects folder.
- Multi-folder projects and canvas card positions require a durable database; memory storage disables both. Canvas shows up to 200 notes per notebook.
- Notebook titles are not checked against GitHub or Git-link project aliases.
- Pictures and source files cannot be renamed or deleted in the dashboard; edit the folder directly. Renaming a page or picture in the folder assigns a new [asset ID](assets.md#asset-ids).
- See [Note storage](../reference/note-storage.md), [Note history](note-history.md), [Agent notes](agent-notes.md), [Dated notes](dated-notes.md), and [Live editing](../reference/live-editing.md).
