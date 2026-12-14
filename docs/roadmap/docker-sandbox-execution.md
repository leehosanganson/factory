# Docker sandbox execution

## Status

This is direction, not shipped behavior. The user decided it on 2026-12-14. Only the first step exists: the `internal/sandbox` package, which defines the sandbox interface, the frame format, and the checks on returned results, with an in-process fake for tests. No job runs in a sandbox yet and there is no Docker backend. The [REST server](../features/rest-server.md) guide and the [optional host-isolation reference](oci-sandbox-host-contract.md) still describe what ships today: Factory runs jobs as local processes and provides no sandbox.

## Decided direction

- The controller and workers run on a server. No agent runs on a user's machine.
- Each job runs in its own locked-down sandbox. The first version is a fresh container per job. When the server has gVisor installed, Factory uses it for these containers automatically; without it, jobs still run in the locked-down container.
- Model API keys never enter the sandbox. A model gateway outside the sandbox comes in a later step.
- Project files and notebooks stay on the server. A job gets a snapshot in and returns a validated result out. Jobs on the same project run one after another.

The artifact rules follow the worker-to-pod protocol in the [Kubernetes execution design](kubernetes-execution-design.md). Docker runs one container per job on the worker's host instead of one Pod per job in a cluster.

## Interface

A `Sandbox` starts runs. Each `Start(ctx, job, snapshot)` creates a new sandbox for one job attempt and returns a `Handle`. The job context is the job ID, the attempt generation, and the prompt. It carries no credentials. `Start` reads the whole snapshot frame before it returns, and `ctx` bounds only the start.

A `Handle` has three operations:

- `Wait(ctx)` blocks until the run ends and returns the result frame, which is untrusted. If `ctx` ends first, the run is stopped.
- `Cancel()` asks the run to stop. It can be called more than once and from another goroutine. `Wait` then returns `ErrCanceled`.
- `Cleanup()` stops the run if it is still going and removes everything the sandbox created. It can be called more than once, and every handle must be cleaned up.

`sandbox.Run` is the one place that joins these steps. It streams the snapshot frame into `Start`, waits, validates and extracts the result into a new staging directory, and always calls `Cleanup`. A cleanup failure fails the run and removes the extracted result, so a run cannot succeed while its sandbox may still exist. Every backend gets the same validation because it happens in `Run`, not in the backend.

## Frame format

The same frame carries the snapshot in and the result out:

| Field | Size |
| --- | --- |
| Magic `FXSB` | 4 bytes |
| Version, currently 1 | 1 byte |
| Direction: 1 snapshot, 2 result | 1 byte |
| Attempt generation, big endian | 8 bytes |
| Job ID length, 1 to 64 | 1 byte |
| Job ID | as declared |
| Tar stream | up to the raw limit |
| SHA-256 of the tar stream | 32 bytes |

Nothing may follow the digest. The reader rejects a frame with the wrong magic, version, direction, job ID, or generation, so a result from another job or a stale attempt is refused before anything is extracted.

The payload is tar because Factory already uses tar with limits for recovery bundles and the Go standard library reads it one entry at a time. Each tar header declares its content size, so every limit is checked from the header before any content is read or written. The frame is not compressed in this version, so there is no expanded size or ratio to bound. If compression is added later, it needs its own compressed and expanded limits and a ratio cap. The digest shows that the transfer is complete and unchanged. It does not show that the content is safe or correct.

## Bundle rules

The reader treats every frame as untrusted. The writer applies the same rules, so a trusted sender never produces a frame the receiver drops, and a sandbox cannot package a link or special file by mistake.

- Entries are regular files and directories only. Symlinks, hard links, character and block devices, FIFOs, and every other tar type are rejected, wherever they point.
- Paths are clean, relative, and slash-separated. Absolute paths, `..` components, empty or `.` components, backslashes, NUL, and other control characters are rejected.
- A name may appear once. A file cannot also be a directory, and nothing can sit inside a file.
- Setuid, setgid, and sticky bits are rejected. Extracted files get mode 0600, or 0700 when the sender marked them executable. Directories get 0700.
- A result entry's first path element must be an allowed kind, and result files must sit inside their kind's directory.

| Result kind | Directory |
| --- | --- |
| Patch or diff | `patch/` |
| Notebook output | `notebook/` |
| Logs | `logs/` |
| Evidence | `evidence/` |

| Limit | Snapshot | Result |
| --- | --- | --- |
| Entries, files and directories | 100,000 | 1,000 |
| One file | 100 MiB | 8 MiB |
| All files | 2 GiB | 32 MiB |
| Path length | 4,096 bytes | 1,024 bytes |

The tar stream itself is also capped: the total file limit plus a fixed allowance per entry for headers, padding, and long names. Oversized archive metadata is therefore rejected as a limit. The per-file result cap matches the 8 MiB job download cap, and the snapshot entry count and total match the recovery bundle caps; the other values are new. Both are starting values to tune with real projects.

The reader extracts into a new private directory under a parent the caller chooses. It creates each file with exclusive-create and no-follow flags. Files are extracted before the trailing digest is checked, so on any error, including a digest mismatch, it removes that directory and the caller never sees it; a rejected or truncated frame leaves nothing behind. The caller owns the directory and applies or moves its contents.

## What is wired

Nothing in the job path uses `internal/sandbox` yet. Jobs still run through the local and remote worker paths described in [execution modes](execution-modes.md). The fake backend runs a Go function in a goroutine with its own directory, using the same frames a real backend would. It isolates nothing and exists for tests.

## Steps

1. **Interface and rules (this step).** The `Sandbox` interface, the frame format, bundle validation, and the fake backend, with tests for a round trip, each rejection, limits before extraction, cancel and cleanup, and malformed frames.
2. **Docker backend.** One fresh container per job from a digest-pinned image. A fixed helper in the image reads the snapshot frame on standard input with the same reader and writes the result frame on standard output with the same writer. The container runs as a non-root user with a read-only root filesystem, all capabilities dropped, no new privileges, CPU, memory, process, and scratch-space limits, and no network. Factory labels each container with its job and attempt, and cleanup removes only containers that carry the expected labels. Tests use a helper-only harness, since there is no model access yet.
3. **Model gateway.** A trusted service outside the sandbox holds the model API keys. The sandbox can reach only the gateway, which accepts bounded model requests tied to one job attempt.
4. **Wire the job path.** The worker runs native-harness jobs through `sandbox.Run` when the operator turns sandboxes on. If the sandbox cannot start, the job fails rather than falling back to a local process. The worker applies the validated patch or notebook output to its own workspace, runs checks, and publishes as it does today. Jobs on the same project run one after another.
5. **Automatic gVisor.** Factory detects the gVisor runtime and uses it for the containers when the server has it. An operator who requires it can make jobs fail rather than run without it.

## What the Docker backend needs from this step

- Implement `Sandbox` and `Handle`. `Start` must read the whole snapshot frame before it returns, because `Run` closes the snapshot stream after `Start`.
- Build the in-image helper from this package's `ReadBundle` and `WriteBundle`, so both sides of the frame apply the same rules.
- Treat a lost stream, an unclear exit, or an incomplete frame as a failed run, never as success.

## Open decisions

- How the agent's reply text and the logs of a failed run come back. Today `Wait` returns a result only when the run succeeds.
- Whether the snapshot is a plain tree or includes Git history, and whether the patch is made inside the sandbox or by the worker from the returned tree.
- Read, idle, and whole-transfer timeouts for the Docker streams.
- Whether to reject names that differ only by letter case, which matters for macOS workers.
- Whether staging files are synced to disk before the result is applied.
