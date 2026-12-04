# Decision: three services and a spec-to-change workbench

## Status and authority

Accepted product direction, recorded from the user's decisions on 2026-12-03. This is a target architecture and delivery goal, not shipped behavior, an implementation-complete claim, or a release-date promise. Implementation requires separately reviewed, tested changes. This decision updates the earlier blanket exclusion of merging in the [Factory Worker MVP](factory-unit-mvp.md) and [REST Job contract](rest-api-contract.md): only explicit, policy-gated opt-in merging is now a target. Release and deployment remain excluded.

## Goal: use Factory to build Factory

A user should be able to write a project specification on a Kanban card, refine it, queue implementation against an allowed repository, follow execution, inspect independent evaluation and continuous integration (CI) evidence, and obtain a code change. The immediate real use case is developing Factory itself in an isolated Factory checkout, never modifying the user's active checkout or borrowing its private local configuration.

The primary experience should feel as clear and responsive as a Linear or GitHub Projects board, without copying branding or implying feature parity. Optimize the actual spec-to-work-to-result journey rather than a decorative dashboard. Cards need recognizable titles, editable specifications, clear planning and execution states, useful progress, errors with safe recovery, and visible delivery outcomes. Draft retention and owner access require explicit contracts; do not silently persist private specifications in shared browser storage. A terminal Job is not approval, and a merged change is a separate delivery outcome.

Users may explicitly mark a card for automatic independent evaluation and policy-gated merge. The default must not grant merge authority. Keep manual-review delivery available and show why an opted-in card is blocked rather than claiming it has merged.

## Three main product services

```text
Browser -> web -> controller <-> SQL
                      |
                  worker(s)
                      |
             A2A adapter / harness control
                      |
                  Pi / harness
```

| Service | Ownership | Must not own |
| --- | --- | --- |
| `web` | Frontend project, Kanban interaction, specification editing, activity and result presentation; browser entry point and static delivery | Model/provider secrets, database access, direct harness control, merge authority |
| `controller` | Backend API, authentication and authorization, orchestration, Threads and Jobs, schedules, assignment, durable state, notifications, policy enforcement and recorded delivery evidence | Harness processes, browser-selected executables or arbitrary repository paths |
| `worker` | Authenticated Controller communication, workspaces, bounded execution, A2A protocol adaptation, harness lifecycle, activity reporting, cancellation and retained context | Direct durable SQL ownership writes, self-granted merge permission, authority derived from task text |

These are three service responsibilities, not a limit of three containers or a requirement for three repositories or languages. Multiple Worker instances and supporting infrastructure may exist. Controller communication with Workers must preserve assignment fencing and conservative recovery; this decision does not select push versus polling or a new public route shape. The browser talks to the Controller through the web entry point, not directly to Workers. Keep browser login, Secure cookies, same-origin checks, cross-site request forgery protection and owner isolation intact when separating static delivery from the currently embedded UI.

SQL is the durable source of truth; retain PostgreSQL as the current Compose foundation. Add a cache or dedicated queue only for an evidenced requirement, with explicit ownership, ordering, retry and recovery semantics. A cache must not become authoritative job or permission state. A queue must not create a second Job lifecycle or silently replay uncertain work. Do not add Redis or a broker solely to complete an architecture diagram.

## Worker and Agent2Agent boundary

Agent2Agent (A2A) means the named standard, not a generic label for existing Worker HTTP requests. The Worker owns its A2A protocol and harness-control boundary. The intended adapter must translate supported A2A tasks, context, activity, artifacts, cancellation and failures into harness-native operations while keeping Controller Jobs and Threads authoritative. The Controller-to-Worker assignment contract is distinct from this harness-facing protocol boundary.

Before implementation, pin and inspect the official A2A specification and verify the selected Pi version's native interface and capabilities. Select the transport, authentication and supported subset in a follow-up design; do not claim Pi natively speaks A2A or replace a working path based on naming alone. [Issue #425](https://github.com/leehosanganson/factory/issues/425) tracks the protocol investigation and proof of concept. This decision establishes the desired responsibility, not a completed protocol adoption.

Capture enough structured activity to understand what the harness is doing: execution phases, tool categories, timing, completion/failure and bounded result summaries. Use generated or allowlisted owner-safe fields, with byte/count/rate limits and explicit truncation or dropped-event indicators. Do not expose credentials, raw tool arguments or commands, private paths, raw transcripts or internal model reasoning. Owner views and operator views have different access rights. Persist attempt-fenced activity with defined ordering, duplicate handling and reconnect behavior; activity is not proof of correctness or process termination.

