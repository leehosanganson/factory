# Add a computer to Factory
phone, 412x839

## I open Compute in Settings
picture 01.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --hover r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 146x44 right 131 15/600 --accent r7
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Add a computer"
presses "Add a computer"
picture 02.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
code "factory worker join https://factory.test:41155" (Command) 308x40 below 39 x28 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
code "[one-time code]" (Code) 308x20 below 29 x28 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Waiting for the computer…"
same screen

## 15 minutes pass without a connection
picture 03.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
strong .join-expired "Code too old" 92x20 below 49 x16 15/500 --warn
button .secondary "Get new code" 124x44 right 164 15/500 --ink on --button-face r7
link .agent-row "computer Claude Code Online" 380x64 below 25 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --warn=rgb(117,72,5)

## I read "Code too old"
same screen

## I press "Get new code"
presses "Get new code"
picture 04.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
code "factory worker join https://factory.test:41155" (Command) 308x40 below 39 x28 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
code "[one-time code]" (Code) 308x20 below 29 x28 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy command"
presses "Copy command"
picture 05.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
code "factory worker join https://factory.test:41155" (Command) 308x40 below 39 x28 15/400 --ink
button .icon-action "Copied" 44x44 right 8 15/500 --ink-soft on --hover r7
code "[one-time code]" (Code) 308x20 below 29 x28 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy code"
presses "Copy code"
picture 06.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
code "factory worker join https://factory.test:41155" (Command) 308x40 below 39 x28 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
code "[one-time code]" (Code) 308x20 below 29 x28 15/400 --ink
button .icon-action "Copied" 44x44 right 8 15/500 --ink-soft on --hover r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I use the new code on "mac-mini"
same screen

## mac-mini connects with Claude Code ready and Pi needing a login
picture 07.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 146x44 right 131 15/600 --accent r7
link .agent-row "mac-mini Online" 380x48 below 29 x16 15/400 --ink
strong "Claude Code" 94x20 below 27 x48 15/500 --ink
span "Ready" 42x18 right 212 14/400 --ok
strong "Pi" 13x20 below 29 x48 15/500 --ink
span "Needs a login" 90x18 right 245 14/400 --warn
button "Create a ticket" 134x44 below 51 x16 15/600 --panel on --action r7
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## I press "Create a ticket"
presses "Create a ticket"
picture 08.png
# dialog "New ticket"
h2 "New ticket" 77x20 at 16,482 15/600 --ink
button .icon-action "Ticket privacy" 44x44 right 211 15/500 --ink-soft r7
button .icon-action "Cancel" 44x44 right 4 15/500 --ink-soft r7
textarea "Ticket title" 380x48 below 8 x16 16/600 --ink
textarea "Description" 380x56 below 12 x16 16/400 --ink r7
button .secondary "Garden" 127x44 below 12 x16 16/400 --ink on --button-face r7
button .assignee-trigger "AA Any agent" (Assignee: Any agent) 245x44 right 8 15/500 --ink on --button-face r7
button .icon-action "Add success criteria" 44x44 below 8 x16 15/500 --ink-soft r7
button .secondary "Due" 52x44 right 8 15/500 --ink on --button-face r7
button .secondary "Priority" 76x44 right 8 15/500 --ink on --button-face r7
button .secondary "Labels" 71x44 right 8 15/500 --ink on --button-face r7
button .secondary "Save draft" 100x44 below 33 x16 15/500 --ink on --button-face r7
button .secondary "Add unassigned" 148x44 right 33 15/600 --ink on --button-face r7
button "Start now" 95x44 right 4 15/600 --panel on --action r7
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --panel=rgb(255,255,255)

## I see the new ticket form
same screen

## I try to add a computer on a localhost server
presses "Add a computer"
picture 09.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .icon-action "Cancel" 44x44 right 233 15/500 --ink-soft r7
strong "Other computers can’t reach localhost." 380x20 below 29 x16 15/500 --ink
span "Set to a name they can reach." 380x20 below 12 x16 15/400 --ink
code "FACTORY_UI_HOSTNAME" 169x20 over x44 15/400 --ink
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
link .agent-row "mac-mini Claude Code, Pi Online" 380x64 below 0 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Other computers can’t reach localhost."
same screen
