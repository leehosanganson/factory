# Remove one of two joined computers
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

## I connect "desk" and "shelf" with separate codes
presses "Add a computer", "Add a computer"
picture 02.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 146x44 right 131 15/600 --accent on --hover r7
link .agent-row "computer Online" 380x64 below 17 x16 15/400 --ink
link .agent-row "desk Offline" 380x64 below 0 x16 15/400 --ink
link .agent-row "shelf Offline" 380x64 below 0 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open the computer "desk"
presses "desk Offline"
picture 03.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Compute" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
h2 "desk" 259x23 below 42 x72 18/600 --ink
span .compute-state "Offline" 57x18 right 8 14/400 --warn
button .danger-text "Remove computer" 164x44 below 63 x16 15/600 --bad r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --bad=rgb(148,46,66) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --warn=rgb(117,72,5)

## I press "Remove computer"
presses "Remove computer"
picture 04.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Compute" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
h2 "desk" 259x23 below 42 x72 18/600 --ink
span .compute-state "Offline" 57x18 right 8 14/400 --warn
strong "Remove desk ?" 105x19 below 63 x16 15/500 --ink
p "Its key will stop working and active runs will stop. Its agents stay." 380x40 below 16 x16 15/400 --ink
button .secondary "Cancel" 75x44 below 15 x16 15/500 --ink on --button-face r7
button .danger "Remove" 87x44 right 4 15/600 --panel on --bad r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## I press "Remove"
presses "Remove"
picture 05.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 146x44 right 131 15/600 --accent r7
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
link .agent-row "shelf Offline" 380x64 below 0 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## only shelf can still connect with its key
same screen

## I open the computer "computer"
presses "computer Claude Code Online"
picture 06.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Compute" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
h2 "computer" 208x23 below 42 x72 18/600 --ink
span .compute-state "Online" 56x18 right 8 14/400 --ok
button .icon-action "Rename compute" 44x44 right 8 15/500 --ink-soft r7
strong "Sandbox" 64x20 below 40 x16 15/500 --ink
span "Off" 304x20 right 12 15/400 --ink
strong "Active runs" 81x20 below 28 x16 15/500 --ink
span "0" 287x20 right 12 15/400 --ink
strong "New work" 70x20 below 34 x16 15/500 --ink
button .secondary "Pause" 68x44 right 242 15/500 --ink on --button-face r7
h3 "Agent harnesses" 380x20 below 32 x16 15/600 --ink
strong "Claude Code" 94x20 below 22 x16 15/500 --ink
span .agent-state "Ready" 274x18 right 12 14/400 --ok
h3 "Agents" 380x20 below 39 x16 15/600 --ink
link .agent-row "CC Claude Code" 380x52 below 8 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73)

## the shared computer has no removal button
same screen
