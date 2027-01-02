# Following an issue after intake

For existing intake paths see the [REST client](../reference/rest-client.md), [poller](../reference/issue-poller.md), [webhook](../reference/github-issue-webhook.md) and [intake ownership](../reference/intake-owner.md). The [local work queue](../reference/work.md) tracks observations and human direction separately.

The open question is how to keep following a changing source issue after admission. Before starting follow-up work automatically, define which updates count, how a person can pause or stop work, and how to reuse a pull request without repeating an uncertain write. Keep versioned evidence, treat issue content as untrusted, and never take issue closure as permission to merge or discard work.
