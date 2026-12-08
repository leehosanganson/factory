# Agent guidance

## Working in this repository

- This is a standard-library Go CLI with a local REST job server. Read `README.md`, the [implemented feature documentation](docs/features/README.md), the [target REST job contract](docs/roadmap/rest-api-contract.md), and nearby code before substantive changes.
- Preserve user changes. Keep changes focused, avoid speculative abstractions/dependencies, and do not reformat or alter unrelated files.
- Keep auxiliary scripts few and small. Prefer existing Make targets or short shell commands for orchestration. Do not build a parallel setup or operational framework in Python or Bash; substantial reusable behavior belongs in a deliberately scoped Factory feature with behavioral tests. Keep necessary test fixtures distinct from product functionality.
- Implement changes directly by default. Use Factory's [`implement` workflow](.agents/skills/factory/SKILL.md) only when requested. If already inside an active Factory workflow, continue there rather than starting a nested Factory workflow. Use a focused direct edit for small isolated fixes, questions, research, and review-only work; consult the skill for `tidy` and `monitor` limits.
- Clarify user goals, constraints, and acceptance criteria before consequential choices. Keep the user in control; request explicit approval for proposed usability fixes before implementation. Approval gates are opt-in unless requested.
- Treat successful agent exit as process success, not an independent correctness verdict. Inspect the resulting diff and run relevant checks.
- Commit authorship/co-authorship must identify human contributors only. Never set an agent/tool as author or committer and never add agent `Co-authored-by` trailers; Factory assistance is not authorship.
- Do not make changes in `main` branch directly, start a feature branch ideally with a worktree and raise a PR against `main`.

## Positive feedback loop

Use Factory to build Factory: make regular, focused usability audits with a local development build, not only in response to user reports. Run `make build`, then exercise `./bin/factory` through realistic workflows. Record reproducible product friction as a focused [GitHub issue](https://github.com/leehosanganson/factory/issues), separating user reports from verified observations and capturing reproduction steps, impact, evidence, and current status. Reuse existing issues where appropriate; do not create one issue per observation or duplicate completed work. Propose one bounded issue at a time with a desired outcome and acceptance criteria; get explicit user approval before fixing it. Approval in the current conversation is sufficient; do not require a second approval in the CLI. If already in an active Factory run, do not nest another workflow. After approval, inspect the diff, run relevant Make targets, rebuild and validate with `./bin/factory`, then update the relevant GitHub issue. Keep audits focused; do not treat `./bin/factory` as a versioned artifact.

At the end of each task, record concise session feedback in the relevant PR or task notes. Note what worked or caused friction, including bad surprises, and concrete ideas for improvement. Keep observations factual, distinguish them from user-reported findings, and do not infer causes without evidence.

Actionable code-review findings belong in `docs/to-fix.md` only when a code review is requested or produced and that workflow applies. Usability audits do not go there.

## Coding and verification standards

- Match existing Go style and architecture; avoid unnecessary dependencies and unrelated refactors.
- Add behavioral tests for changed logic, and integration tests for user-facing behavior when feasible.
- Standing user authorization: run smoke tests whenever changes are made, including real-model tests using the existing Worker Pi provider/model and credentials; no separate per-run approval is needed. Keep runs bounded (five-minute job limit), use disposable fixtures and native Docker Compose, Bash, curl, and Make targets, verify the result, and clean up owned resources. Keep credentials private and existing stacks unchanged. This does not authorize GitHub writes, publication, production deployment, or unbounded automatic retries.
- Use the Makefile targets `make test`, `make vet`, and `make build` as relevant. `make fmt` formats Go files; pull request CI checks formatting and runs build, tests, and vet on Linux; macOS is tested only when a release tag is pushed, before the release is published.
- Do not stage, commit, push, or merge unless the user explicitly authorizes it.

## Repository structure

- `cmd/factory/` — CLI entry point and terminal-specific helpers.
- `internal/factory/` — CLI orchestration, detached local jobs, monitor, CLI-local issue work, and related local state.
- `internal/workflow/` — shared workflow implementation, configuration, execution/state, and embedded prompts.
- `internal/issue/` — provider-neutral issue snapshots and issue-tracker integrations; `internal/issue/poller/` admits issues to REST jobs.
- `internal/{api,client,jobs,provider,server,web,worker,workspace}/` — current REST service responsibilities, split by package.
- `.agents/skills/` — agent procedures and workflow guidance.
- `docs/features/` — descriptions of capabilities implemented in the current CLI.
- GitHub Issues — categorized usability findings and actionable follow-up tracking.
- `docs/roadmap/` — future direction and design notes; aspirational items are not claims of current behavior.
- `.github/workflows/` — CI and release automation.

The project has a local REST job server and CLI. The server operator selects memory (the default), SQLite, or PostgreSQL persistence in strict server JSON; configured SQLite/PostgreSQL fails closed when unavailable. PostgreSQL can be shared by a workers-disabled API control plane and separately launched `factory worker` processes; all-in-one server workers remain the default, and there is no fleet coordinator. After listener readiness, the runtime logs the selected persistence backend; it does not expose database paths, DSN credentials, provider secrets, or API secrets. After restart, queued durable-store jobs resume; interrupted running jobs require operator investigation and are not replayed. When GitHub is configured, PR publication is required for job success. Explicit authenticated reconciliation is limited to eligible failed SQLite/PostgreSQL jobs with a persisted provider attempt and retained workspace; it only confirms provider state read-only and does not run the harness or write to the provider. Backup and portable recovery-bundle CLI commands remain SQLite-only. These are current server behaviors, distinct from the target contract's provider requirements. Do not describe a fleet coordinator, issue scheduler, generic arbitrary `run`, or chained jobs as implemented. Current behavior is documented in [features](docs/features/README.md); intended product direction is in the [roadmap](docs/roadmap/roadmap.md) and [REST job contract](docs/roadmap/rest-api-contract.md).
