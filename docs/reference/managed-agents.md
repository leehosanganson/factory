# Managed agents

How admins add, move and remove agents, in **Users → Agents** or with [`/v1/harness`](../openapi/rest-api-v1.json).

- A Worker's own agent is one of its [profiles](agent-adapters.md), such as `claude`. Several computers can offer the same one.
- A created agent is made by an admin and belongs to one computer and one setup.

## Assignment

| `agent` | Behavior |
| --- | --- |
| Named | Waits for a ready Worker with that agent. Unknown name: 400 |
| Not given | A follow-up takes the agent chosen last, unless it was removed; an empty string clears that. Otherwise the first ready Worker takes the job with its first agent of: claude, codex, opencode, gemini, pi, then by name |
| Who sees what | Everyone signed in sees the agents, their readiness, model and isolation. Not the computer, keys or the reason of a failure |

## Admin changes

| Action | Constraint |
| --- | --- |
| `create` | At most 16. From a setup that a connected Worker offers. Runs with the default model of the program: not possible for OpenCode, Gemini CLI or a Docker sandbox, which need a chosen model. In the host sandbox, and for Codex, your own default model is not seen |
| `move` | Created agents only. Send `revision` from its `settings`: 409 if another admin changed it. Running work ends on the old computer. New work waits until the check on the new one passes. Both Workers must be up to date |
| `name` | Immutable ID. Optional single-line `role` ≤80 characters and `instructions` ≤4000 plain characters; changing texts requires `profile_revision` (409 on conflict) |
| `remove` | The current run ends normally. **Waiting jobs and schedules of the agent stay stuck** until you give them another agent. A removed Worker's own agent does not come back by itself |

After a move each open ticket starts a new conversation, also when the agent moves back. On the same computer it keeps its files. On another one it continues from the [pull request, or starts afresh](publishing.md#continuation).

The new conversation gets the ticket's earlier runs and comments, newest first, as far as they fit in 1 MiB. Left out are comments of people who can no longer open the ticket. For a ticket with several projects, the history is sent only when the projects share a group and everyone who can open this project can open the others.

## Trying another model

| Setting | Effect |
| --- | --- |
| `web_ui.model_key_secret_file` | Needed to save keys. Absolute path outside the setup folder, one random token of at least 32 characters. It encrypts `model-keys.json` (AES-256-GCM). **Back it up together with the setup folder**: with saved keys and a wrong or missing secret the server does not start |
| Saved key | Admins save a key for a Worker's own agent. The browser only learns that it exists and since when. **The Controller sends it to the Workers that run the agent**, so use [HTTPS](worker-keys.md#controller-configuration-and-transport) |
| `settings`, `in_use` | The last choice, and the model that passed its check. Work goes on with `in_use` until the new choice passes. Running jobs keep their model. Saving without a model checks the default of the program |
| Key removed or replaced | The agent, and others with the same saved key, need a new check before they take work |
| Readiness | Each Worker reports it every 15 seconds and checks again after a restart or a failed run. After 10 minutes of silence the report is dropped. Beyond 100 Workers: 503 and no jobs |
| The check fails for a time | Timeout, no connection, used-up quota or unknown: 12 tries, 30 seconds to 1 hour apart. Other ready Workers go on |
| The check fails for good | Missing or refused key, unknown provider or model, or 12 failed tries: correct it and test again in **Model** |

## What an agent is told

New jobs and replies start with the name, role and instructions of the agent. **Everyone who is signed in can read them**: put no secrets in them. They give the agent no extra tools or access. An older Worker leaves them out.

**Back up the settings folder before you go back to an older Controller.** It can refuse a settings file over 64 KiB. When it saves, it drops roles, instructions, computer names, pauses and agents without a saved model.
