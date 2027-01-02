# Your data

**Removing your account ends access. It does not erase your work.** Ask your server administrator what they retain and which external services are enabled before sharing sensitive data. Factory is not made for children.

For data copies, corrections, or deletion requests, contact your administrator outside Factory.

**If you serve children:** Account setup does not verify age or collect parental consent. Check applicable age limits, notice, consent, access, and deletion laws for both your server and any connected third-party services before inviting children.

## On this server

- **Persistence:** SQLite and PostgreSQL retain data across restarts with no general expiry. Memory storage loses database records on restart (tickets, planning, calendar, Inbox, mentions, live edits, page comments); account files and alert files on disk remain separate. Notes require PostgreSQL and a file store.
- **Account removal:** When an admin [removes a member](people.md#members), Factory blocks sign-in immediately, ends sessions, cancels open invites, clears the account email field, and attempts to delete connected-agent keys. The account record (username, name, linked sign-in metadata, which may still contain an email) and all authored work remain.
- **Backups:** Operators control backup schedules and retention; a [Compose backup](../guides/compose-backup-restore.md) can contain accounts and work, and removing an account does not rewrite prior backups.
- **Cleanup defaults:** Remote Worker finished-ticket workspaces default to 24 hours (`workspace_retention`); Controller work copies default to 7 days (`work_copy_days`).

For every stored record type, retention rule, and browser key, see [Stored data](../reference/stored-data.md).

## Other services

External services govern their own retention; removing a Factory account does not delete data already sent to them. Ask your administrator which apply:

| Service | Data sent |
| --- | --- |
| AI model providers | Task text, discussion, highlighted passages, chosen source files, and the code or notes that the agent reads |
| Code hosting (GitHub / GitLab) | Fetch requests, commits, and PR titles/descriptions (may include task text and agent replies) |
| Web research (SearXNG) | Trimmed request text as search queries; Worker fetches result sites |
| Alerts (phone / browser push) | Notification text (sometimes with links or ticket titles); browser push uses encrypted payloads with up to 24 h delivery TTL (not device deletion) |
| External sign-in (OAuth / OIDC) | Sign-in request to this Factory site; returns account ID and configured profile/group fields |

**For operators:** Disclose only active services, plus your contact, gateways, storage locations, cleanup settings, and log/backup/provider retention (mark unknown periods as unknown). Example:

> When we publish a change, GitHub receives the commits and pull request. It may include your task and the agent's reply. Ask us about GitHub's retention rules.

## This browser

On a shared device, save your work, sign out, and clear this site's data — signing out alone does not clear all browser storage.

| Cookie | Purpose | Max lifetime |
| --- | --- | --- |
| `factory_operator_session` | Active sign-in session (admin or member) | 8 hours or sign-out |
| `factory_known_device` | Bypasses username lockout on recognized browser | 90 days (invalidated on server restart) |
| `factory_sign_in_step` | Links password check to second step | 5 minutes |
| `factory_sign_in_flow` | Matches external sign-in provider callback | 10 minutes |

Factory also stores UI preferences in `localStorage`, unsent drafts in `sessionStorage`, and offline assets in cache `factory-offline-v5`. See [Stored data](../reference/stored-data.md#browser-storage) for the full key list.
