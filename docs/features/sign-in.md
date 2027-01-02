# Sign-in

Use HTTPS. A [web session](../reference/web-proxy.md) does not replace API or Worker authentication.

## Passwords

| Account | Sign-in and changes |
| --- | --- |
| [Setup directory](../reference/web-accounts.md) | Username or case-insensitive email. Change your password under Account with the current password. Bootstrap files do not change or reset it |
| [Member](people.md) with starting password | Must replace it first (`403 password_change_required`). For 10 minutes after using it, the same session on the same Controller can omit it once. After restart enter it again |
| Strict password file | Username only. Replace the verifier and restart |
| API token | Submitter or operator token, only without a setup-directory account and without a password file. Otherwise refused in the browser |
| [Linked sign-in](../guides/team-sign-in.md) without password | Ask the operator for a starting password before managing links or two-step sign-in |

## Two-step sign-in

Optional for setup-directory password accounts. Applies to linked sign-ins too.

| Action | Required |
| --- | --- |
| Enable under Account | `web_ui.model_key_secret_file`, password and first authenticator code. Finish on the same Controller within 10 minutes |
| Sign in | After the first step, use an app or recovery code within 5 minutes. Start again after 5 wrong codes |
| App code | 6 digits every 30 seconds; current or adjacent step, newer than last used |
| Recovery | Save all 10 single-use codes privately when shown. A current app code replaces the set |
| Disable | Password plus app or recovery code |
| Reset a member | Operator only. Deletes recovery codes and ends sessions; password alone works again |

- Losing or replacing the model key breaks app codes. Use a recovery code to sign in and disable two-step sign-in.
- Operator locked out without recovery codes: stop Factory, back up `web-passwords.json` privately, remove only the operator's `totp` field and restart.
- See [attempt limits](../reference/web-accounts.md#sign-in-limits).

## Dashboard sessions

| Limit | Effect |
| --- | --- |
| 8 hours from sign-in | Secure, HttpOnly, SameSite=Strict cookie. Restoring a backup less than 8 hours old can revive signed-out sessions for holders of old cookies |
| 10 per principal | Replaces oldest across methods |
| 1,000 total | Refuses sign-in without a replacement slot |
| SQLite or PostgreSQL | Survive restart. Shared database shares sign-outs. On storage failure (`503`), retry even sign-out |
| Memory or local sign-in off | Restart ends sessions. Pending enrollments, codes awaiting verification and provider flows never survive restart |

Password and two-step changes end other sessions. Reset, disabling, removal, role or principal changes and credential replacement invalidate affected sessions. Tabs can reload; [drafts and unsaved edits](board.md#drafts) may be lost.

## End all sign-ins

For PostgreSQL use `psql` with write access. For SQLite stop Factory, open `persistence.path` with `sqlite3` as its owner and restart after the deletion. For memory just restart.

```sql
DELETE FROM factory_dashboard_sessions;
```

Everyone must sign in again. Rotate leaked credentials separately.
