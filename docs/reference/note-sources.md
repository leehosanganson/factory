# Note sources and web research

Reference for attaching reference documents and web research pages to notebook agent hand-offs. For route schemas, see the [HTTP API](../openapi/rest-api-v1.json).

## Storage models

- **Worker folder notebooks:** Sources live in `sources/` beside `pages/`. Factory never commits `sources/`, so files stay out of History, ZIP downloads, and agent results, and never block saves, Keeps, or restores.
- **PostgreSQL notebooks:** Sources live in the Controller's file store (`folder: ""` in list responses). Open or download with `GET /v1/folder/notebooks/{notebook}/sources?file=<name>` (append `&download=true` for download; database notes only). Tickets with documents wait for a Worker that supports database documents; if a document is missing or unreadable, the run fails to start. Losing access or stopping the ticket during web search cancels the run and removes temporary copies.

## Listing and uploading sources

- `GET /v1/folder/notebooks/{notebook}/sources` returns `sources` (`file`, `size`), `skipped` (`file`, `problem`), `truncated`, `folder`, `uploads` (`true` when uploads are supported), and `web_research` (for database notes, `true` when an eligible Worker offers web research; restricted notes require a sandboxed Worker).
- `POST /v1/folder/notebooks/{notebook}/sources` uploads in ordered chunks: `{"upload": "<32-hex>", "file": "<name>", "offset": n, "data": "<base64>", "done": bool}` or `{"upload": "...", "abort": true}`. Requires same-origin + `X-CSRF-Token`.

| Rule or limit | Value |
| --- | --- |
| Listed entries | Up to 200 entries (usable + skipped), sorted by name |
| Allowed types | `.pdf`, `.docx`, `.txt`, `.md`, `.csv` (case-insensitive) |
| Filename rule | 1–75 characters before the extension: `[A-Za-z0-9][A-Za-z0-9 ._()-]{0,74}`; no trailing space; forbids `id_*` and names containing `.env`, `.pem`, or `.npmrc` |
| File size / chunk size | 20 MiB max file; 256 KiB max chunk; first chunk must include first 8 KiB unless whole file |
| Concurrent uploads | 3 per notebook (`409 notebook_busy`); stale partial files expire after 2 minutes |
| File safety | No symlinks or FIFOs; Worker writes `0600` temp file in `0700` `sources/`, links without overwrite (`409 source_exists` if name exists), and fsyncs |
| Content checks | `.pdf` requires PDF header; text files forbid NUL bytes in first 8 KiB; `.docx` requires ZIP header and readable `word/document.xml` |
| `.docx` extraction limits | Unpacks `word/document.xml` in memory only; max 50 MiB unpacked, 20 MiB text, 1,000 XML element nesting depth; skips deleted tracked changes; password-protected `.docx` refused |

| Status and code | Meaning |
| --- | --- |
| `400 invalid_request` | Invalid filename, extension, or chunk offset |
| `400 worker_outdated` | Worker predates dashboard source uploads |
| `409 source_exists` | A file with that name already exists (never overwritten) |
| `409 upload_lost` / `409 notebook_busy` | Out-of-order chunk or 3 concurrent uploads already active |
| `413 source_too_large` | File exceeds 20 MiB |
| `422 unsupported` | `sources` is a symlink/file, or `.docx` cannot be extracted as text |

## Passing sources to an agent

- Pass `"sources": ["<file>", ...]` on `POST /v1/threads` only (not follow-ups or `POST /v1/jobs`). At most **10** distinct valid names per hand-off; reusing an `Idempotency-Key` with different sources returns `409`.
- A Worker advertises support via `notebook_sources`. The Controller fails a source job rather than handing it to an older Worker without `notebook_sources`.
- Before the agent starts, the Worker re-validates every file (name, regular non-symlink, size, magic/content) and copies them into `.factory-sources/` in the job workspace. `.docx` files are copied as plain text at `<file>.docx.text` with instructions to cite the original `.docx` filename. Copies are removed before committing results and on pre-run failure. Missing or invalid sources fail the job before the agent runs.
- Whether an agent can read PDFs depends on the agent and tools on its Worker. Source files cannot be opened from the review UI, renamed or deleted in the dashboard, or attached to follow-ups.

## Web research

- Set `"web_research": true` on `POST /v1/threads`. Refused unless a connected Worker offers web research for the ready notebook (with no alias conflict; restricted database notes require a sandboxed Worker).
- Before the agent starts, the Worker sends the trimmed request text (up to **1,024 bytes**) to its search service and saves up to **10** fetched pages as Markdown in `sources/` (or the Controller store for database notes, so they appear in Assets). The Worker fetches outside the offline sandbox; the agent receives temporary copies and instructions to cite URLs and treat fetched text as data, not instructions.
- If search fails or finds no usable pages, the agent still runs and the job records `"web research found no pages"`.

## Review citation check

Results from hand-offs with sources include `sources` in the review. The dashboard checks changed text for standalone filename mentions (so `data.md` does not match `a.md`) plus adjacent page/section references (up to 8 per file), and flags up to 20 added lines containing numbers without a cited filename or URL (truncated to 160 chars; ignoring headings, table rules, code blocks, list markers, and `@YYYY-MM-DD` dates). This is a text match, not fact verification.
