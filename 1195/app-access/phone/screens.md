# A person connects an agent with Project memory
phone, 412x839

## I press "Access"
presses "Read only"
picture 01.png
# dialog "Access"
h2 "Access" 380x20 at 16,655 16/600 --ink
option .assignee-option "Read only" chosen 380x44 below 12 x16 15/500 --ink on --accent-tint r7
option .assignee-option "Project memory" 380x44 below 0 x16 15/400 --ink r7
option .assignee-option "Read and write" 380x44 below 0 x16 15/400 --ink r7
colours --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41)

## I choose "Project memory" for my agent
presses "Project memory"
picture 02.png
# page "Add agent"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Users" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Add agent" 77x20 right 4 16/600 --ink
button "Factory runs it" 186x44 below 33 x20 15/600 --muted r7
button "I run it" chosen 186x44 right 0 15/600 --ink on --panel r7
label "Name" 380x72 below 28 x16 15/600 --ink
input "Clover" 380x44 over x16 y+14 16/400 --ink on --panel r7
label "Access" 380x20 below 16 x16 15/600 --ink
button .secondary "Project memory" 380x44 below 8 x16 16/400 --ink on --button-face r7
label "Projects" 380x20 below 16 x16 15/600 --ink
button .secondary "One project" 380x44 below 8 x16 16/400 --ink on --button-face r7
label "Project" 380x20 below 16 x16 15/600 --ink
button .secondary "Garden club" 380x44 below 8 x16 16/400 --ink on --button-face r7
p .muted "This agent acts as you. Only connect one you trust." 380x20 below 31 x16 15/400 --muted
button .secondary "Cancel" 75x44 below 31 x183 15/500 --ink on --button-face r7
button "Get command" 130x44 right 8 15/600 --panel on --action r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I press "Get command"
presses "Get command"
picture 03.png
# page "Add agent"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Users" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Add agent" 77x20 right 4 16/600 --ink
button "Factory runs it" 186x44 below 33 x20 15/600 --muted r7
button "I run it" chosen 186x44 right 0 15/600 --ink on --panel r7
h3 "Run this where works" 346x20 below 45 x33 14/600 --ink
bdi "Clover" 46x17 over x140 14/600 --ink
bdi "Project memory · Garden club" 193x17 below 2 x33 14/400 --muted
p .muted "Waiting for the first call…" 346x20 below 16 x33 15/400 --muted
group "claude mcp add --transport http factory https:/ / localhost:37253/ ui/ api/ mcp " (connect command) 346x128 below 15 x33 14/400 --ink on --sunk r4
button .icon-action "Copy connect command" 44x44 over x334 y-41 15/500 --ink-soft r7
summary "Not Claude Code?" 346x44 below 87 x33 15/400 --ink
p .shown-once "Shown only once." 346x20 below 4 x33 15/500 --warn
summary "AGENTS.md or CLAUDE.md" 346x44 below 4 x33 15/400 --ink
group "Call project_ memory first. Look up topics with search_ memory. Read matches wit" (project instructions) 346x108 below 8 x33 14/400 --ink on --sunk r4
button .icon-action "Copy project instructions" 44x44 over x334 y-31 15/500 --ink-soft r7
button .secondary "Done" 61x44 below 79 x33 15/500 --ink on --button-face r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --sunk=rgb(239,243,250) --warn=rgb(117,72,5)

## I copy the project instructions
presses "Copy project instructions"
picture 04.png
# page "Add agent"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Users" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Add agent" 77x20 right 4 16/600 --ink
button "Factory runs it" 186x44 below 33 x20 15/600 --muted r7
button "I run it" chosen 186x44 right 0 15/600 --ink on --panel r7
h3 "Run this where works" 346x20 below 45 x33 14/600 --ink
bdi "Clover" 46x17 over x140 14/600 --ink
bdi "Project memory · Garden club" 193x17 below 2 x33 14/400 --muted
p .muted "Waiting for the first call…" 346x20 below 16 x33 15/400 --muted
group "claude mcp add --transport http factory https:/ / localhost:37253/ ui/ api/ mcp " (connect command) 346x128 below 15 x33 14/400 --ink on --sunk r4
button .icon-action "Copy connect command" 44x44 over x334 y-41 15/500 --ink-soft r7
summary "Not Claude Code?" 346x44 below 87 x33 15/400 --ink
p .shown-once "Shown only once." 346x20 below 4 x33 15/500 --warn
summary "AGENTS.md or CLAUDE.md" 346x44 below 4 x33 15/400 --ink
group "Call project_ memory first. Look up topics with search_ memory. Read matches wit" (project instructions) 346x108 below 8 x33 14/400 --ink on --sunk r4
button .icon-action "Copied project instructions" 44x44 over x334 y-31 15/500 --ink-soft on --hover r7
button .secondary "Done" 61x44 below 79 x33 15/500 --ink on --button-face r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --sunk=rgb(239,243,250) --warn=rgb(117,72,5)

## my agent has only the three project memory tools
same screen

## my agent cannot write a ticket in "Garden club"
same screen
