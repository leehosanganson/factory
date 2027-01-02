# Tasks in a ticket

In **New ticket**, choose **Add a task** below the success criteria. Choose **Who** for each task instead of assigning the whole ticket. Press Enter to add another. The tasks stay in your draft until you create the ticket. **Start now** saves the whole list and starts the agents, not a separate run. With only people or nobody assigned, choose **Add to Todo**. A saved draft whose tasks you all remove also goes to Todo, unless you choose an agent.

Choose **Add a task** on a ticket. Write one line, choose **Who** and press Enter. A ticket holds up to 30 tasks, each for nobody, a person or an agent. Agent tasks need PostgreSQL and a compatible Worker.

- **When** waits for all earlier tasks by default. Choose **No wait** or select the tasks that must finish first. After a move, a task that waited for all earlier tasks waits for the ones above it now. Another choice stays, and so do the waits of a task that has started.
- Drag a task that has not started. On a touch screen, hold first. Escape cancels. You can also use Alt with the up or down arrow, or choose **Move up** or **Move down** from the task menu.
- **Start** gives agents their turns, one at a time. **Stop** pauses the list. Answer a question above the tasks. If a run fails, choose **Try again**.
- Choose **Complete task** when you finish your part. Somebody may need to start the agents again. Open tasks block approval and completion, even after merge.
- Removing a task passes its waits to the tasks that needed it. A task with runs cannot be removed: skip it.
- Agents can [append tasks](../reference/agent-results.md#new-notes-and-tickets) without approval. Each names its author. After ten additions by agents, including removed tasks, a person must assign the rest.
- Open agent tasks block assignment and direct runs except a requested pull request update while no task runs.
- Failed checks and requested changes on a task's pull request neither reopen it nor start corrections. A person arranges the fix.
- [Build and check](../reference/ticket-build-check.md) has separate correction rules and two read-only tasks.

API: [assign](../reference/ticket-assignment.md), [states](../reference/ticket-api.md).
