# Note downloads and exports

Reference for server-side notebook archives (`.zip`), Word exports (`.docx`), and browser-side exports (`.md`, `.csv`, formatted copy, print/PDF). All server downloads read saved text only; browser exports include unsaved edits.

## Access and common rules

- Server routes require a signed-in dashboard user who can open the notebook (`404` for missing or hidden notebooks/pages).
- Reject query strings, unsupported HTTP methods, and invalid page names before calling a Worker.
- For PostgreSQL notes, server ZIP and DOCX downloads run directly on the Controller without a Worker; if the file store is unreachable, picture operations return `503 file_unavailable`.

## Notebook archive (`.zip`)

`GET /v1/folder/notebooks/{notebook}/download`

| Property | Value |
| --- | --- |
| Content-Type / filename | `application/zip`; attachment `<notebook>.zip` |
| Included files | Valid saved pages (`<file>.md`) and notebook pictures beside them (same set as page listing) |
| Excluded files | History (`.git`), metadata, `sources/`, skipped files, and other folders |
| Unreadable pictures | Omitted without failing the archive; listed in `Pictures left out.txt` inside the ZIP |
| Size / count limits | 768 KiB total page text and 200 valid pages; exceeding either returns `413 notebook_too_large` rather than truncating silently |

## Word document (`.docx`)

`GET /v1/folder/notebooks/{notebook}/download/{page}.docx` (for example `download/plan.docx` for `plan.md`)

| Property | Value |
| --- | --- |
| Content-Type | `application/vnd.openxmlformats-officedocument.wordprocessingml.document` |
| Attachment filename | Derived from page title (max 100 runes): ASCII-safe `filename` plus UTF-8 `filename*`; falls back to file stem, then `page` |
| Supported Markdown | Title, headings (`#`→H1, `##`→H2, `###`+→H3; leading H1 matching title is not duplicated), paragraphs, bold/italic, bullet/numbered lists (nested up to 9 levels, 0–8), task checkboxes (`☐`/`☑`), links (`text (url)`), block quotes (up to 8 levels), inline/fenced code (monospace), pipe tables (up to 20 columns; extra row cells append to last cell). Unknown syntax stays plain text |
| Embedded pictures | Notebook PNG and JPEG files up to 40 pictures and 20 MiB total, scaled to text width. GIF, WebP, unreadable, and over-limit pictures render their alt text only |
| Safety | Contains only text, styles, numbering, and embedded pictures — no external links, fields, or macros |
| Limits and errors | `404 not_found` for missing page; `413 page_too_large` if generated XML exceeds 16 MiB |

## Browser exports

Browser exports run locally from the current editor/preview state (including unsaved edits) with no server request.

| Export | Output and rules |
| --- | --- |
| Download Markdown (`.md`) | Saves current text as `<file>.md` |
| Download table as CSV | Saves preview table `<n>` (1-based) as `<file>-table-<n>.csv`. UTF-8 with BOM (for Excel), CRLF line endings, RFC 4180 quoting, short rows padded. **Formula-injection guard:** cells starting with `=`, `+`, `-`, `@`, tab, or CR are prefixed with `'`, except plain numbers such as `-12` or `-3.5`. Not shown in History or agent reviews |
| Copy formatted text | Copies rendered HTML/rich text (title heading + body) to clipboard without wide-table scroll cues |
| Print or save as PDF | Opens browser print dialog for the rendered title and body only, in black on white |
