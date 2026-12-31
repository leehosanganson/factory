# First start on a home server
phone, 412x839

## I open the one-time link
picture 01.png
# page "Choose your password"
link .brand "Factory" 105x44 at 153,278 18/600 --ink
h1 "Choose your password" 338x20 below 16 x37 16/600 --ink
label "New password" 338x20 below 24 x37 14/500 --ink
input "" 338x44 below 8 x37 16/400 --ink on --panel r7
button .icon-action "Show new password" 44x44 over x329 15/500 --ink-soft r7
span "At least 16 characters" 150x20 below 20 x37 15/400 --muted
button "Set password" 338x44 below 24 x37 15/600 --panel on --action r7
colours --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I choose my password
picture 02.png
# page "Choose your password"
link .brand "Factory" 105x44 at 153,278 18/600 --ink
h1 "Choose your password" 338x20 below 16 x37 16/600 --ink
label "New password" 338x20 below 24 x37 14/500 --ink
input "••••••••" 338x44 below 8 x37 16/400 --ink on --panel r7
button .icon-action "Show new password" 44x44 over x329 15/500 --ink-soft r7
span "At least 16 characters" 150x20 below 20 x37 15/400 --muted
button "Set password" 338x44 below 24 x37 15/600 --panel on --action r7
colours --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I press "Set password"
presses "Set password"
picture 03.png
# page "Board"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" chosen 76x44 right 4 15/400 --accent on --accent-tint r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" 76x44 right 4 15/600 --muted r12
h1 "Board" 45x20 over x16 y-787 16/600 --ink
button .icon-action "Search Factory" 44x44 right 147 15/500 --ink-soft r7
link .icon-action "This week" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Refresh" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Filter" 44x44 right 4 15/500 --ink-soft r7
h2 "Get started" 85x20 below 29 x16 16/600 --ink
link "See all setup steps" 134x44 right 161 15/500 --accent
span .next "Agent" 45x19 below 9 x48 15/600 --ink
button .setup-primary "Use Claude Code" 348x44 below 9 x48 15/600 --panel on --action r7
span "Project" 50x19 below 17 x48 15/500 --ink-soft
button .start-choice-card "New project" 348x44 below 9 x48 15/500 --ink on --panel r7
button .quiet "Backlog 0" 75x44 below 48 x16 14/400 --ink-soft r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --action=rgb(57,86,196) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## the next step is "Agent"
same screen
