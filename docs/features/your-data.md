# Your data

**Removing your account ends access. It does not erase your work.** Before sharing something sensitive, ask the person who runs this Factory server what they keep and which services they use. Factory is not made for children.

For a copy, a correction or a removal request, contact your admin outside Factory. If several people administer the server, ask any of them to put you in touch with whoever handles data requests. If you run it yourself, check your storage, backups and service agreements below.

**If you serve children:** Before inviting them or collecting their data, check which laws apply where you and they live. Find out what age limits, notices, parental consent, access and deletion rights apply. Check whether you and your providers can meet those duties. Factory's account setup does not check age or collect parental consent.

## On this server

**Ask how the server stores work.** SQLite and PostgreSQL databases keep records across restarts. A server using memory loses the records it holds there on restart. That includes planning data, calendar events, Inbox notifications, ticket mentions, live edits and page comments. Account files, alert settings on disk and notebook history in Git are separate.

- **Your account.** Factory keeps your username, name, email if supplied and sign-in details to identify you and control access. A sign-in lasts up to 8 hours. To limit password guessing, Factory logs failed attempts with a network address or prefix and a coded account identifier. The operator decides how long to keep logs.
- **Your work.** Factory saves tickets, comments, notes, files and run results so the team can work together and see who did what. There is no general expiry for this history on a database-backed server.
- **Planning.** Schedules save what to run and when. Removing one stops future runs but keeps the record. Request templates save tasks for reuse, goals group tickets around an outcome, and success criteria say when a ticket is done. In a database, these records have no timed expiry. Templates, goals and criteria stay until deleted.
- **Project memberships.** These lists control who can open a restricted project. They have no timed expiry. Removing a member's account blocks access but can leave their ID on the list until someone changes project access.
- **Working files.** Workers keep files to run agents. Cleanup of eligible finished ticket folders on remote Workers defaults to 24 hours after completion. The server's separate work copies of code changes default to 7 days after completion. Operators can change both periods. Cleanup can happen later.
- **Backups.** Operators choose when to make and retire copies for recovery. A [Compose backup](../guides/compose-backup-restore.md) can include both accounts and work. Removing a member does not rewrite earlier backups.

