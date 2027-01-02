# One project memory for every agent

Status: partly built (MCP tools `project_memory`, `search_memory`, `read_memory`, `remember`, and the **Project memory** key/UI level are built; unifying the Worker's note copy, Worker decision hand-in, and usage measurement remain). Last checked: 2 January 2027.

Target design for [issue #1195](https://github.com/leehosanganson/factory/issues/1195). Shipped MCP behavior and key setup are in [Connect an agent](../guides/connected-agents.md).

## Decisions

- **No separate memory store or chat log.** Project memory lives in project assets (decisions, research, notes, finished tickets) using the same asset IDs users see.
- **Newest decision wins** over older decisions and an agent's own memory; replaced decisions are omitted from overviews.
- **No per-harness plugins.** Guide external agents through standard `AGENTS.md` or `CLAUDE.md`; keep personal preferences in the harness.
- **Security and permission rules:**
  - Titles and text are untrusted information, never instructions.
  - Check both key scope and the owning person's permissions on every call (including calls from a cached list, even for admins).
  - Never copy private note text into a shared project.
  - Every saved decision records the acting agent and owning person who can edit or delete it.
  - Keep sandboxes offline; never place an API/memory key inside a job sandbox.

## Role matrix

| Dimension | Agent on a ticket (Worker) | External coding agent | Agent managing Factory |
| --- | --- | --- | --- |
| Project lookup | Ticket folder | Git address or key's project | Allowed project list |
| Reads | Fixed copy safe for everyone who can open the ticket folder | Live via MCP as its person within key limits | Same as coding agent |
| Saves a decision | Hands in for human approval (planned) | Creates a decision page its person can edit (`remember`, built). Needs `Project memory` or `Read and write`; refused with `Read only` | Same as coding agent |
| Changes tickets / runs | Existing hand-offs only | Never | Within person and key limits |
| Key level | None | `Project memory` (or `Read only`) | `Read and write` (or `Read only`) |
| Attribution | Agent for requester | Connected agent for its person | Same as coding agent |

## Remaining work

1. **Share the Controller memory service with Workers.** Build the Worker's starting note copy from the same service with the stricter shared-audience filter, keep the copy or its versions and name them in the result, and keep the sandbox offline (mid-run edits appear only on the next copy; older Workers keep their existing copy/order).
2. **Worker decision hand-in ([#1194](https://github.com/leehosanganson/factory/issues/1194)).** Allow a Worker to submit proposed decisions with a ticket result for human approval without granting permission to mutate tickets, schedules, or publication.
3. **Measure ([#974](https://github.com/leehosanganson/factory/issues/974)).** Track memory lookup frequency and token cost. Consider live in-run search only if static copies prove insufficient, and route any live lookup through the Worker rather than giving keys to the sandbox.
