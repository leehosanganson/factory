# Add a computer to Factory
computer, 1280x720

## I open Compute in Settings
picture 01.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 136x30 right 795 14/600 --accent r7
link .agent-row "computer Claude Code Online" 960x56 below 20 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Add a computer"
presses "Add a computer"
picture 02.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
code "factory worker join https://factory.test:42457" (Command) 902x20 below 45 x270 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
code "[one-time code]" (Code) 902x20 below 22 x270 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x258 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 677 13/400 --muted
link .agent-row "computer Claude Code Online" 960x56 below 17 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Waiting for the computer…"
same screen

## 15 minutes pass without a connection
picture 03.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
strong .join-expired "Code too old" 89x20 below 45 x258 14/500 --warn
button .secondary "Get new code" 122x30 right 749 14/500 --ink on --button-face r7
link .agent-row "computer Claude Code Online" 960x56 below 25 x258 14/400 --ink
colours --accent=rgb(48,76,174) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --warn=rgb(117,72,5)

## I read "Code too old"
same screen

## I press "Get new code"
presses "Get new code"
picture 04.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
code "factory worker join https://factory.test:42457" (Command) 902x20 below 45 x270 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
code "[one-time code]" (Code) 902x20 below 22 x270 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x258 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 677 13/400 --muted
link .agent-row "computer Claude Code Online" 960x56 below 17 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy command"
presses "Copy command"
picture 05.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
code "factory worker join https://factory.test:42457" (Command) 902x20 below 45 x270 14/400 --ink
button .icon-action "Copied" 30x30 right 8 14/500 --ink-soft on --hover r7
code "[one-time code]" (Code) 902x20 below 22 x270 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x258 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 677 13/400 --muted
link .agent-row "computer Claude Code Online" 960x56 below 17 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy code"
presses "Copy code"
picture 06.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
code "factory worker join https://factory.test:42457" (Command) 902x20 below 45 x270 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
code "[one-time code]" (Code) 902x20 below 22 x270 14/400 --ink
button .icon-action "Copied" 30x30 right 8 14/500 --ink-soft on --hover r7
span "Waiting for the computer…" 163x18 below 20 x258 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 677 13/400 --muted
link .agent-row "computer Claude Code Online" 960x56 below 17 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I use the new code on "mac-mini"
same screen

## mac-mini connects with Claude Code ready and Pi needing a login
picture 07.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 136x30 right 795 14/600 --accent r7
link .agent-row "mac-mini Online" 960x42 below 32 x258 14/400 --ink
strong "Claude Code" 90x20 below 24 x290 14/500 --ink
span "Ready" 38x18 right 800 13/400 --ok
strong "Pi" 13x20 below 23 x290 14/500 --ink
span "Needs a login" 85x18 right 831 13/400 --warn
button "Create a ticket" 130x30 below 48 x258 14/600 --panel on --action r7
link .agent-row "computer Claude Code Online" 960x56 below 17 x258 14/400 --ink
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## I press "Create a ticket"
presses "Create a ticket"
picture 08.png
# dialog "New ticket"
h2 "New ticket" 73x20 at 334,234 14/600 --ink
button .icon-action "Ticket privacy" 30x30 right 475 14/500 --ink-soft r7
button .icon-action "Cancel" 30x30 right 4 14/500 --ink-soft r7
textarea "Ticket title" 612x48 below 8 x24 16/600 --ink
textarea "Description" 612x60 below 12 x24 14/400 --ink r7
button .secondary "Garden" 123x30 below 12 x24 14/400 --ink on --button-face r7
button .assignee-trigger "AA Any agent" (Assignee: Any agent) 180x30 right 8 14/500 --ink on --button-face r7
button .icon-action "Add success criteria" 30x30 right 8 14/500 --ink-soft r7
button .secondary "Due" 52x30 right 8 14/500 --ink on --button-face r7
button .secondary "Priority" 73x30 right 8 14/500 --ink on --button-face r7
button .secondary "Labels" 71x30 right 8 14/500 --ink on --button-face r7
button .secondary "Save draft" 96x30 below 33 x24 14/500 --ink on --button-face r7
button .secondary "Add unassigned" 138x30 right 277 14/600 --ink on --button-face r7
button "Start now" 93x30 right 8 14/600 --panel on --action r7
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --panel=rgb(255,255,255)

## I see the new ticket form
same screen

## I try to add a computer on a localhost server
presses "Add a computer"
picture 09.png
# page "Compute"
link .brand "Factory" (Factory home) 92x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 29 14/500 --ink-soft r7
button .icon-action "Fold sidebar" 30x30 right 0 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 286 x12 14/500 --ink on --hover r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 30x30 right 901 14/500 --ink-soft r7
strong "Other computers can’t reach localhost." 960x20 below 32 x258 14/500 --ink
span "Set to a name they can reach." 960x20 below 12 x258 14/400 --ink
code "FACTORY_UI_HOSTNAME" 157x18 over x284 14/400 --ink
link .agent-row "computer Claude Code Online" 960x56 below 18 x258 14/400 --ink
link .agent-row "mac-mini Claude Code, Pi Online" 960x56 below 0 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Other computers can’t reach localhost."
same screen
