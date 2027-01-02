# Assets

Tickets, notebook pages, pictures, schedules and project code share one sequence of IDs starting at `A-1`. Goals, events and notebooks have no ID. Memory storage restarts numbering after a restart.

## Asset IDs

- A page's ID belongs to its file name. **A new page with a deleted page's file name takes over its ID and the links to it.**
- Search by ID without regard to case or open `#asset/A-142`. A missing and a hidden asset look alike. Schedule pages require the operator. Use Ctrl+K beyond the loaded lists.
- Type `@` in notes or ticket comments for same-project links. Factory saves the title and ID. The ID determines the target; the saved words remain visible even without access.
- **Linked from** counts each visible source once, excluding self-links and code spans or blocks. Quotes, manual mentions and readable discussion count. Notebook file and title links also work within the notebook.

| [Asset queries](../openapi/rest-api-v1.json) | Limits |
| --- | --- |
| `/v1/assets` | Visible assets only, not for connected agents. `incomplete` flags a cut-short read or unavailable Worker |
| `project` or `links` | 1,000 assets including up to 500 tickets |
| `ids` | 100 IDs |
| `linked_from` | 1,000 sources; first 500 visible tickets and 8 MiB per notebook in filename order |
| Canvas links per notebook | 50 file or title links per page, 2,000 total plus 2,000 ID links. Not a cap on single-target lookup |
| Ticket links | 100 readable texts per ticket, 5,000 total |

## When an asset last changed

| Asset | Time and attribution |
| --- | --- |
| Ticket | Fields, criteria, comments, answers and run transitions, not progress or position. Only submitter and owner see who |
| Page | Latest version and contributors when open; Worker file time in lists. Newer file suggests an outside edit |
| Picture | Worker file time if available |
| Schedule | Last settings change, pause or resume and actor, not last run |
| Code | Checked-out commit at last scan, not uncommitted edits. For connected code, latest reported merge; approver or external account only for ticket holders |

## Weekly digest

| This week | Rule |
| --- | --- |
| Delivery | Only on this page and as copied text. Factory does not send the digest |
| Window | Monday midnight to Monday midnight, browser zone. Current week by default, no future weeks. Group by owner off |
| Finished | Completed or approved in that week, not merely delivered. Pull request links do not establish merge status |
| Visibility | Visible summaries may include others' titles. Project and pull request details for submitter or owner; notebook hand-offs for sender |
| Scan | 50 pages of 100 newest admissions; older work may be absent |
| Coming up | 50 dated lines from 20 notebooks. Current week includes overdue lines and your open goals overdue or due through today + 7 days. After 3 seconds missing notebooks can silently lose rows or review links |

## Local read-only preview

**Anyone reaching `/ui/preview` through a local proxy can read IDs and statuses across owners without signing in.** Never expose or tunnel it.

| Setting | Rule |
| --- | --- |
| `web_ui.local_read_only_preview` | Off by default. Enable with [web app](../reference/web-proxy.md), literal loopback `listen_address`, then restart. Bind proxy on loopback too. Not stock Compose networking |
| Preview | 25 tickets and 25 jobs. Any restricted project disables it (`503`) |
