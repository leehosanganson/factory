# Drawing 1299 - Start when a check finds something
computer, 1280x720

## I see the daily time
picture 01.png
# dialog "Edit schedule"
h2 "Edit schedule" 102x20 at 376,179 16/600 --ink
span "Schedule" 58x18 right 332 13/400 --muted
textarea "Check the links" 528x128 below 10 x16 14/400 --ink on --panel r7
label "Days" 59x30 below 28 x16 14/600 --accent r7
label "Hourly" 68x30 right 0 14/500 --ink-soft r7
label "Custom" 76x30 right 0 14/500 --ink-soft r7
button "M" (Monday) chosen 32x32 below 12 x16 14/600 --panel on --action r50
button "T" (Tuesday) chosen 32x32 right 4 14/600 --panel on --action r50
button "W" (Wednesday) chosen 32x32 right 4 14/600 --panel on --action r50
button "T" (Thursday) chosen 32x32 right 4 14/600 --panel on --action r50
button "F" (Friday) chosen 32x32 right 4 14/600 --panel on --action r50
button "S" (Saturday) chosen 32x32 right 12 14/600 --panel on --action r50
button "S" (Sunday) chosen 32x32 right 4 14/600 --panel on --action r50
input "09:00" 124x30 right 12 14/400 --ink on --panel r7
button .icon-action "Time zone" 30x30 right 12 14/500 --ink-soft r7
time "time" 67x17 right 4 14/400 --ink-soft
button .secondary "Garden club" 258x30 below 20 x16 14/400 --ink on --button-face r7
button .assignee-trigger "WR Writer" (Assignee: Writer) 258x30 right 12 14/500 --ink on --button-face r7
button .secondary "Cancel" 73x30 below 37 x16 14/500 --ink on --button-face r7
button "Save schedule" 130x30 right 325 14/600 --panel on --action r7
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I save the link schedule
presses "Save schedule"
picture 02.png
# page "Schedules"
link .brand "Factory" (Factory home) 104x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 47 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" chosen 181x30 below 0 x12 14/500 --ink on --hover r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Settings" 181x30 below 290 x12 14/400 --ink-soft r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
h1 "Schedules" 79x20 right 32 y-667 16/600 --ink
button .icon-action "Refresh" 30x30 right 784 14/500 --ink-soft r7
button .page-create "New schedule" 126x30 right 8 14/600 --accent r7
p "Schedule updated." 124x20 below 626 x680 14/400 --ink
button .schedule-open "Check the links" 480x20 over x286 y-598 14/500 --ink r7
span .schedule-project "Garden club" 480x18 below 2 x286 13/400 --muted
i "M" 18x20 right 12 y-11 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "T" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "W" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "T" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "F" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "S" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "S" 18x20 right 2 13/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
span "9:00 AM" 156x18 right 12 y-9 13/400 --ink
span .schedule-next "Next: tomorrow" 156x18 below 0 x928 13/400 --muted
link .assignee-link "WR" (Writer) 24x24 right 12 y-9 14/400 rgb(0,0,238)
switch .schedule-switch "Run on schedule: Check the links" chosen 44x30 right 12 14/600 --panel r7
button .icon-action "More for Check the links" 30x30 right 12 14/500 --ink-soft r7
h2 "Templates" 960x20 below 26 x258 16/600 --ink
p .muted "No templates yet." 960x20 below 14 x258 14/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)
