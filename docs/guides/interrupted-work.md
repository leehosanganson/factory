# Interrupted work

What to do with a job that was running when the server or its worker stopped. Queued jobs go on by themselves with SQLite or PostgreSQL. With memory storage all jobs are lost.

Factory never runs an interrupted job again by itself, because the agent may already have changed or published something. The job stays `running`, and `recovery_needed` in [`GET /v1/operations`](../reference/server-health.md#operations) counts it.

**Keep the job and its workspace, and do not send the same task with a new key, until you know what was published.** You can get a second pull request.

## Look at the job

You need an operator's token, set up for the [REST client](../reference/rest-client.md).

```sh
factory rest get <job-id>
factory rest history <job-id>
factory rest provider-recovery <job-id>
```

In the web app, an admin finds these jobs in **Settings › Activity › Interrupted runs**.

## Nothing was published

Without a recorded attempt to publish, close the job by hand:

```sh
factory rest disposition --confirm failed <job-id>
```

Use `canceled` instead of `failed` if you no longer want the work. In the web app, this is **Mark as failed** or **Mark as stopped**. The route answers 200, or 409 `reconciliation_not_allowed` when the job is not interrupted or Factory recorded an attempt to publish.

## Check what was published

With a recorded attempt, look for the pull request or merge request on the provider. Factory can also look:

```sh
factory rest reconcile <job-id>
```

This only reads. It needs a server that runs workers, has the provider configured and still has the job's workspace. It works for an interrupted job and for a `failed` one.

| Answer | Meaning |
| --- | --- |
| 409 `reconciliation_not_allowed` | The normal answer, **also when a match was found**. Look in the history for `provider_observed`: it records exactly one open request with the same branch, commit and base. |
| 409 `reconciliation_unavailable` | This server cannot look: it runs no workers or has no provider. |

The job keeps its status in every case. A match does not prove that the change is complete or correct: review it on the provider.

## Do the work again

Choose **Start again** in the ticket, or send a follow-up. That adds a new run, which **waits in the queue until you close the old one** by hand, as above. A job with a recorded attempt to publish cannot be closed: continue in a new ticket.

## Keep the workspace

Factory deletes workspaces of successful jobs after 24 hours and keeps all others. They are not in a database backup: see [Server storage](../reference/server-storage.md#workspaces) for their place. Delete one only after you have checked it for work that was not published.
