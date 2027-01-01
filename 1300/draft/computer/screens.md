# Drawing 1300 - Check quota before assigning
computer, 1280x720

## I look at garden assignees
presses "Assignee: Any agent"
picture 01.png
# dialog "New ticket"
h2 "New ticket" 73x20 at 334,215 14/600 --ink
button .icon-action "Ticket privacy" 30x30 right 475 14/500 --ink-soft r7
button .icon-action "Cancel" 30x30 right 4 14/500 --ink-soft r7
textarea "Ticket title" 612x48 below 8 x24 16/600 --ink r7
textarea "Description" 612x60 below 12 x24 14/400 --ink r7
button .secondary "Practice project (empty)" 235x30 below 12 x24 14/400 --ink on --button-face r7
button .assignee-trigger "AA Any agent" (Assignee: Any agent) 180x30 right 8 14/500 --ink on --button-over r7
input "Find people or agents" 400x38 over x271 y-246 14/400 --ink on --panel r7
p .assignee-group-name "People" 160x34 below 2 x271 13/400 --muted on --panel
menuitemradio .assignee-option "No one" 160x36 below 1 x271 14/500 --ink r7
menuitemradio .assignee-option "AR Alice Ray" 160x36 below 1 x271 14/500 --ink r7
menuitemradio .assignee-option "BL Bob Lee" 160x36 below 1 x271 14/500 --ink r7
p .assignee-group-name "Agents" 240x34 right 0 y-110 13/400 --muted on --panel
menuitemradio .assignee-option "AA Any agent" chosen 240x36 below 1 x431 14/500 --ink on --accent-tint r7
menuitemradio .assignee-option "BU Builder 20% left, more at 14:00" 240x46 below 1 x431 14/500 --ink r7
menuitemradio .assignee-option "TE Tester" 240x36 below 1 x431 14/500 --ink r7
menuitemradio .assignee-option "WR Writer Out of quota until Friday" 240x46 below 1 x431 14/500 --ink r7
button .icon-action "Add success criteria" 30x30 below 8 x455 14/500 --ink-soft r7
button .secondary "Due" 52x30 right 8 14/500 --ink on --button-face r7
button .secondary "Priority" 73x30 right 8 14/500 --ink on --button-face r7
button .secondary "Labels" 71x30 below 8 x24 14/500 --ink on --button-face r7
button .secondary "Save draft" 96x30 below 33 x24 14/500 --ink on --button-face r7
button .secondary "Add unassigned" 138x30 right 277 14/600 --ink on --button-face r7
button "Start now" 93x30 right 8 14/600 --panel on --action r7
colours --accent-tint=rgb(234,240,252) --action=rgb(57,86,196) --button-face=rgb(237,241,247) --button-over=rgb(221,228,239) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I check the plan on Builder
picture 02.png
# page "Agents"
link .brand "Factory" (Factory home) 104x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 47 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" 181x30 below 8 x12 14/400 --ink-soft r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "Settings" chosen 181x30 below 290 x12 14/500 --ink on --hover r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Users" 30x30 right 152 y-667 14/500 --ink-soft r7
h1 "Agents" 55x20 right 4 16/600 --ink
span .agent-mark "BU" 56x56 below 25 x378 20/600 --ink-soft on --hover r28
h2 "Builder" 533x30 right 16 24/600 --ink
span .agent-state "Ready" 53x18 right 16 13/400 --ok
button .icon-action "Edit agent" 30x30 right 16 14/500 --ink-soft r7
h3 "Tools and skills" 107x20 below 48 x378 14/600 --ink
span .muted "Not reported" 78x18 right 535 13/400 --muted
p .muted "No tickets yet." 720x20 below 36 x378 14/400 --muted
strong "Agent harness" 101x20 below 25 x378 14/500 --ink
span "Claude Code" 607x20 right 12 14/400 --ink
strong "Model" 43x20 below 24 x378 14/500 --ink
link "Harness default" 122x30 right 554 14/400 --accent
strong "Quota" 42x20 below 40 x378 14/500 --ink
span "20% of 5 hours, more at 14:00" 666x22 right 12 y-22 14/400 --ink
span "64% of this week, more on Friday" 666x22 below 0 x433 14/400 --ink
small .muted "Read 3 minutes ago" 123x16 below 3 x975 13/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73)
