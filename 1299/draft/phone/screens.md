# Drawing 1299 - Start when a check finds something
phone, 412x839

## I see the daily time
picture 01.png
# dialog "Edit schedule"
h2 "Edit schedule" 102x20 at 16,146 16/600 --ink
span "Schedule" 62x18 right 180 14/400 --muted
textarea "Check the links" 380x48 below 17 x16 16/400 --ink on --panel r7
label "Days" 62x44 below 28 x16 15/600 --accent r7
label "Hourly" 71x44 right 0 15/500 --ink-soft r7
label "Custom" 79x44 right 0 15/500 --ink-soft r7
button "M" (Monday) chosen 44x44 below 12 x16 15/600 --panel on --action r50
button "T" (Tuesday) chosen 44x44 right 12 15/600 --panel on --action r50
button "W" (Wednesday) chosen 44x44 right 12 15/600 --panel on --action r50
button "T" (Thursday) chosen 44x44 right 12 15/600 --panel on --action r50
button "F" (Friday) chosen 44x44 right 12 15/600 --panel on --action r50
button "S" (Saturday) chosen 44x44 right 12 15/600 --panel on --action r50
button "S" (Sunday) chosen 44x44 right 12 15/600 --panel on --action r50
input "09:00" 146x44 below 8 x16 16/400 --ink on --panel r7
button .icon-action "Time zone" 44x44 right 12 15/500 --ink-soft r7
time "time" 70x19 right 4 15/400 --ink-soft
button .secondary "Garden club" 380x44 below 25 x16 16/400 --ink on --button-face r7
button .assignee-trigger "WR Writer" (Assignee: Writer) 380x44 below 12 x16 15/500 --ink on --button-face r7
span .muted "Starts" 90x20 below 45 x16 15/400 --muted
label "Every time" 274x44 right 16 y-17 15/400 --ink
input "on" chosen 13x44 over x122 16/400 --ink on --panel
label "When the project changed" 274x44 below 8 x122 15/400 --ink
input "on" 13x44 over x122 16/400 --ink on --panel
label "When a check finds something" 274x44 below 8 x122 15/400 --ink
input "on" 13x44 over x122 16/400 --ink on --panel
button .secondary "Cancel" 380x44 below 37 x16 15/500 --ink on --button-face r7
button "Save schedule" 380x44 below 8 x16 15/600 --panel on --action r7
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I choose the link command
presses "When a check finds something"
picture 02.png
# dialog "Edit schedule"
h2 "Edit schedule" 102x20 at 16,102 16/600 --ink
span "Schedule" 62x18 right 180 14/400 --muted
textarea "Check the links" 380x48 below 17 x16 16/400 --ink on --panel r7
label "Days" 62x44 below 28 x16 15/600 --accent r7
label "Hourly" 71x44 right 0 15/500 --ink-soft r7
label "Custom" 79x44 right 0 15/500 --ink-soft r7
button "M" (Monday) chosen 44x44 below 12 x16 15/600 --panel on --action r50
button "T" (Tuesday) chosen 44x44 right 12 15/600 --panel on --action r50
button "W" (Wednesday) chosen 44x44 right 12 15/600 --panel on --action r50
button "T" (Thursday) chosen 44x44 right 12 15/600 --panel on --action r50
button "F" (Friday) chosen 44x44 right 12 15/600 --panel on --action r50
button "S" (Saturday) chosen 44x44 right 12 15/600 --panel on --action r50
button "S" (Sunday) chosen 44x44 right 12 15/600 --panel on --action r50
input "09:00" 146x44 below 8 x16 16/400 --ink on --panel r7
button .icon-action "Time zone" 44x44 right 12 15/500 --ink-soft r7
time "time" 70x19 right 4 15/400 --ink-soft
button .secondary "Garden club" 380x44 below 25 x16 16/400 --ink on --button-face r7
button .assignee-trigger "WR Writer" (Assignee: Writer) 380x44 below 12 x16 15/500 --ink on --button-face r7
span .muted "Starts" 90x20 below 45 x16 15/400 --muted
label "Every time" 274x44 right 16 y-17 15/400 --ink
input "on" 13x44 over x122 16/400 --ink on --panel
label "When the project changed" 274x44 below 8 x122 15/400 --ink
input "on" 13x44 over x122 16/400 --ink on --panel
label "When a check finds something" 274x44 below 8 x122 15/400 --ink
input "on" chosen 13x44 over x122 16/400 --ink on --panel
label .muted "Command" 90x20 below 13 x16 15/500 --muted
input "make links" 274x44 right 16 16/400 --ink on --panel r7
button .secondary "Cancel" 380x44 below 37 x16 15/500 --ink on --button-face r7
button "Save schedule" 380x44 below 8 x16 15/600 --panel on --action r7
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I save the link schedule
presses "Save schedule"
picture 03.png
# page "Schedules"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent on --hover r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
h1 "Schedules" 79x20 over x16 y-787 16/600 --ink
button .icon-action "Refresh" 44x44 right 121 15/500 --ink-soft r7
button .page-create "New schedule" 132x44 right 4 15/600 --accent r7
p "Schedule updated." 128x20 below 688 x142 15/400 --ink
button .schedule-open "Check the links" 255x20 over x40 y-663 15/500 --ink r7
span .schedule-project "Garden club" 255x18 below 5 x40 14/400 --muted
div "·" 304x53 below 5 x40 14/400 --ink
div "When a check finds something" 304x22 over x40 y-11 14/400 --ink
span .muted "Last looked today 9:00 AM" 175x17 below 2 x40 14/400 --muted
span "Nothing new" 82x17 right 11 14/400 --ink
i "M" 16x20 below 19 x40 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "T" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "W" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "T" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "F" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "S" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
i "S" 16x20 right 2 14/700 --ink on color(srgb0.05882350.09803920.160784/0.12) r4
span "9:00 AM" 172x18 right 8 y-9 14/400 --ink
span .schedule-next "Next: tomorrow" 160x18 below 0 x172 14/400 --muted
link .assignee-link "WR" (Writer) 24x24 over x310 y-108 15/400 rgb(0,0,238)
switch .schedule-switch "Run on schedule: Check the links" chosen 44x44 below 65 x352 15/600 --panel r7
button .icon-action "More for Check the links" 44x44 over x352 y-101 15/500 --ink-soft r7
h2 "Templates" 380x20 below 122 x16 16/600 --ink
p .muted "No templates yet." 380x20 below 15 x16 15/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)
