# Drawing 1300 - Check quota before assigning
phone, 412x839

## I look at garden assignees
presses "Assignee: Any agent"
picture 01.png
# dialog "Assignee"
h2 "Assignee" 380x20 at 16,495 16/600 --ink
input "Find people or agents" 380x44 below 12 x16 16/400 --ink on --panel r7
p .assignee-group-name "People" 150x34 below 2 x16 14/400 --muted on --panel
menuitemradio .assignee-option "No one" 150x52 below 1 x16 15/500 --ink r7
menuitemradio .assignee-option "AR Alice Ray" 150x52 below 1 x16 15/500 --ink on --raised-hover r7
menuitemradio .assignee-option "BL Bob Lee" 150x52 below 1 x16 15/500 --ink r7
p .assignee-group-name "Agents" 226x34 right 4 y-150 14/400 --muted on --panel
menuitemradio .assignee-option "AA Any agent" chosen 226x52 below 1 x170 15/500 --ink on --accent-tint r7
menuitemradio .assignee-option "BU Builder 20% left, more at 14:00" 226x52 below 1 x170 15/500 --ink r7
menuitemradio .assignee-option "TE Tester" 226x52 below 1 x170 15/500 --ink r7
menuitemradio .assignee-option "WR Writer Out of quota until Friday" 226x52 below 1 x170 15/500 --ink r7
colours --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --raised-hover=rgb(235,240,248)

## I check the plan on Builder
picture 02.png
# page "Agents"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Users" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Agents" 55x20 right 4 16/600 --ink
span .agent-mark "BU" 44x44 below 29 x16 16/600 --ink-soft on --hover r28
h2 "Builder" 211x23 right 8 18/600 --ink
span .agent-state "Ready" 57x18 right 8 14/400 --ok
button .icon-action "Edit agent" 44x44 right 8 15/500 --ink-soft r7
h3 "Tools and skills" 115x20 below 38 x16 15/600 --ink
span .muted "Not reported" 85x18 right 180 14/400 --muted
p .muted "No tickets yet." 380x20 below 39 x16 15/400 --muted
strong "Agent harness" 103x20 below 29 x16 15/500 --ink
span "Claude Code" 265x20 right 12 15/400 --ink
strong "Model" 44x20 below 34 x16 15/500 --ink
link "Harness default" 127x44 right 208 15/400 --accent
strong "Quota" 43x20 below 42 x16 15/500 --ink
span "20% of 5 hours, more at 14:00" 325x24 right 12 y-24 15/400 --ink
span "64% of this week, more on Friday" 325x24 below 0 x71 15/400 --ink
small .muted "Read 3 minutes ago" 129x17 below 3 x267 14/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73)