## Opt-in evaluation and merge policy

The user selected independent evaluation plus all required CI and repository rules, without an additional Factory-specific human approval by default. Repository-required human reviews still apply. A checkbox records a request; it is not the authority to merge. Operator configuration must allow the repository, base branch and delivery policy, and the Controller must authorize the requesting user. Keep privileged delivery credentials outside implementation harness control; the trusted delivery component and credential custody need a reviewed implementation design. A worktree or container alone is not a security boundary.

A merge is permitted only when all of these conditions hold:

- The card explicitly opted in, the policy remains authorized, and work targets an allowed repository through an isolated checkout and task branch.
- An evaluator separate from the implementer reviews the complete change and actual test evidence. An implementer's successful exit or self-assessment is not approval.
- Approval and all required CI checks refer to the exact current proposed head. Any change invalidates old evidence. Missing, failed, incomplete or unknown evidence blocks merge.
- Provider branch protections, required human reviews, required checks and unresolved blocking feedback are respected. Never weaken checks or bypass rules to complete a card.
- The trusted delivery path rechecks the current head, base, policy and provider state immediately before a conditional merge. A changed base requires evidence to be reconciled against the new base; ambiguous provider outcomes require read-only reconciliation, not blind retries.
- The outcome records the reviewed head, PR, check and evaluator evidence, merge commit or concrete blocker. Retries must not create duplicate changes or falsely mark delivery complete.

This is an extension beyond the existing one-harness execution unit. An implementer and an independent evaluator must be distinct, policy-controlled executions; a later design must define their linkage and evidence ownership without replacing the canonical Job lifecycle. Harness selection stays Worker-controlled, not an arbitrary caller-supplied executable. Agent success, verification, publication and merge remain separate facts. Generic Jobs do not require publication or merging to succeed.

## Evaluation and implementation sequence

1. Improve the spec-writing board and keyboard/mobile interaction while preserving retry identity, account isolation, focus and honest status labels.
2. Design retained owner-safe specifications and recognizable card metadata without broadening operator or cross-user projections.
3. Add structured harness activity through a verified Pi-native interface, attempt-fenced Worker reports and owner-scoped Controller APIs; demonstrate the A2A adapter subset separately before adopting it.
4. Separate frontend delivery and simplify packaging/Compose around `web`, `controller` and `worker`. Migrate callers and checks before removing embedded compatibility paths, legacy modes or setup mechanisms; service renaming alone is not architectural separation.
5. Connect the isolated Factory repository, branch/PR publication, independent evaluator and exact-head CI/merge gate. Prove failure paths on disposable repositories before authorizing a real Factory merge.

Use independent evaluators to assess rendered desktop/mobile UI and the working spec-to-result journey, not source code alone. Rate hierarchy, specification flow, interaction quality, accessibility, responsiveness and truthful feedback on a documented rubric. Iterate on actionable findings with a bounded review budget; keep limitations and unresolved findings visible. A proposed engineering gate is at least 4/5 in each category and no material unresolved issue, followed by real user dogfooding. Scores are conditional judgments, not proof of market viability. Validate market and daily-use fitness through observed use, successful real tasks and user feedback rather than declaring it from evaluator scores.

## Current gaps, acceptance and rollback

Today the default Compose stack has PostgreSQL, an HTTP Pi Worker, a Controller and a Caddy HTTPS task board. The frontend is built into Go assets. The board's drafts are tab-local and submitted cards lack retained spec/title metadata. The Pi adapter captures a bounded final print-mode reply, not the structured activity described here. The HTTP Worker does not publish PRs; A2A adaptation, automatic independent evaluation and automatic merging are not implemented. See [implemented features](../features/README.md) for current capabilities.

Acceptance requires a real browser spec-to-change journey, owner-isolation and secret-redaction checks, keyboard/mobile coverage, observable bounded activity, cancel/disconnect tests, and proof that stale review, failed CI, denied policy and ambiguous provider writes cannot result in an unauthorized merge. The final dogfood demonstration should run on an isolated Factory checkout and record the actual PR and outcome without exposing credentials. Live model calls and provider writes require their own scoped authorization; this document does not grant it.

Ship independently testable slices. Preserve existing data, running local stacks and credentials. Each storage/API/deployment migration needs compatibility checks and a rollback procedure; do not delete volumes, move credential custody, replace active demos or remove legacy APIs as incidental cleanup. Documentation acceptance is accurate goals, explicit gaps, consistent target contracts and working links, not an assertion that the product work is complete.
