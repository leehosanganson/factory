# Connect an agent

Let an agent on your own computer, such as Claude Code, manage projects, tickets and notes in Factory through the [Model Context Protocol](https://modelcontextprotocol.io) (MCP). Agents that a Worker runs need no key.

## Requirements

- A server with SQLite or PostgreSQL.
- Your own account. A sign-in with a shared access token cannot connect agents.
- If the server uses its own certificate, [trust it](share-factory.md#trust-the-certificate) on the agent's computer. Claude Code may also need `NODE_EXTRA_CA_CERTS` with the path of `factory-root-ca.crt`.

## Connect Claude Code

1. In Factory, open **Your account**, then **Users**, and add an agent that you run yourself.
2. Choose its name, **Access** and **Projects**. See [Limit what it can do](#limit-what-it-can-do).
3. Run the command that Factory shows, on the computer with Claude Code. Add `--scope user` after `mcp add` to use it in every folder.
4. Ask Claude Code `List my Factory projects`, or for a memory-only agent `What decisions did we make in this project?`. The **Users** page then shows when it was last used.

**The command contains the key, and Factory shows it only once.** Do not put it in `AGENTS.md`, `CLAUDE.md` or Git. If you lose it, disconnect the agent and connect it again.

For another MCP client, take the address and the `Authorization` header from the same page.

To let a coding agent look up and keep decisions, continue with [Project memory](project-memory.md).

## Limit what it can do

| Access | The agent can |
| --- | --- |
| **Read only** (default) | Read projects, tickets, notes, goals, the calendar and project memory |
| **Project memory** | Look up and keep project decisions, nothing else |
| **Read and write** | Also create and change work, and start runs |

| Projects | The agent reaches |
| --- | --- |
| **All I can open** (default) | Everything you can open |
| **One project** | The tickets, goals and notes of that project only, and no calendar, schedules or weekly summary |

The server enforces both limits. To change them, disconnect the agent and connect it again. The tools of each kind of agent are in [Agent keys and tools](../reference/connected-agent-keys.md).

An agent for one project never has admin rights, and it stops working when you lose the project. **Two gaps remain:**

- With **Read and write**, it can start a run, and that run's agent follows its own rules for what it may read.
- Someone may have written about another project in a ticket or note of this one.

## What to know before you connect one

- **It acts as you.** It sees what you see, and loses access when you do. An admin's agent for all projects has admin rights.
- **It can start runs and, for an admin, schedules** that keep running until someone stops them. A comment starts work only when the agent asks for it.
- **It cannot** approve, merge or complete a result, delete a project or goal, choose a main folder, invite people or change accounts.
- It suggests changes to existing pages; a person keeps or drops them. New pages appear at once.
- Tickets, comments and pages show both names, such as "Release bot, for Dana Lee". Goals, events and schedules show only yours.
- **Text from other people can mislead an agent.** If you do not trust everyone who writes in your projects, let it ask you before it changes something.

## Disconnect

On the **Users** page, remove the agent. Its key stops at once and its work stays.

A key also stops when:

| Event | Effect |
| --- | --- |
| An admin turns your account off | Blocked until it is turned on again |
| An admin resets your password or two-step sign-in, or removes your account | Ended |
| The password file of the server gets a new password for you | Ended |
| You change your own password | **No effect**; disconnect the agent yourself |
