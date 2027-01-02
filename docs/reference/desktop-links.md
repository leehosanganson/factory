# Desktop links

Links that open a server or an invitation in [Factory Desktop](../features/desktop-client.md). The deb package and the macOS app register the `factory` scheme; the AppImage does not.

| Link | Effect |
| --- | --- |
| `https://factory.example.com/ui/invite#<token>` | The normal invitation link. Paste it into the app's address field |
| `factory://open?server=https%3A%2F%2Ffactory.example.com` | Asks you to confirm the server, then opens its dashboard |
| `factory://invite?server=https%3A%2F%2Ffactory.example.com#<token>` | Asks you to confirm the server, also a saved one, then opens the invitation |

| Part | Rule |
| --- | --- |
| `server` | HTTPS origin without credentials, path or query. It may be percent-encoded |
| `<token>` | The 43 characters after `#` in the original invitation |

- **Treat an invitation link as a secret, and check host and port before you confirm.** The page sends the token to the server you confirm.
- On Linux, a `factory://` link becomes a process argument, which other users of the computer may see. Paste the web link to avoid that.
- The app does not store the link. A newer link replaces one that waits for confirmation.
- If the invitation page does not load, open the original link again. **Retry** opens the dashboard instead.
