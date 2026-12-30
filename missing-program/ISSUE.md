<!-- Title: See which computer needs a missing or newer program -->

## Why

On 30 December 2026, we saw two failed tests on a ticket because the Worker's computer lacked `cmp`. Later that day, another check stopped because Go 1.26.11 was too old for the project, and the agent could not run `make test-changed` either. Both changes were sound, but someone had to read the logs, find the computer and fix its setup.

## User stories

**As a** ticket reviewer, **I want to** see what stopped a check, **so that** I know whether to ask for a change to the work or to the computer.

- [ ] Given the Worker confirms that `cmp` is missing where the check ran, when I read the result, then the summary counts a setup problem instead of a failed test and the row says “cmp missing on Spruce” with the output open below it.
- [ ] Given the project requires Go 1.26.12 or later, when Go 1.26.11 stops the check, then I see the computer, the installed version and the minimum version together.
- [ ] Given a test also failed, when I read the summary, then I still see the failure count and can read the failed test's output.

**As a** Worker owner, **I want to** see what each computer still needs, **so that** I can fix the right one and tell when the fix worked.

- [ ] Given I can manage Compute, when I select the computer name in the result, then I land on that computer in **Settings > Compute** and see its missing or outdated programs under **Project checks**.
- [ ] Given two checks found the same missing program there, when I reopen Compute, then I see one entry for that problem, even if the computer has restarted.
- [ ] Given I fixed one problem, when a later check that needs that program passes on the same computer in the same environment, then only that problem disappears. The original ticket keeps its result and log.

## Mock-up

**New parts:** A setup count and a reason above the existing log link the ticket to a short list on the computer, so the owner need not search for it.

**Figure 1.** From the ticket to the computer (drawing, 4.6 seconds).

![Open Spruce from the check result](PICTURE:checks.webp)

**Figure 2.** Ticket results. One check cannot find `cmp`; another needs a newer Go.

| Computer | iPad | Phone |
| --- | --- | --- |
| ![Missing cmp, light](PICTURE:ticket-desktop-light.png) | ![Missing cmp, light](PICTURE:ticket-ipad-light.png) | ![Missing cmp, light](PICTURE:ticket-phone-light.png) |
| ![Go too old, dark](PICTURE:ticket-desktop-dark.png) | ![Go too old, dark](PICTURE:ticket-ipad-dark.png) | ![Go too old, dark](PICTURE:ticket-phone-dark.png) |

**Figure 3.** Compute. The computer is online, but both problems remain.

| Computer | iPad | Phone |
| --- | --- | --- |
| ![Spruce, light](PICTURE:compute-desktop-light.png) | ![Spruce, light](PICTURE:compute-ipad-light.png) | ![Spruce, light](PICTURE:compute-phone-light.png) |
| ![Spruce, dark](PICTURE:compute-desktop-dark.png) | ![Spruce, dark](PICTURE:compute-ipad-dark.png) | ![Spruce, dark](PICTURE:compute-phone-dark.png) |

Design file: [Factory UI and the check results](PICTURE:checks.fig)

## Not included

Installing programs, changing the base Worker setup (#1124), branch naming (#1126), retrying work automatically or diagnosing an agent's chat messages. This changes how Factory explains a check, not whether it passed, blocks publication or requires confirmation.

## Edge Cases

| Case | What should happen |
| --- | --- |
| A project script misspells a command, prints a lookalike message or exits with code 127. | Text or an exit code alone is not proof. Without confirmation from the Worker about a known program in the check's environment, keep the existing failure and add nothing to Compute. |
| A single check reports both a failed test and a setup problem. | Keep the failure visible. Never replace it with a setup count. |
| The evidence is incomplete, the Worker is older or the cause is unclear. | Keep today's result. Do not guess from the last line of the log. |
| The computer is renamed, a different computer passes, or an unrelated check passes or skips. | Follow the original computer, not its name. Keep the warning until a relevant check passes there. |
| A program is missing only in a sandbox. | Identify the affected environment on the computer. A pass outside it does not clear the warning. |
| Access is limited or output was withheld. | Respect existing permissions and redaction. Only link to Compute for people who can open it. Never copy project output, commands or private paths into Compute. |

## Done when

- [ ] Every check above is true in the running app.
- [ ] A user journey in `frontend/journeys` covers each story, including an uncertain failure and clearing one of two problems.
- [ ] The result looks like the mock-up, or this issue says what changed and why.
- [ ] The Worker and web app guides explain what Factory can confirm and when a warning disappears.
