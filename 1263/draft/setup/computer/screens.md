# First start on a home server
computer, 1280x720

## I open the one-time link
picture 01.png
# page "Choose your password"
link .brand "Factory" 105x44 at 587,221 18/600 --ink
h1 "Choose your password" 354x20 below 24 x463 16/600 --ink
label "New password" 354x20 below 24 x463 14/500 --ink
input "" 354x44 below 8 x463 14/400 --ink on --panel r7
button .icon-action "Show new password" 30x44 over x785 14/500 --ink-soft r7
span "At least 16 characters" 142x20 below 20 x463 14/400 --muted
button "Set password" 354x30 below 24 x463 14/600 --panel on --action r7
colours --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I choose my password
picture 02.png
# page "Choose your password"
link .brand "Factory" 105x44 at 587,221 18/600 --ink
h1 "Choose your password" 354x20 below 24 x463 16/600 --ink
label "New password" 354x20 below 24 x463 14/500 --ink
input "••••••••" 354x44 below 8 x463 14/400 --ink on --panel r7
button .icon-action "Show new password" 30x44 over x785 14/500 --ink-soft r7
span "At least 16 characters" 142x20 below 20 x463 14/400 --muted
button "Set password" 354x30 below 24 x463 14/600 --panel on --action r7
colours --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I press "Set password"
presses "Set password"
picture 03.png
# page "Board"
link .brand "Factory" (Factory home) 104x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 47 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" chosen 181x30 below 0 x12 14/500 --ink on --hover r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Settings" 181x30 below 290 x12 14/400 --ink-soft r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
h1 "Board" 45x20 right 32 y-667 16/600 --ink
link .icon-action "This week" 30x30 right 775 14/500 --ink-soft r7
button .icon-action "Refresh" 30x30 right 8 14/500 --ink-soft r7
button .icon-action "Filter" 30x30 right 8 14/500 --ink-soft r7
button .quiet "Backlog 0" 93x30 right 8 14/500 --ink-soft r7
h2 "Get started" 85x20 below 32 x225 16/600 --ink
link "See all setup steps" 133x44 right 486 14/500 --accent
span .next "Agent" 40x17 below 22 x257 14/600 --ink
button .setup-primary "Use Claude Code" 148x30 right 484 14/600 --panel on --action r7
span "Project" 48x17 below 37 x257 14/500 --ink-soft
button .start-choice-card "New project" 111x44 right 513 14/500 --ink on --panel r7
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## the next step is "Agent"
same screen
