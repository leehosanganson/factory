# Install the web app

Use a [shared Factory address](../features/compose-local-control-plane.md#share-factory-with-others) with HTTPS and a certificate the phone trusts. Loopback addresses such as `localhost` point to the phone itself.

1. Open `https://<host>/ui/` on the phone. The computer's Notifications page offers a QR code containing this address, not credentials.
2. Use the browser's install prompt if available. On iPhone or iPad choose **Share → Add to Home Screen** and launch from there; Safari requires this for alerts.
3. Sign in. Factory has no offline mode. The service worker covers `/ui/`, not the bare host, and caches the connection-error page and assets, not application pages or API replies.

## Notifications on your phone

1. Open **Inbox → Notification settings** on the phone. Turn on browser notifications and grant permission. If blocked, change the site's browser permission.
2. Send a test. For alerts with the tab closed, check push support and server configuration below. Without push, keep a Factory tab open; a hidden tab can report changes to your tickets.
3. To unsubscribe that browser, turn off notifications there.

| Delivery | Rules |
| --- | --- |
| Browser push | Operators and submitters, 10 browsers per person (oldest replaced), 500 subscriptions total. Requires setup directory and model key; subscriptions and push signing key encrypted. Skip a message after 3 failures |
| Push network | The server must reach `fcm.googleapis.com`, `*.push.services.mozilla.com`, `*.push.apple.com` or `*.notify.windows.com` over HTTPS, depending on the browser. Other push addresses are refused |
| External service | Operator only. One encrypted link per Controller, for the saving operator's Inbox. Replacing it changes the destination for everyone. Requires setup directory and model key |
| Coverage | New results, failures, cancellations, questions, assignments and comments, not operator recovery or old notices from before subscribing. External alerts catch up after restart from the latest 100 notices |

## External service without browser push

1. Open phone settings on a computer. Choose Slack, Discord or ntfy. Keep webhook and topic links private. Anyone with an ntfy link can read the messages.
2. Paste the Slack incoming webhook or Discord channel webhook, or choose public ntfy.sh or your own ntfy server. For a private server enter just the scheme and host. Prefer HTTPS: HTTP exposes alerts and links. The phone must reach that network.
3. Save and send a test. For ntfy, subscribe in the [ntfy app](https://ntfy.sh) using the generated topic QR code or link. Unlike the Factory address QR, this code is secret. Save it before closing; the server never returns it. To recover access, replace the link.
4. Check the test message and destination. Alerts use the Factory address at setup, with no return link for loopback addresses.

| Destination | Information shared |
| --- | --- |
| Public ntfy.sh | Generic messages, front page only. Applies to ntfy.sh and subdomains regardless of case, port or trailing dots, and to non-ASCII hosts |
| Slack, Discord, other ntfy | Ticket titles, notebook names and potentially direct review links, even after review. No question text or comment body. Dated reminders include note text |
| IP or alias for ntfy.sh | Treated as private: names and note text may leak. Do not use |

## Phone reminders for dated notes

Automatic with an external alert link, not browser push. Mark a line in a ready notebook `@2026-12-18` or `@2026-12-18 14:30`.

| Rule | Value |
| --- | --- |
| Due | Today only, unchecked, 08:00 unless timed. Saving browser's zone, UTC if unknown or absent; resave to change |
| Checks | Every 15 minutes or next due time if sooner. Late additions count today. Unavailable notebook: retry in a minute |
| Limits | 20 reminders/day from up to 20 notebooks. Skip after 3 failures |
| Private destinations | Up to 120 characters of line text, notebook title up to 60, page link when possible |
| Repeats | Same notebook, page, text and day count once across restart or link changes. Moving within page or changing time does not resend; editing text can. Turning off clears history |
