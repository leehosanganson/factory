# Ticket board

**Mine** (default) lists tickets you submitted or own. **Everyone** includes others' tickets in projects you can open; listing does not grant [private run access](../reference/web-proxy.md#ticket-access).

## Lanes

| Lane | Rule |
| --- | --- |
| Backlog | Not a lane. A list beside Todo, or a sheet on a narrow screen, opened by the **Backlog** button with its count above the lanes. Move a ticket between it and Todo by drag, the card menu or the arrow keys |
| Todo | No run. Add to Todo keeps a person but drops selected agents |
| Working | Human work, queued, running or waiting for delivery or checks |
| Needs you | For the submitter and owner: question, interrupted run or delivery decision. See [who acts next](people.md#who-acts-next). Others see a question as Working |
| Ready to review | Finished, not approved. Not proof of passing checks |
| Run failed | Open failure for the holder. Others' failures appear under Done |
| Stopped | Cancellation may still be in progress |
| Done | Completed or approved |

## Assignment

- Submitter, current owner or operator can assign and set dates or criteria. **Assigning an agent to an idle open ticket can start work immediately.** New tickets suggest the only agent or Any agent. An offline Worker can leave work queued; unknown or removed folders are refused.
- Starting an agent makes you owner unless someone explicitly set or cleared ownership. Choosing a person or nobody on an ordinary ticket clears the agent. Changing just the reviewer keeps it. Reassignment ends the old owner's assignment-based access, even to runs they started.
- Moving your Todo to Working starts it or asks for assignment. Choosing another person leaves it in Todo. Move human work back without changing ownership. Dragging never stops, completes, merges or approves. Undoing assignment never starts an agent.

## Order and filters

| Field | Rule |
| --- | --- |
| Pages | 50 newest admissions first. Refresh returns to newest page. Filters, search and waiting counts cover loaded cards only; reload resets filters |
| Manual (default) | Shared order within lanes; unmoved newest first. Only manual allows reordering. Your questions first in every sort |
| Other sorts | Earliest due or highest priority first. Missing values last, manual order breaks ties |
| Priority; labels | Urgent, High, Medium, Low; 5 labels of 24 characters each |
| Owner; due | Anyone and any date by default. Start ≤ due. Local calendar days. Overdue excludes Done only; next 7 days includes today through day 7, even finished tickets |

## Drafts

- **Drafts and unsent text live in one browser tab. Closing the tab loses them.**
- New ticket timeout: 30 seconds. Order, priority and label changes time out after 15 seconds. Check the server state before repeating a change.
- Saved drafts create no ticket. Retry the same draft after a lost reply to reuse its keys. Discard never cancels accepted work.
- Blocked storage: drafts last only on this page. Reload loses quick Todo entries, unaccepted live edits and unfinished hand-off text. Signing out clears drafts and pending moves. After sign-out elsewhere, return as the same person in this tab; switching users clears drafts.

## Saved requests

| Templates | Rule |
| --- | --- |
| Visibility | Shared task and agent with anyone who can open the project. Do not save private text. Missing agent defaults to Any agent |
| Changes | Creator or operator; shared credential cannot write |
| Limits | 500 per server. Name 1–80 characters; normal task limit. Memory loses templates on restart |
