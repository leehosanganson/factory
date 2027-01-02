# Sign in with Google or GitHub

Use HTTPS and [setup-directory accounts](../reference/web-accounts.md). Back up the private account file before enabling providers. Keep a working admin password.

## Register the callback

Register `https://<host>/ui/sign-in/<provider>/callback` for each exact Factory host. Reject unknown Host headers at the proxy.

| Provider | Registration | Identity |
| --- | --- | --- |
| `google` | Web application, authorized redirect URI, `openid email` | Google `sub`, verified email required |
| `github` | OAuth App, authorization callback URL, no scopes | Numeric user ID, public profile only; token discarded |
| `oidc` | Confidential OpenID Connect client | Exact issuer and stable `sub`, never name or email |

## Team sign-in with Authentik

1. Create an application with an OAuth2/OpenID provider, slug `factory`, authorization code flow and confidential client. Restrict access to intended users.
2. Set a strict redirect URI such as `https://factory.example.com/ui/sign-in/oidc/callback`. Choose an RSA signing key, per-application issuer and stable user ID subject.
3. Enable `openid`, `profile` and `email`. Include claims in the ID token, including `groups` for group restrictions. Multiple audiences require the client ID in `azp`.

## Configure the Controller

1. Put each secret alone without whitespace in a separate private file outside the setup directory (server-owned `0600` or protected root-owned Secret mount).
2. Merge this example into server JSON. Keep only configured providers. Copy the issuer exactly, including its trailing slash.

```json
{
  "web_ui": {
    "setup_directory": "/var/lib/factory/setup",
    "sign_in_providers": {
      "google": {"client_id": "1234-abc.apps.googleusercontent.com", "client_secret_file": "/etc/factory/google-client-secret"},
      "github": {"client_id": "Ov23liExample", "client_secret_file": "/etc/factory/github-client-secret"},
      "oidc": {"name": "Authentik", "issuer": "https://auth.example.com/application/o/factory/", "client_id": "factory", "client_secret_file": "/etc/factory/team-client-secret"}
    }
  }
}
```

3. Restart. Use the same settings on every Controller. Google or GitHub secret errors block startup. An unavailable team service does not block password login.
4. As admin, check **Users → Team settings → Sign-in services**. Connected verifies discovery and a signing key, not login. Check network, issuer, key and credentials on failure. Test again after changes.
5. Save the join rule. On `409 policy_changed`, reload and compare before replacing another admin's changes.
6. Link under **Account** with your password and try a separate browser. An unlinked identity needs an invite unless team enrollment is open. A matching email never grants access.

| Setting | Rule |
| --- | --- |
| `client_id` | 1–256 printable ASCII characters without spaces |
| `issuer` | ≤512 bytes. HTTPS for all endpoints except loopback or localhost; no redirects for discovery, keys or exchange |
| Discovery cache | 5 minutes, 30 seconds on failure |
| Invited (default) | Existing links or open invites only. Always applies to Google and GitHub |
| Everyone | Creates passwordless members, never operators, on first team login |
| Group | Optional, ≤255 bytes. Exact membership required at every team login under either rule. Loss of membership does not disable passwords |

## Links and upgrades

- One identity per provider per account, unique across accounts including removed members. Disabled identities cannot rejoin. Joining by provider creates a passwordless account; see [sign-in](../features/sign-in.md).
- Link and unlink require the account password. Keep the initiating session and credentials unchanged. Unlink ends sessions using that link. If revocation fails (`503`), the link stays. If saving then fails, retry from a password session; the provider may remain blocked.
- Changing issuer or client ID ends team sessions on restart. A missing or mismatched saved service resets admission to invited until saved again; group checks remain. Removed providers end their sessions across the database without deleting links. Inconsistent Controller settings can disable a provider for everyone. Failure to persist removal blocks startup.
- Upgrading from sessions without provider tracking signs everyone out once. See [downgrade precautions](../reference/web-accounts.md#downgrade).
- Flows use single-use state, a Secure HttpOnly Lax cookie, PKCE and OIDC nonce. Restart after 10 minutes or Controller restart. [Sign-in limits](../reference/web-accounts.md#sign-in-limits) apply.
