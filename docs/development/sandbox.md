# Sandbox implementation boundaries

Keep [Docker sandbox](../reference/docker-sandbox.md) results untrusted even with a pinned image and valid digest.

## Interface

- [Run and RunStoppable](../../internal/sandbox/sandbox.go) own validation and cleanup for all backends. Start consumes snapshot before returning; Wait context expiry stops execution. Stop requests early hand-back; bound it, then Cancel. Cancel and Cleanup must be repeatable. Cleanup failure invalidates result.
- [Docker](../../internal/sandbox/docker.go) streams stdin/stdout, requires clean zero exit, spools bounded result to unlinked file. Idle limit 2 minutes per stalled snapshot write or result stall after first byte; backend run default 30 minutes overridden by Worker. Only printable stderr tail (1 KiB).
- Keep 65532:65532, read-only root, executable nosuid/nodev /work tmpfs, no capabilities or new privileges, private IPC, no daemon logging, mounts, ports, devices or runtime pulls. Require no network or verified internal attempt bridge with IPv6 disabled and inhibit_ipv4. Pass token variables by name, not value in arguments. Keep [gateway admin](../reference/model-gateway.md) separate.
- Signal container, not just CLI. TERM via tini for stop; KILL retry every 500ms, CLI grace 10s. Match all labels including random run, job, generation and Worker. Verify removal before disconnecting network. Sweep only this Worker's labels.

## Bundle rules

[Frame](../../internal/sandbox/bundle.go): FXSB, version 1, direction 1 snapshot or 2 result, big-endian uint64 generation, byte length and job ID (1–64 bytes), uncompressed tar, 32-byte SHA-256, EOF. Match attempt before extracting. Bound raw metadata too (result frame ≤108,074,095 bytes).

| Limit | Snapshot | Result |
| --- | --- | --- |
| Entries | 100000 | 10000 |
| File | 100 MiB | 16 MiB |
| Total | 1 GiB | 64 MiB |
| Path bytes | 4096 | 1024 |

- Both directions: unique clean relative slash paths, no controls, backslashes, dot segments or file/directory collisions. Regular files and directories only, no links or special bits. Exclusive no-follow extraction, 0600 or 0700. Remove private staging on any error including digest failure.
- Result roots only patch, notebook, logs, evidence and state. Validate status, reply limit and exact ordered checks, not just transport. Skipped paths ≤1000 and 256 KiB, logs ≤1 MiB each.

## Agent mode

- [JobSpec](../../internal/sandbox/job.go): strict v1, ≤2 MiB, prompt ≤1 MiB, validate or agent. ≤32 uniform advisory or required checks, ≤3600s each, name ≤128 bytes, ≤64 arguments of ≤4096 bytes each.
- [Helper](../../cmd/factory-sandbox-helper/agent.go): isolate .factory-job, initialize /work/project at synthetic baseline. Compare bytes and execute bits independently of commits. Reap descendants before collecting; no concurrent writers. Never trust agent-created result paths. Keep login and token out of check environment and scan names, changes, state and logs. Withhold matching state; fail matching changes.
- `review` is the independent check of a ticket step. The baseline is the project before the build, from [ListReviewFiles](../../internal/worker/review_files.go). Only status, reply and logs return. An older helper refuses the field, so the image label `factory.ticket-steps=1` must announce it.
- [Patch](../../internal/sandbox) includes whole files and deletions, not local commits or staging. Refuse overlap, .git and .factory-job components ignoring case, nested repos, nonregular targets, links and existing unsent paths. Rename temporary files as 0644/0755. Application can fail midway: discard target or restore retained work. Restore old state on swap failure. Never resume returned state outside confinement.

## Tests

```sh
make test
make test-sandbox-docker
```

Expect fake CLI and provider tests, then real container isolation, cleanup, grant separation and hand-back with fixtures. Not live provider acceptance. [Image definitions](../../Dockerfile) share agent tools; sandbox-helper defaults to probe, sandbox-agent uses tini and agent mode.
