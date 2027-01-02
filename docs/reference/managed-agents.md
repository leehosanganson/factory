# Managed agents

Admins use [`/v1/harness`](../openapi/rest-api-v1.json). A Worker's own agent represents a [profile](agent-adapters.md), possibly on several computers. A created agent belongs to one computer and setup.

## Assignment

| `agent` | Behavior |
| --- | --- |
| Named | Unknown name: 400. Wait for matching ready Worker, never local server execution |
| Omitted | Follow-up inherits last explicit choice unless removed. Empty string clears. Otherwise first ready claimant; preference claude, codex, opencode, gemini, pi, then sorted names |
| Visibility | Owner dashboard gets requested agent; actual recorded agent requires PostgreSQL remote claim. Signed-in list gives readiness and known model, service and isolation, not Worker identity, keys or failure reason |

## Admin changes

| Action | Constraint |
| --- | --- |
| `create` | ≤16 created agents total. Connected Worker setup, program default only; no Docker, OpenCode or Gemini (require model). Shares setup, separate conversations. Private homes may ignore owner defaults |
| `move` | Created only. Supply settings revision; stale: 409. Requires `Factory-Agent-Sessions: 1`. Update Worker and helper. Existing claims retain setup and original provider eligibility. New work waits for successful check. Former IDs carry agents |
| `name` | Immutable ID. Optional single-line `role` ≤80 characters and `instructions` ≤4000 plain characters; changing texts requires `profile_revision` (409 on conflict) |
| `remove` | Current run finishes. Waiting jobs and schedules need reassignment. Removed originals do not reappear automatically |

Moves start new sessions even on return. Same computer retains files; elsewhere [GitHub review or fresh start](publishing.md#continuation) may be needed. Fresh moved sessions get newest accessible history within 1 MiB prompt. Excludes comments by people who lost access; multiple projects require common group and shared audience. Claim retries recheck access without later replies.

## Trying another model

| Setting | Effect |
| --- | --- |
| `web_ui.model_key_secret_file` | Absolute outside setup directory, private random token ≥32 characters. Preserve with setup: AES-256-GCM protects model-keys.json; unreadable saved keys prevent startup |
| Saved key | Operator sets original agent key. Browser gets presence and time only; selected key travels to Worker in report response and claims. [Secure transport](worker-keys.md) essential |
| `settings` and `in_use` | Latest choice vs last tested confirmed model. Running jobs retain original. Save without provider/model to test program default. Save previous pair without key to revert without testing; validate blocks new work pending test |
| Key removal or replacement | Invalidates affected model; other users of same saved key require retest. Passing restores confirmed choices only |
| Readiness | Per Worker, report within 15s. Boot clears previous checks. Failed run or restart forces retest. Silent reports expire at 10 minutes. Beyond 100 Workers: 503, no jobs |
| Transient failure | Timeout, unreachable, quota or unknown: 12 retries from 30s to 1h intervals. Other ready Workers continue. Old peers map quota to service/unknown |
| Persistent failure | Missing/rejected credentials, unknown provider/model or exhausted retries: operator retest and confirm. Returning Workers may recheck retained confirmation; Controller restart loses waiting state |

## What an agent is told

Everyone signed in can read role and instructions. If either exists, new jobs and replies receive both and the name before notes and task. No change to tools or existing runs. Older Workers omit texts; newer Workers retry rejected capabilities after 10 minutes.

Before downgrade **back up Controller settings**. Older Controllers may reject files over 64 KiB and drop agent texts, computer names, pauses, agents without saved models and `in_use` on save. Retest newest selection.
