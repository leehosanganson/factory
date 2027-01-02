# Server publishing configuration

The `provider` block publishes each finished job as a pull request on GitHub or a merge request on GitLab. `github_webhook` starts work from a label on a GitHub issue. Both are blocks of the [server configuration](server-config.md), for the repositories listed there.

## Provider

```json
"provider": {
  "backend": "github",
  "token_file": "/var/lib/factory/secrets/provider-token",
  "base_branch": "main",
  "repositories": {"widget": "example-org/widget"}
}
```

| Setting | Rule |
| --- | --- |
| `backend` | `github` or `gitlab`. |
| `token_file` | A [secret file](server-config.md#secret-files). Read at start: restart after you change it. |
| `base_branch` | The branch to publish against. |
| `repositories` | Must name every alias. GitLab paths have 2 to 20 parts. |
| `base_url` | GitLab only. Default `https://gitlab.com`. An HTTPS origin without a path. |
| `ca_file` | GitLab only. At most 1 MiB and writable only by its owner. A symbolic link must lead to a file of root. |

| Backend | Token |
| --- | --- |
| GitHub | Contents and pull requests: read and write, for these repositories only. |
| GitLab | Project or group token, role Developer or Maintainer, scopes `api` and `write_repository`. |

- With a provider, a job succeeds only when its pull request or merge request exists.
- Factory pushes branches named `factory/job/*`. On GitLab, allow them for the token's role if a protected branch rule covers them. Starting a job never merges one.
- If the answer to a write is lost, the job fails and keeps its workspace. Factory does not retry: [check what was published](../guides/interrupted-work.md#check-what-was-published) first, or you can get a second pull request.
- Never put a token in a repository's remote URL: Factory refuses to push there.
- The server does not start when it runs workers and cannot reach the provider within 5 seconds.
- With GitLab, projects connected through GitHub in the web app are not offered.

## GitHub webhook

Needs PostgreSQL. [GitHub issue webhook](github-issue-webhook.md) has the setup steps.

| Setting | Rule |
| --- | --- |
| `secret_file` | A secret file of 32 to 4,096 bytes. |
| `trigger_label` | Exact label, 1 to 100 bytes. |
| `sources` | GitHub repository to alias. |
| `owners` | GitHub repository to the enabled principal that owns the jobs. |
| `owner_generations` | GitHub repository to its [intake owner](intake-owner.md) generation, 1 or more. |

The three maps need the same repositories. Case is ignored, so two names that differ only in case are refused. The server does not start when the intake owner is missing, is another system or has a different generation.

GitHub sends to `POST /v1/webhooks/github/issues`. Factory checks the signature of the raw body and acts only on `issues` events with the action `labeled`.
