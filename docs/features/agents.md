# Agents

The operator manages agents Factory runs. For an agent you run yourself, use [personal connections](../guides/connected-agents.md).

## Adding and removing agents

| In Users | Effect |
| --- | --- |
| Add | Choose a computer and harness (agent program). Up to 16 added agents. Setups that require an explicit model cannot host additional agents |
| Change setup | Keeps tickets and assignments, starts a new session. Check readiness; select the old setup again if needed. Original Worker agents cannot move |
| Edit profile | Name up to 40 characters, initials up to 2 letters or digits, responsibility one line up to 80 characters, instructions up to 4,000. Update older Workers to pass instructions |
| Remove | Current work finishes. Waiting tickets and schedules need reassignment |

- Members can see the setup and readiness but cannot change them. A running ticket is visible only with ticket access.
- Profile drafts stay in this tab across reload, never keys. Losing access discards the draft.
- [Tools and skills](../reference/agent-adapters.md#publish-tools-and-skills) lists what the owner shares. Without one identifiable setup and a fresh report (under 15 seconds), availability is unknown, not proof of a missing tool.

## Compute

| Operator action | Rule |
| --- | --- |
| [Add a computer](../guides/add-a-computer.md) | Trust the machine first. Join code works once for 15 minutes; closing the window does not revoke it. Enter it at the prompt, not on the command line |
| Pause or resume a computer | Current work finishes. Queued work that only a paused computer can take waits until an admin resumes it |
| Remove computer | Revokes a joined computer's key even for active runs. Added agents remain. Not available for shared-secret connections |
| Forget compute | Clears settings for offline machines with no join key or agents. Remove agents first |

## An agent's model

- Added agents use the harness default. For original agents, select a supported default or a service and model. See [Worker restrictions](../reference/managed-agents.md).
- **Selecting a model saves it and sends a test that may cost money.** Check which other agents share a saved key before replacing or deleting it. Members cannot manage keys.
- A failed test does not replace a working model. Without a ready agent, queued tasks wait. If no confirmed agent remains or the Worker refuses work, check for an unsent draft.
- On older single-agent setups, a restart, new choice or failure can cancel automatic confirmation. Retry or confirm a passed test not put into use. A restarted Worker can need its own test even while another serves the model. See [trying another model](../reference/managed-agents.md#trying-another-model).
