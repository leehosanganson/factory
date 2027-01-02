# Following an issue after intake

Status: planned. Last checked: 2 January 2027.

Existing intake and observation paths are in [REST client](../reference/rest-client.md), [issue poller](../reference/issue-poller.md), [GitHub webhook](../reference/github-issue-webhook.md), [intake ownership](../reference/intake-owner.md), and [local work queue](../reference/work.md).

## Open contract before automating follow-up

Before triggering follow-up work automatically on source-issue changes after admission, specify:

- Which issue updates trigger follow-up work.
- How a human pauses or stops follow-up work.
- How to reuse an existing pull request without repeating an uncertain provider write.

Required invariants: retain versioned observation evidence, treat all issue content as untrusted input, and never treat issue closure as authorization to merge or discard work.
