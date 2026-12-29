# Connect an agent to Factory

An AI agent on your own computer, such as Claude Code, can work in Factory for you: write tickets, keep projects, goals, schedules and the calendar in order, and read and add notebook pages. You keep using the agent where you already use it. Factory gives it a key, and it speaks the [Model Context Protocol](https://modelcontextprotocol.io) (MCP), a common way to give an agent tools.

This is about agents that help you *manage* Factory. The agents that do the work of a ticket run on the server and need nothing from this page.

## Connect Claude Code

1. In Factory, open **Your account**, then **Users**.
2. Select the plus beside **Agents**. If you have a choice, select **I run it**. Enter a name such as **Release bot** and select **Get command**.
3. Copy the command and run it in a terminal on the computer where Claude Code runs. Add `--scope user` after `mcp add` to use it in all your folders.
4. Ask Claude Code something, such as "What is waiting for me in Factory?". The page then says that it is connected.

The key is shown only once. If you lose it, disconnect the agent and connect it again.

For another agent that supports MCP over HTTP, open **Not Claude Code?** and copy the address and the `Authorization` header.

If your server uses its own certificate, as the local Docker Compose setup does, the agent's computer must [trust that certificate](compose-local-control-plane.md#trust-the-certificate) first. Claude Code may also need the environment variable `NODE_EXTRA_CA_CERTS` set to the path of `factory-root-ca.crt`.

## What it can do

| Area | It can | It cannot |
| --- | --- | --- |
| Projects | List and make projects, change a name or picture, move folders | Delete a project, or choose or move its main folder |
| Tickets | List, read, write, assign, label, comment, start and stop work, close a ticket that has no result | Approve, merge or complete a result |
| Goals | List, read, make and change goals | Delete a goal |
| Calendar | Read the calendar, make events, change or delete the ones you may change | Change only one day of an event that repeats |
| Schedules | For the admin only: list and read schedules with their last 5 runs, make, change, pause, resume and delete them, and start a run now | Read what a run answered, or stop it, when it is from before runs made tickets |
| Notebooks | List, search, read, make a notebook, add a new page with its [type](notebooks.md#page-types), see the names of a notebook's pictures | Change an existing page itself: it can only suggest a change, which a person keeps or drops. Look at a picture or add one |
| People | See who is there and read a week's summary | Invite people, or change accounts or settings |

- **It sees what you see.** A project that is hidden from you is hidden from it. When you lose access, it does too.
- **Its work is signed with both names**, such as "Release bot, for Dana Lee", on tickets, comments and pages. Schedules, their history and the work they start name only you, and so do goals and events.
- **A comment starts no work by itself.** The agent has to say that it wants the work to start.
- **What it makes can go on a ticket.** When it makes a page or a ticket, it can name the ticket this is for by its asset ID, such as A-24. The new one then shows under **Changed** on that ticket. An asset linked in the description or a comment, or added with `PUT /v1/threads/{id}/assets/{asset_id}`, shows under **Mentioned** unless it is already under **Changed**. You must be able to change that ticket. If not, the agent is told that it was not found, and nothing is made.
- **A schedule starts work with nobody watching**, again and again, until someone pauses or deletes it. It keeps your local time when your clocks change, and it always belongs to one agent or person. The agent of anyone but the admin is told that it cannot use schedules, as those people have no **Schedules** page either.
- Each agent can make at most 120 calls a minute.

An agent that runs on one of your computers has no key and none of these rights. It can only leave [new notes and new tickets](ticket-comments.md#new-notes-and-tickets-from-an-agent) when it is done.

An agent reads text that other people wrote, and such text can try to mislead it. Let your agent ask you before it changes something if you do not trust everyone who can write in your projects.

## Success criteria on a ticket

- `create_ticket` accepts `criteria`, a list of up to 30 lines of 1 to 500 characters each.
- `get_ticket` shows each line's `id`, `text`, `checked` and `revision`. A tick shows who made it and when. A connected agent's tick names the agent.
- `add_criterion` takes the ticket's `id` and the new line's `text`. It adds the line at the end.
- `set_criterion_checked` takes the ticket's `id`, the line's `criterion_id` and `revision` from `get_ticket`, and `checked` (`true` to tick, `false` to untick). If the line has changed, the tool says so and saves nothing. Read the ticket again before deciding whether to retry.

Only the submitter, current owner or an operator can change the criteria through their agent. Ticking every line does not complete the ticket.

## Disconnect it

Open **Users**. Your connections appear in **Agents** with **Only you**. Select the bin beside one and confirm **Disconnect**. Its key stops working at once, and what it wrote stays. The page also says when each agent was last used.

Turning your account off blocks your keys until the admin turns it back on. A key also ends when the admin resets your password or your two-step sign-in, or removes your account. Changing your own password does not end it. On a server that reads its accounts from a password file, a new password in that file does.

## Limits

- Each person can connect 10 agents.
- The server needs SQLite or PostgreSQL. The part of the page is missing on a server that keeps its data in memory, and for a sign-in with a shared access token.
- Factory stores only a fingerprint (SHA-256) of the key, never the key itself.
- A key opens only `/ui/api/mcp`. It cannot open the browser pages or the REST API.
- Waiting suggestions show on the notebook page. They do not make an Inbox item yet.

## Technical details

The endpoint is `POST /ui/api/mcp` on the address you use for Factory, over the Streamable HTTP transport, without sessions or a server stream. It speaks protocol versions `2026-07-28`, `2025-11-25` and `2025-06-18`. A missing or ended key gets `401`; too many calls get `429` with `Retry-After`. The keys are in the table `factory_agent_keys`, added by migration `0053_agent_keys.sql` (SQLite) and `0054_agent_keys.sql` (PostgreSQL).
