# Roadmap

Factory is evolving into a Compose-deployable service for managing long-running, agent-driven work:

**browser request → Thread/Job → Controller assignment → Worker-selected harness → inspectable result and notification**

The target Controller owns user work, Jobs, Threads, recurring schedules, assignment, notifications, and outcomes. Workers are separate Controller clients; each selects one harness from its locally configured set. PostgreSQL stores durable shared state. The browser UI is the user-facing workflow. A successful harness result completes a Job; provider publication is optional.

## Updated architecture and dogfood goal

The accepted [three-service and spec-to-change decision](dogfood-three-service-decision.md) records the next direction: `web`, `controller`, and `worker`, with SQL and optional evidence-driven cache/queue infrastructure. The main workflow is a Kanban specification card leading to isolated repository work, observable harness activity, independent evaluation and, only when explicitly authorized by card and policy, merge after required CI and repository rules. These are goals, not shipped features.

## Product brief

The [product brief](product-brief.md) states what makes Factory special: it is the home of all your projects, where notes, tickets, schedules and links to code live together, always live, and people and AI agents work on them as one team on your own servers. It is still an opinionated Obsidian with a strong Linear accent. Notes are the team's memory, which agents can use. Code stays on the code host. A person approves every agent result. It is not a chatbot: there is no chat window, no "ask the agent" feature, and no channels. The current focus is notes that agents can use, then notes good enough to replace Obsidian. It guides design choices and review rounds.

The [live editing and delegation contract](live-editing-contract.md) is the target API and stream contract that the frontend and backend build live page editing and agent delegation against; it is not shipped behavior.

The [storage design](storage-design.md) is a proposal for where notes, files and code are kept, so that losing a Worker loses nothing; it is not shipped behavior.

## Hosting and LLM provider direction

The [hosting and LLM provider model](hosting-and-llm-model.md) is future direction, not shipped behavior. Open-source self-hosting is the primary product, and making it robust comes first. Managed hosting, where people sign up with no setup, is not planned for the first release and may never be built unless there is demand. Users either bring their own LLM provider or use a Factory-managed one. The document lists the gaps for managed hosting, the rules that keep current self-hosted work from blocking it, the open decisions, and a phased path.

## MVP scope

**Keep:** Controller, PostgreSQL, separate Workers, browser-based Thread/Job management, recurring schedules and their UI, notifications, bounded execution and cancellation, inspectable results.

**Defer:** local CLI as the user-facing path; GitHub issue poller/webhook; Worker mTLS and identity/session management; remote host/harness provisioning; collaboration among multiple harnesses in one Job; automatic unsafe replay/reassignment; HA and general fleet management.

The initial Worker-to-Controller credential is a basic operator-configured shared secret. Requests cannot select a Worker’s harness, executable, repository path, credentials, or host authority. Opt-in, policy-gated merging is a target under the [three-service and dogfood decision](dogfood-three-service-decision.md), not shipped behavior; release and deployment remain excluded. A container or harness is not a security sandbox.

## What exists today

The repository already includes a REST job service, PostgreSQL storage, schedules, Threads, notifications, an operator dashboard, and separate Worker processes. This is a foundation, not the complete target architecture:

- Default Compose starts PostgreSQL, a Controller, an HTTP Pi Worker and a loopback HTTPS task board. The UI is still embedded Go assets, not an independent frontend image.
- The HTTP Worker polls the Controller for assignments and reports heartbeats and outcomes without direct SQL access. A legacy direct-PostgreSQL Worker mode also remains.
- The owner workbench supports tab-local drafts, Threads, follow-ups and bounded replies; operators have separate monitoring and schedule controls. Retained specifications, structured Pi activity and policy-gated merge remain target work.
- The HTTP Worker does not publish PRs. In-process and legacy direct-store Workers require confirmed PR publication when a GitHub provider is configured; generic target Job success does not require publication.
- Issue poller and GitHub webhook are implemented optional features, but deferred from this MVP.

For shipped behavior, start at [implemented features](../features/README.md). The target architecture is specified in [Factory Worker MVP](factory-unit-mvp.md); lifecycle invariants are in the [REST job contract](rest-api-contract.md) and [Thread model](thread-model.md). Operational, configuration, and protocol detail remains in the linked feature and contract references rather than duplicated here.
