# Server sign-in configuration

The `web_ui` block of the [server configuration](server-config.md): the web app and how people sign in. [Sign-in](../features/sign-in.md), [People](../features/people.md) and [Web accounts](web-accounts.md) cover use, roles and account limits.

## Example

```json
"web_ui": {
  "enabled": true,
  "operator_id": "factory-operator",
  "setup_directory": "/var/lib/factory/state/setup",
  "model_key_secret_file": "/var/lib/factory/secrets/model-key-secret",
  "sign_in_providers": {
    "github": {
      "client_id": "<client ID>",
      "client_secret_file": "/var/lib/factory/secrets/github-client-secret"
    }
  }
}
```

## Settings

| Setting | Rule |
| --- | --- |
| `enabled` | Required in the block. |
| `operator_id` | Required when enabled. An enabled operator from `principals`. |
| `setup_directory` | Absolute private folder. Turns on setup in the browser. Not together with `password_file`. |
| `password_file` | A [secret file](server-config.md#secret-files) that maps usernames to enabled principals. Restart after you change it. Browser sign-in with a token is then off. API tokens still work. |
| `model_key_secret_file` | Secret that encrypts model keys and two-step sign-in secrets. Needs `setup_directory` and must lie outside it. |
| `sign_in_providers` | `google`, `github` and `oidc`. Needs `setup_directory`. |
| `local_read_only_preview` | Opens `/ui/preview` **without sign-in**: IDs and states of up to 25 tickets and 25 jobs of all users. Needs a literal loopback `listen_address`, such as `127.0.0.1:8080`. Do not tunnel or proxy it to another machine. Answers 503 once a project is limited to some people. |

The session cookie is `Secure`: serve the web app over HTTPS when it is not on loopback. A principal has at most 10 sessions at once.

## Sign-in providers

| Setting | Providers | Rule |
| --- | --- | --- |
| `client_id` | all | At most 256 characters. |
| `client_secret_file` | all | Absolute, outside `setup_directory`. |
| `name` | `oidc` | The button's name, at most 128 bytes. |
| `issuer` | `oidc` | Address of the provider, at most 512 bytes. |

`factory server doctor` checks the Google and GitHub secret files, but **not the OIDC secret file**. A fault there shows only at start or sign-in.

## Setup directory

| File | Holds |
| --- | --- |
| `web-passwords.json` | Password hashes |
| `model-keys.json` | Encrypted model keys |
| `github-token.json` | The GitHub connection |
| `phone-alerts.json`, `browser-push.json` | Notification settings and keys |
| `projects.json`, `git-projects.json` | Connected projects |
| `harness-settings.json` | Agent settings |
| `files/` | Files, when there is no [`file_store`](server-storage.md#files) |

Back up this folder and the model key secret together, and keep the copy private. Without the secret, the stored model keys and two-step sign-in secrets cannot be read.
