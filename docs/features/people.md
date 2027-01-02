# People

One operator (admin) manages the web app. [Setup-directory](../reference/web-accounts.md) members are submitters (`tm-<username>`), never operators.

## Access

| Who | Access |
| --- | --- |
| Signed-in people | Public names, agents, permitted projects and tickets, own [connections](../guides/connected-agents.md), [notifications](../guides/phone.md) |
| Operator | Settings, schedules, Activity, [agents](agents.md), project access, team settings, accounts and all invites. Not automatic access to [private ticket text](../reference/web-proxy.md) |
| Admin and member concerned | Member's sign-in email. Factory sends no email or verification and never links by email |
| Account holder | Change own displayed name, not username. Configured submitters keep configured names |

## Members

| Admin action | Effect |
| --- | --- |
| Add with name and username or email | Email generates an unrelated username. Pass the one-time display of the [starting password](sign-in.md) on privately |
| Reset password | New starting password, sessions ended. Turn on disabled accounts first. [Two-step reset](sign-in.md#two-step-sign-in) is separate |
| Turn off | Ends sessions; blocks password and linked sign-in, agent keys and invites they made |
| Turn on | Restores keys and unexpired unused invites, not sessions |
| Remove | Permanent. Ends sessions, cancels invites, clears sign-in email. Identity, username and history stay reserved; linked accounts may retain emails |

## Invites from members

| Rule | Limit |
| --- | --- |
| Admin with account | 1–14 days, default 7. Without account: list and revoke only |
| Members can invite | Off by default (`403 forbidden`). When enabled, members with accounts can create, list and revoke only their own links, including after linked sign-in |
| Per member | 5 pending, 1–7 days |
| Server | 50 pending; 200 unexpired including used and revoked admin links (`409 invite_limit`). Revoked member links disappear immediately |

- Disabling member invites permanently cancels all open member links.
- Send the link privately from a [shared address](compose-local-control-plane.md#share-factory-with-others). Anyone with it can see team, inviter and invite names and join once by password or [provider](../guides/team-sign-in.md). No two-step enrollment on joining.
- Accepting replaces the browser session. Invalid input leaves the invite usable; invalid links reveal no names (`404 invite_invalid`). See [account limits](../reference/web-accounts.md).

## Who acts next

| Ticket | Waiting for |
| --- | --- |
| Todo | Owner, if assigned |
| Question | Submitter or owner |
| Review or failure | Owner, otherwise submitter. Others' failures can appear under Done on the Board but still need attention in This week |
| Delivery problem or possible secret | Whoever can retry, check GitHub or authorize sending now |
| Queued, running, done or stopped | No person |
