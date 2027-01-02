# Stored data

Complete inventory of server records, retention limits, cookies, and browser storage keys used by Factory. For privacy boundaries and external services, see [Your data](../features/your-data.md).

## Server storage

SQLite and PostgreSQL keep records across restarts with no general expiry. Memory storage loses in-memory database state on restart (planning, calendar, Inbox, mentions, live edits, page comments), while account files and encrypted alert files on disk remain separate. Notes require PostgreSQL and a file store.

All records below survive account removal on database-backed servers unless noted.

| Record | Location and retention |
| --- | --- |
| Account record | Setup account file. Removal disables sign-in, ends sessions, cancels open invites, and clears the account `email` field, but keeps username, display name, and sign-in details (a linked external sign-in may still hold an email). Failed sign-ins log client IP/prefix and keyed account digest (operator sets log retention) |
| Used invitations | Account file keeps inviter and accepter until links expire and expired invites are purged; new accounts retain who invited them permanently |
| Connected agent keys | Key fingerprint, account/agent name, permissions, created/last-used times. Account removal blocks keys immediately and attempts to delete records (may remain if deletion fails) |
| Tickets, comments, notes, files, runs | Server database and file store (code projects may also live in Worker folders); no timed expiry |
| Planning (schedules, templates, goals, criteria) | Database; no timed expiry. Removing a schedule stops future runs while keeping the record |
| Schedule history | Database; append-only audit log of create, change, pause, resume, and remove actions |
| Project memberships | Database; no timed expiry. Account removal blocks access but can leave the user ID listed until access is edited |
| Working files | Remote Worker finished ticket folders default to 24 h (`workspace_retention`); Controller code work copies default to 7 days (`work_copy_days`). Operators can change both; cleanup can run later |
| Calendar events | Database keeps event details and creator ID until deleted |
| Inbox notifications | Database keeps ticket notices and recipient IDs; newer notices can replace earlier ones |
| Ticket mentions | Database keeps mentioned user/agent names and IDs per comment |
| Canvas positions | Database stores card coordinates, last mover, and timestamp; overwritten on move and old positions may be evicted |
| Note versions | PostgreSQL keeps versions and contributor metadata |
| Live editing | SQLite/PostgreSQL keep saved page state and up to 1,000 steps per page (change, author, client ID, time) |
| Agent requests on pages (delegations) | Database keeps instructions and requester; prunes oldest finished requests past 1,000 |
| Comments on pages | Database keeps threads, replies, authors, and quoted passages |
| Phone alerts | Encrypted `phone-alerts.json` in setup dir: destination URL, account ID, time zone, sent-reminder state; kept until changed or removed |
| Browser push subscriptions | Encrypted `browser-push.json` in setup dir: account ID, push endpoint, encryption keys; kept until removed or delivery service reports gone |
| Backups | Operator-managed; removing an account never rewrites existing backups |

## Browser storage

`*` marks a variable segment such as a user, project, or ticket ID. On shared devices, sign out **and** clear site data. For session cookies and lifetimes, see [Your data](../features/your-data.md#this-browser).

### Local storage

Persists across tabs and sessions with no expiry until changed or cleared.

| Key | Purpose |
| --- | --- |
| `factory.theme`, `factory.calendar.view` | Color theme and week/month calendar view |
| `factory.projects.view.*`, `factory.assets.view.*` | Project list/canvas and asset row/card view choices |
| `factory.projects.recent.*` | Recent project selections (up to 50) |
| `factory.fold.sidebar`, `factory.fold.ticket` | Collapsed state of sidebar and ticket column |
| `factory.ticket.folded.changed`, `factory.ticket.folded.mentioned` | Collapsed file groups on a ticket |
| `factory.discussion.order`, `factory-backlog` | Discussion sort order and Backlog open/closed state |
| `factory.inbox.lastSeen.*`, `factory.inbox.lastSeen.*.opened` | Inbox read cursor and opened notice IDs |
| `factory.alerts`, `factory.alerts.tab-muted` | Browser alert enablement and per-tab muted alert types |

### Tab storage (`sessionStorage`)

Survives page reload until cleared or tab close. Signing out clears unsent text, leaving `factory.unsent.owner.v1`.

| Key | Purpose |
| --- | --- |
| `factory.unsent.owner.v1` | Draft owner ID so another user never sees prior drafts |
| `factory.drafts.v1`, `factory.drafts.open` | Saved ticket drafts and tray open state |
| `factory.board.folded` | Collapsed Done and Stopped board rows |
| `factory.compose.v1`, `factory.compose.for.v1`, `factory.compose.sent.v1` | Ticket compose form, context, and retry idempotency key |
| `factory.last-pair:*` | Last agent and checker pair chosen per project |
| `factory.comment.v1:*` | Pending comments and retry keys |
| `factory.followup.v2:*`, `factory.followup.v1:*` | Follow-up text/links and legacy text drafts |
| `factory.answer.v1:*`, `factory.stop.v1:*` | Unsent question answers and stop instructions |
| `factory.criterion.v1:*`, `factory.notes.v1:*` | Unfinished success criteria and line notes |
| `factory-notebook-draft:*` | Unsaved manual-save notebook page edits |
| `factory.settings.draft:*` | Unfinished non-secret settings forms |

### Offline cache

`factory-offline-v5` caches the offline fallback page, icons, font, styles, and script until replaced by a newer cache version or cleared.
