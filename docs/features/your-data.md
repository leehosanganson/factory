# Your data

**Removing your account ends access. It does not erase your work.** Before sharing something sensitive, ask the person who runs this Factory server what they keep and which services they use. Factory is not made for children.

For a copy, a correction or a removal request, contact your admin outside Factory. If several people administer the server, ask any of them to put you in touch with whoever handles data requests. If you run it yourself, check your storage, backups and service agreements below.

## On this server

- **Your account.** Factory keeps your username, name, email if supplied and sign-in details to identify you and control access. A sign-in lasts up to 8 hours. To limit password guessing, Factory logs failed attempts with a network address or prefix and a coded account identifier. The operator decides how long to keep logs.
- **Your work.** Factory saves tickets, comments, notes, files and run results so the team can work together and see who did what. There is no general expiry for this history on a database-backed server. Workers also keep files to run agents. Cleanup of eligible finished ticket folders on remote Workers defaults to 24 hours after completion. The server's separate work copies of code changes default to 7 days after completion. Operators can change both periods. Cleanup can happen later.
- **Backups.** Operators choose when to make and retire copies for recovery. A [Compose backup](compose-backup-restore.md) can include both accounts and work. Removing a member does not rewrite earlier backups.

When an admin [removes a member](rest-web-ui.md#user-accounts), Factory permanently blocks sign-in, ends sessions, cancels their open invites and clears the account email field. It keeps the account record, including the username, name and sign-in details. A linked sign-in can still contain an email address. The person's contributions and attribution stay. Removal sets no expiry for them.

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

**Local storage** remembers your theme, views, folded panels and discussion order. It also saves recent projects (`factory.projects.recent.*`), Inbox read markers (`factory.inbox.lastSeen.*`) and alert choices (`factory.alerts`, `factory.alerts.tab-muted`). These have no set expiry. Signing out is not the same as clearing site data.

**Tab storage** keeps drafts and pending submissions through reloads, normally until cleared or the tab closes. The browser can also cache the offline page and its supporting files until replaced or cleared. On a shared device, sign out and clear this site's data after saving your work.