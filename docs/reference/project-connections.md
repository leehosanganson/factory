# Project connections

The operator manages code sources and project checks. Decide [who can open a project](../guides/server-install.md#limiting-who-can-open-a-project) before connecting it: Factory uses shared credentials, not each reader's permissions on the host.

| Source | Result |
| --- | --- |
| Connected GitHub repository | Worker publishes branch and pull request using the shared token |
| GitLab publisher (`provider.backend: gitlab`) | Merge request. Configure on the server, not in the GitHub settings |
| Public Git link | Changed files as a [download](../features/review.md#downloads), not a pull request |
| Projects folder | Separate work copy, applied locally on approval |

## GitHub

| [HTTP API](../openapi/rest-api-v1.json) | Access and effects |
| --- | --- |
| `/v1/github`, `/v1/git/projects`, `/v1/intake` | Operator web session through [web proxy](web-proxy.md) only; other callers including bearer tokens get `404` |
| Connection available | Setup directory and model key, remote Worker API enabled, in-process workers disabled. Check `available` before use; `503 github_unavailable` means support unavailable |
| Token | Factory verifies with GitHub and stores it encrypted in `github-token.json`. Protect and back up the setup directory and separate model key. Status includes login and last four characters, not the token |
| Commit identity | Account display name or login, `<id>+<login>@users.noreply.github.com` |
| Add project | `owner/repo` or GitHub URL, optional `.git`. Requires read and push. Lowercase repository name, suffix `-2`, `-3` etc. for collisions. Recorded in `projects.json`; no restart |
| Remove project | Removes registration, not existing clones. Imported tickets retain the alias for their source |
| Disconnect | Forgets token; projects remain unavailable until reconnection. Both disconnection and removal cancel affected queued requests, not running work |

Grant access only to selected repositories. Save the token privately when GitHub shows it. Anyone with the required Factory project access can see private code and [GitHub issues](../guides/github-issues.md).

| Fine-grained token | Suggested by Factory |
| --- | --- |
| Expiry | 90 days |
| Contents, Issues, Pull requests | Read and write |
| Workflows | Off. Grant write only if agents should edit `.github/workflows/` |

See [GitHub projects](../features/rest-worker.md#github-projects) for additional check permissions.

## Public Git links

| Rule | Value |
| --- | --- |
| Availability | Requires GitHub project support, not a personal GitHub login for cloning |
| URL | Public HTTPS, port 443 only, no credentials, query or fragment. Duplicate with or without `.git` refused |
| Registry | 20 links in private `git-projects.json` in the setup directory |
| Clone | Default branch, no credentials or tags; requests omission of historical file contents |

## Projects folder

The operator checks the path and rejected folders under Settings → Code. Fix missing Git tracking, names, size, availability or detected secrets before use.

| Action | Effect |
| --- | --- |
| Run | Work stays separate on `factory/<first eight job ID characters>` until applied |
| [Approve](../features/review.md#approval) | Latest successful outstanding change, **even unchecked**, including after an answer-only, failed or stopped follow-up. A newer change replaces it. An undone change can be offered again after an answer |
| Pending work, question or unresolved interruption | Wait before applying |
| Different open branch | First approval changes nothing. Check the open branch and original branch or commit. Confirming applies only to the displayed branch. Factory never switches branches |
| Conflict | Remains in review |
| Undo | Operator only on the branch where applied. Reverses the change without reopening the ticket |

## Project checks

The operator sets the choice for future work. Saving does not rerun a check. Server or Worker `verification_checks` take precedence; `auto_checks: false` disables automatic discovery.

| Choice | Effect |
| --- | --- |
| Automatic (default) | Project tests and checks. For a website without tests, check pages and local links |
| Website | Check pages and local links |
| I'll check it myself | No optional checks. Human review required |
| No file changes | Skip automatic and website checks, not required checks. An answer does not replace the previous change's check status |

A missing program or outdated Go can be a setup failure rather than a test failure. Check the affected machine in Compute. A later confirming check there clears the warning for that environment only.