When an admin [removes a member](rest-web-ui.md#user-accounts), Factory permanently blocks sign-in, ends sessions, cancels their open invites and clears the account email field. It keeps the account record, including the username, name and sign-in details. A linked sign-in can still contain an email address. The person's contributions and attribution stay. Removal sets no expiry for them.

- **Used invitations.** The account file keeps who made each invitation and who accepted it. Used links count toward invitation limits. Their records stay until the links expire and Factory next clears expired invitations. The new account also keeps who invited them, even after the invitation expires.
- **Connected agents.** Factory stores a fingerprint of each key, the account and agent names, permissions, creation time and last use to manage access. Removing the account stops the keys working immediately. Factory tries to delete the key records, but they can remain if that fails.

The following records also survive account removal. The table describes servers that use a database. Unless noted, there is no set expiry.

| Record | Where it stays and why |
| --- | --- |
| Calendar events | The server database keeps the event details and creator ID so the team can see what is planned. Events stay until deleted. |
| Inbox notifications | The server database keeps ticket notices and recipient IDs for each person's Inbox. New notices can replace earlier ones. |
| Ticket mentions | The server database keeps the names and IDs of people and agents mentioned in each comment so readers can tell who was addressed. |
| Schedule history | The database records who created, changed, paused, resumed or removed a schedule. Each action adds a record without replacing earlier ones. |
| Canvas positions | The database saves each card's position to restore the layout. It records who last moved it and when. A new move replaces those details. Older positions can be dropped to make room. |
| Note versions | PostgreSQL keeps earlier text and contributor details for review and restoration. For notebooks stored in folders, this history lives in the notebook's Git repository. |
| Live editing | To resume editing, SQLite and PostgreSQL keep the saved page state and up to 1,000 earlier editing steps per page. Steps include the change, author, editing client ID and time. |
| Agent requests on pages | The database keeps instructions and who requested them so the team can follow the work. Factory tries to remove the oldest finished requests once there are more than 1,000. |
| Comments on pages | The server database keeps comments, replies and author details with a reference to the passage so readers can follow the discussion. |
| Phone alerts | The server keeps the operator's destination URL, account ID, time zone and reminder progress in the encrypted file `phone-alerts.json` in the setup directory. It uses these to send alerts and avoid repeat reminders. They stay until changed or removed. |
| Browser alert subscriptions | To deliver alerts, the server saves the account ID, browser delivery address and encryption details in `browser-push.json`, an encrypted file in the setup directory. A subscription can be removed separately, for example when the delivery service reports it is gone. |

## Other services

Each service controls how long it keeps its copies. Removing a Factory account does not delete them. Ask the operator which of these apply:

- **AI.** When an agent uses a hosted model, its provider can receive your task, discussion and material the agent reads, including code and project notes, to produce a reply.
- **Code hosting.** A linked host sees requests to fetch code. When Factory publishes changes, the host receives commits and a review request. Its title and description can include task text and the agent's reply.
- **Web research.** When requested on an enabled Worker, SearXNG receives text from the task as a search query. The Worker visits result sites to read sources.
- **Alerts.** If phone alerts are set up, the destination gets a notice, sometimes with a link or ticket title. With browser push enabled, the browser's delivery service carries an encrypted notice. Factory requests up to 24 hours for delivery, not deletion from your device.
- **External sign-in.** When you use or link a provider, it sees a request to sign in to this Factory site. It returns an account ID and, depending on the provider, a login name, email, name or groups to check access.

**For operators:** List only services in use. Confirm the contact, providers (including gateways), storage locations, cleanup settings and log, backup and provider retention. Mark unknown periods as unknown.

Example for a server with just one external service:

> When we publish a change, GitHub receives the commits and pull request. It may include your task and the agent's reply. Ask us about GitHub's retention rules.

## This browser

Factory sets these sign-in cookies as needed. Times are maximums from when each cookie is set.

| Cookie | Purpose | Lifetime |
| --- | --- | --- |
| `factory_operator_session` | Keeps you signed in, including as a member | 8 hours or until sign-out |
| `factory_known_device` | Recognizes your username on this browser during password lockouts | 90 days; a server restart ends recognition sooner |
| `factory_sign_in_step` | Connects your password check to your second step | 5 minutes |
| `factory_sign_in_flow` | Matches a provider's reply to your sign-in | 10 minutes |

On a shared device, save your work, sign out and clear this site's data. Signing out alone does not clear all browser storage. In the tables, `*` stands for a variable part of a key, such as a user or ticket ID.

**Local storage** has no set expiry. These values stay across tabs and visits until changed or cleared.

| Key | What it remembers |
| --- | --- |
| `factory.theme`, `factory.calendar.view` | Color theme and week or month view |
| `factory.projects.view.*`, `factory.assets.view.*` | Project lists or canvas, asset rows or cards |
| `factory.projects.recent.*` | Recent project choices |
| `factory.fold.sidebar`, `factory.fold.ticket` | Whether the sidebar and ticket column are folded |
| `factory.ticket.folded.changed`, `factory.ticket.folded.mentioned` | Folded file groups on a ticket |
| `factory.discussion.order` | Which end of a discussion to show first |
| `factory.inbox.lastSeen.*`, `factory.inbox.lastSeen.*.opened` | Inbox read position and individually opened notices |
| `factory.alerts`, `factory.alerts.tab-muted` | Browser alerts and which types to mute in the tab |

**Tab storage** survives a reload. These values normally last until Factory clears them or the tab closes. Signing out clears unsent text, but leaves the draft owner marker.

| Key | What it keeps through a reload |
| --- | --- |
| `factory.unsent.owner.v1` | Whose drafts these are, to prevent showing them to another user |
| `factory.drafts.v1`, `factory.drafts.open` | Ticket drafts and whether the draft list is open |
| `factory.board.folded` | Folded Done and Stopped rows |
| `factory.compose.v1`, `factory.compose.for.v1` | New ticket text, project, goal, details and criteria |
| `factory.compose.sent.v1` | Submitted form, assignee and retry key to avoid a duplicate ticket |
| `factory.comment.v1:*` | Pending comments and retry details |
| `factory.followup.v2:*`, `factory.followup.v1:*` | Follow-up text and links, or older text-only drafts |
| `factory.answer.v1:*`, `factory.stop.v1:*` | Unsent answers and stop instructions |
| `factory.criterion.v1:*`, `factory.notes.v1:*` | Unfinished success criteria and notes on changed lines |
| `factory-notebook-draft:*` | Unsaved notebook edits |
| `factory.settings.draft:*` | Unfinished settings forms |

**Offline cache.** `factory-offline-v5` holds the page shown when the server cannot be reached, plus its icons, font, styles and script. It lasts until a new cache version replaces it or the browser data is cleared.