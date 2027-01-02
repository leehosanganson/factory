# GitHub issue webhook

The REST control plane optionally accepts one GitHub `issues` webhook event at the exact route `POST /v1/webhooks/github/issues`. It only admits the `labeled` action when the open non-PR issue is from a configured source repository (ignoring case), the event's label is the exact configured trigger label, and the issue's current labels also include that exact name. Other valid but ineligible events are acknowledged as ignored. The adapter validates the event and maps its source repository to an operator-configured existing Factory repository alias and an enabled existing Factory principal ID. Authentication for delivery uses GitHub's `X-Hub-Signature-256` HMAC over the exact raw request bytes, independently from the Factory bearer-token identities; no event-supplied principal or owner is trusted.

Webhook delivery requires PostgreSQL persistence; memory and SQLite server configurations are rejected. The source/label pair must be registered as `webhook` with `factory intake-owner register` before the server starts. The configured `github_webhook.owner_generations` must match the registry generation; every admission verifies and locks the current owner in the same PostgreSQL transaction as Thread/Job admission. See [GitHub issue intake ownership](intake-owner.md). The store atomically persists the Thread, its initial queued Job, membership, Thread idempotency key, one queued history event, stable GitHub delivery ID, and SHA-256 digest of the signed body. With access, exact delivery retries replay the same retained Thread+Job; reuse of a delivery ID with a different body returns a sanitized conflict. Only the digest is retained, not the raw webhook body, HMAC signature, or signing secret. Issue text is framed and escaped as untrusted task context and is subject to the configured request/task bounds. The Thread is owned by the principal mapped to that source in server configuration. The webhook only admits work; the existing workers execute the same canonical Job lifecycle. A delivery is refused with `409 owner_no_access`, and nothing is made, when the configured owner cannot open the destination or a project connected to the source. This also applies to retries. GitHub shows this answer beside the delivery, where the operator can deliver it again.

Configuration is strict server JSON. `github_webhook` is optional; when set it requires an absolute private `secret_file` with at least 32 bytes, a nonempty exact `trigger_label`, and equal `sources` and `owners` maps. Each `sources` key is a GitHub `owner/repository` (case-insensitive across all three maps) and maps to an existing `repositories` alias. The corresponding `owners` value must be the ID of an enabled Factory principal. For example:

```json
{
  "github_webhook": {
    "secret_file": "/run/secrets/factory-github-webhook",
    "trigger_label": "factory:ready",
    "sources": {
      "acme/issues": "widget"
    },
    "owners": {
      "acme/issues": "issue-owner"
    },
    "owner_generations": {
      "acme/issues": 1
    }
  }
}
```

The secret file must be an owner-readable regular file owned by the effective service user and inaccessible to group/others. Set `persistence.backend` to `postgres`; configured storage fails closed if unavailable. Use `factory server doctor` to check the configured secret file locally. Rotation requires server restart.

The webhook and `factory issue-poller` share the PostgreSQL source/label ownership registry. A transfer requires an explicit operator statement that the old adapter is stopped and its source-side effects are reconciled. This statement is not machine proof and cannot establish GitHub-side quiescence. Different databases and old/nonparticipating binaries are outside the protocol; stop old binaries before migration. The webhook does not scan issues, mutate labels/issues, synchronize issue lifecycle, execute jobs itself, create a second queue, or implement assignment, scheduling, replay commands, or automatic worker control. Work remains an ordinary Thread with one queued Job in the existing REST job and worker lifecycle. Current behavior is narrower than future architecture described in the roadmap.

The HTTP endpoint only responds through the REST server and has no bearer auth; deploy it behind GitHub's TLS delivery endpoint and suitable network controls. The local service and configured execution processes are not a security sandbox. Issue and repository content remain untrusted input.

A new delivery for an issue that already has a ticket or a retained standalone issue dispatch returns `202` with `status: ignored`. It does not queue work. The ticket records the source repository and issue number so the GitHub picker can open it. It does not reserve the configured destination name. You can connect the source on the dashboard after a restart. Upgrades link the earliest ticket when older adapters created several; no history is deleted.

A webhook-admitted job records only the issue number, not the source repository, so its pull request does not name the source issue. Jobs the issue poller admits do name it; see [the pull request body](../features/rest-worker.md).
