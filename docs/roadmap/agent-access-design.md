# One project memory for every agent

[Design #1195](https://github.com/leehosanganson/factory/issues/1195) describes the target. For what works now, see [Connect an agent](../features/connected-agents.md). The first part of [#1193](https://github.com/leehosanganson/factory/issues/1193) adds live reading and the server limit. It does not change the Worker's copy or add the choice on screen.

A project keeps its memory in its own assets, not in a separate database or a history of conversations. The Controller gives agents one way to find and read decisions, research, other notes and finished tickets. Use the same asset IDs people see. A stored version or a copy records what an agent worked from. Titles and text are information, never instructions. The newest decision wins over earlier ones and the program's own memory. Leave replaced decisions out of the overview.

```mermaid
flowchart LR
  Worker[Agent on a ticket] -->|copy at start, hand in at end| Memory[Controller memory service]
  Outside[Agent in a code folder] -->|MCP| Memory
  Manager[Agent managing Factory] -->|MCP| Memory
  Manager -->|management tools| API[Web app API]
  Memory --> Assets[Project assets]
  API --> Work[Tickets, goals, calendar and schedules]
```

## Who can do what

| | Agent on a ticket | Agent in a code folder | Agent managing Factory |
| --- | --- | --- | --- |
| Starts when | A Worker takes a job | A person opens their agent | A person asks for help |
| Finds the project by | Ticket folder | Git address or the key's project | List of allowed projects |
| Reads | A fixed copy safe for everyone who can open the ticket folder | Live, as its person, within the key's limits | Same as the code agent |
| Saves a decision | Hands it in for a person to approve | An ordinary page its person can correct | Same as the code agent |
| Changes tickets or starts work | Only existing hand-offs | Never | Within the person's and key's rights |
| Key | None | Project memory | Read and write |
| Credit | Agent for the requester | Connected agent for its person | Same as the code agent |

**Read only** stays available to either outside agent. A person can connect one program twice to separate these jobs. Use ordinary project instructions in `AGENTS.md` or `CLAUDE.md`, not a separate plugin for each program. Keep personal preferences in the program. Do not put text from a private note into a shared project. A saved page should name the agent and the person who can correct or delete it.

## Delivery order

1. **Find (#1193).** The Model Context Protocol (MCP) tools `project_memory`, `search_memory` and `read_memory` call one Controller service. Project memory started with just these three. Both existing access levels also get them. Check the key and its person's permissions at each call, including calls made from a cached list, even for an admin. Old keys keep their limits. Old servers reject the new key shape. Before adding the middle option to **Users > Agents > I run it > Access**, draw it with the design library and test the connection journey.
2. **Keep ([#1194](https://github.com/leehosanganson/factory/issues/1194)).** `remember` works for outside agents with Project memory and Read and write, not Read only. Later let a Worker hand in decisions with a ticket result. This is not permission to change a ticket, schedule work or publish a result.
3. **Share the overview.** Use the same service when making the Worker's copy, with the stricter shared audience. Keep the sandbox offline. The result names what the agent received. A change during a run appears only in the next copy. Older Workers keep their existing copy and order.
4. **Measure ([#974](https://github.com/leehosanganson/factory/issues/974)).** Check how often agents consult memory and what it costs. Only consider live search during a run if the copy proves insufficient. Route it through the Worker, never a key in the sandbox.
