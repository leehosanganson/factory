# Experimental A2A Pi adapter

An experiment: the Worker talks to Pi over the A2A protocol on loopback. Use `pi` unless you test this. Set [adapter](agent-adapters.md) to `a2a-pi` with an absolute Pi executable, repository allowlist and no arguments. Normal [Worker limits](worker-config.md) and [checks](project-checks.md) apply.

| Boundary | Rule |
| --- | --- |
| Protocol | [A2A 1.0](https://a2a-protocol.org/v1.0.0/specification/) JSON-RPC, not 0.3. Local prototype only; no external service or conformance guarantee |
| Endpoint | One ephemeral loopback listener per execution, one native invocation. Random bearer covers discovery and requests, never passed to Pi. Does not isolate hostile same-user processes |
| Data | 1 MiB incoming body; bounded sanitized reply; oversized artifact rejected. Worker controls paths, process, credentials and sessions |
| Failure | Generic native error except missing session before start: retry once without session in same workspace. Request failure cancels without replay; shutdown waits for Pi and can hang |
| Continuation | Ticket sessions, no durable A2A recovery. [Steering](live-steer.md) stops Pi before another bridge resumes it |
| Status | Controller assignment and job state prevail. No workflow stages, tool telemetry or live presence. Completion grants no review, publication, CI or merge approval |

To roll back, drain and stop the Worker, restore `adapter: "pi"` and restart. Preserve retained state.
