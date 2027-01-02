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
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,189 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "Do this on the computer where agents should work." 508x20 below 16 x16 14/400 --ink
link "Install Factory" 88x17 below 17 x48 14/400 --accent
span "Run this command to connect it" 202x17 below 19 x48 14/400 --ink
code "factory worker join https://factory.test:37815" (Command) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 476x37 below 12 x48 13/400 --muted
code "--no-sandbox" 92x17 over x143 y-9 13/400 --muted
span "Enter this code when it asks" 181x17 below 36 x48 14/400 --ink
code "[one-time code]" (Code) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x16 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 225 13/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Waiting for the computer…"
same screen

## 15 minutes pass without a connection
same screen

## the code is too old
picture 03.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,210 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "Do this on the computer where agents should work." 508x20 below 16 x16 14/400 --ink
link "Install Factory" 88x17 below 17 x48 14/400 --accent
span "Run this command to connect it" 202x17 below 19 x48 14/400 --ink
code "factory worker join https://factory.test:37815" (Command) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 476x37 below 12 x48 13/400 --muted
code "--no-sandbox" 92x17 over x143 y-9 13/400 --muted
span "Enter this code when it asks" 181x17 below 36 x48 14/400 --ink
strong "Code too old" 89x20 below 15 x48 14/500 --warn
button .secondary "Get new code" 122x30 right 265 14/500 --ink on --button-face r7
colours --accent=rgb(48,76,174) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --warn=rgb(117,72,5)

## I press "Get new code"
presses "Get new code"
picture 04.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,189 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "Do this on the computer where agents should work." 508x20 below 16 x16 14/400 --ink
link "Install Factory" 88x17 below 17 x48 14/400 --accent
span "Run this command to connect it" 202x17 below 19 x48 14/400 --ink
code "factory worker join https://factory.test:37815" (Command) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 476x37 below 12 x48 13/400 --muted
code "--no-sandbox" 92x17 over x143 y-9 13/400 --muted
span "Enter this code when it asks" 181x17 below 36 x48 14/400 --ink
code "[one-time code]" (Code) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x16 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 225 13/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy command"
presses "Copy command"
picture 05.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,189 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "Do this on the computer where agents should work." 508x20 below 16 x16 14/400 --ink
link "Install Factory" 88x17 below 17 x48 14/400 --accent
span "Run this command to connect it" 202x17 below 19 x48 14/400 --ink
code "factory worker join https://factory.test:37815" (Command) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copied" 30x30 right 8 14/500 --ink-soft on --raised-hover r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 476x37 below 12 x48 13/400 --muted
code "--no-sandbox" 92x17 over x143 y-9 13/400 --muted
span "Enter this code when it asks" 181x17 below 36 x48 14/400 --ink
code "[one-time code]" (Code) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy code" 30x30 right 8 14/500 --ink-soft r7
span "Waiting for the computer…" 163x18 below 20 x16 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 225 13/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --raised-hover=rgb(235,240,248)

## I press "Copy code"
presses "Copy code"
picture 06.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,189 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "Do this on the computer where agents should work." 508x20 below 16 x16 14/400 --ink
link "Install Factory" 88x17 below 17 x48 14/400 --accent
span "Run this command to connect it" 202x17 below 19 x48 14/400 --ink
code "factory worker join https://factory.test:37815" (Command) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copy command" 30x30 right 8 14/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 476x37 below 12 x48 13/400 --muted
code "--no-sandbox" 92x17 over x143 y-9 13/400 --muted
span "Enter this code when it asks" 181x17 below 36 x48 14/400 --ink
code "[one-time code]" (Code) 422x20 below 19 x60 14/400 --ink
button .icon-action "Copied" 30x30 right 8 14/500 --ink-soft on --raised-hover r7
span "Waiting for the computer…" 163x18 below 20 x16 13/400 --ink
span .muted "Valid for 15 minutes" 120x18 right 225 13/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --raised-hover=rgb(235,240,248)

## I use the new code on "mac-mini"
same screen

## I read "Waiting for mac-mini to start…"
picture 07.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,311 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "joined. Now start it there, with the line that the command printed." 508x20 below 16 x16 14/400 --ink
strong "mac-mini" 64x17 over x16 14/500 --ink
span "Waiting for mac-mini to start…" 186x18 below 18 x16 13/400 --ink
colours --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73)

## I start Factory on "mac-mini"
same screen

## mac-mini connects with Claude Code ready and Pi needing a login
picture 08.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,255 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "is connected." 508x20 below 16 x16 14/400 --ink
strong "mac-mini" 64x17 over x16 14/500 --ink
strong "Claude Code" 90x20 below 29 x16 14/500 --ink
span "Ready" 406x20 right 12 14/400 --ink
strong "Pi" 13x20 below 22 x16 14/500 --ink
span "Needs a login" 483x20 right 12 14/400 --ink
button .secondary "Done" 61x30 below 27 x355 14/500 --ink on --button-face r7
button "New ticket" 100x30 right 8 14/600 --panel on --action r7
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --panel=rgb(255,255,255)

## I press "New ticket" in the window
presses "New ticket"
picture 09.png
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
picture 10.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 386,318 16/600 --ink
button .icon-action "Close" 30x30 right 356 y+4 14/500 --ink-soft r7
p "under a name they can reach." 508x40 below 16 x16 14/400 --ink
strong "Other computers can’t reach localhost." 269x17 over x16 y-10 14/500 --ink
link "Share this server" 110x17 right 4 14/400 --accent
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73)

## I learn that other computers cannot reach it
same screen
