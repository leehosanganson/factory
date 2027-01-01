# Give an agent a key it cannot see
computer, 1280x720

## "Plan the watering" needs me
picture 01.png
# page "Inbox"
link .brand "Factory" (Factory home) 104x44 at 12,8 14/600 --ink
button .icon-action "Search Factory" 30x30 right 47 14/500 --ink-soft r7
button .new-request "New ticket" 181x30 below 15 x12 14/600 --accent r7
link "Inbox" chosen 181x30 below 8 x12 14/500 --ink on --hover r7
link "Board" 181x30 below 0 x12 14/400 --ink-soft r7
link "Assets" 181x30 below 0 x12 14/400 --ink-soft r7
link "Calendar" 181x30 below 0 x12 14/400 --ink-soft r7
link "Goals" 181x30 below 0 x12 14/400 --ink-soft r7
link "Schedules" 181x30 below 0 x12 14/400 --ink-soft r7
span "Projects" 50x18 below 30 x24 13/400 --muted
button .icon-action "New project" 30x30 right 89 14/500 --ink-soft r7
link "garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" 181x30 below 256 x12 14/400 --ink-soft r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
h1 "Inbox" 41x20 right 32 y-667 16/600 --ink
link .inbox-week "This week" 88x30 right 860 14/500 --accent r7
link .icon-action "Notification settings" 30x30 right 8 14/500 --ink-soft r7
h2 "Needs you" 960x20 below 20 x258 14/600 --ink
button .notice-title "Plan the watering Can I check the forecast before watering? garden" (Plan the watering) 762x55 below 14 x296 14/500 --ink r7
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
span .ticket-face "AN" 24x24 right 4 12/500 --ink-soft on --hover r50
time "time" 84x18 right 12 13/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open "Plan the watering" from the Inbox
presses "Plan the watering"
picture 02.png
# dialog "Ticket review"
span "garden" 44x18 at 162,95 13/400 --ink-soft
span "Ticket" 38x18 right 736 13/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x30 right 4 13/400 --muted r7
button .icon-action "More actions" 30x30 right 8 14/500 --ink-soft r7
link .icon-action "Open full page" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Close" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Fold ticket column" 30x30 right 4 14/500 --ink-soft r7
h2 "Plan the watering" 660x26 below 16 x36 20/600 --ink
button "Updated just now by Claude Code" 222x30 below 0 x32 13/400 --muted r7
span .status-chip "Needs you" 66x18 right 506 y-28 13/400 --warn r999
button .assignee-trigger "CC Claude Code" (Assignee: Claude Code) 135x30 below 6 x736 13/400 --ink-soft r7
span .ticket-face "AN" 20x20 right 148 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 30x30 over x954 y-30 14/500 --ink-soft r7
button .icon-action "Add success criteria" 30x30 right 0 14/500 --ink-soft r7
button .icon-action "Add ticket fields" 30x30 right 0 14/500 --ink-soft r7
link .assignee-link "CC Claude Code" 122x24 below 53 x49 14/500 --ink
time "time" 55x18 right 8 13/400 --muted
p "Can I check the forecast before watering?" 634x25 below 11 x49 18/500 --ink
p .muted "No project files changed. Checks skipped." 602x20 below 24 x65 14/400 --muted
textarea "" 582x30 below 52 x49 14/400 --ink on --panel r7
button .answer-button "Answer" disabled 44x30 right 8 14/600 --muted on --button-off r7
li .discussion-event "done" 620x28 below 25 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
li .discussion-event "queued" 620x28 below 17 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
summary "Details" 660x44 below 17 x36 13/400 --muted
colours --button-off=rgb(241,244,248) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## the agent asks "Can I check the forecast before watering?"
same screen

## I visit workspace settings
presses "Close", "Settings"
picture 03.png
# page "Settings"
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
link "garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 256 x12 14/500 --ink on --hover r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
h1 "Settings" 62x20 right 32 y-667 16/600 --ink
span .ticket-face "AN" 32x32 below 36 x258 14/600 --ink-soft on --hover r50
strong "Admin" 42x20 right 16 y-9 14/600 --ink
span "Admin" 42x18 below 0 x306 13/400 --muted
link "Account" 56x20 right 813 y-10 14/500 --accent
h2 "Workspace" 960x20 below 34 x258 14/600 --ink
link "Users Agent ready" 960x44 below 12 x258 14/400 --ink r7
link "Compute 1 online" 960x44 below 1 x258 14/400 --ink r7
link "Activity Sessions and runs" 960x44 below 1 x258 14/400 --ink r7
link "Notifications Blocked by this browser" 960x44 below 1 x258 14/400 --ink r7
h2 "Projects" 960x20 below 16 x258 14/600 --ink
link "Code 1 project" 960x44 below 12 x258 14/400 --ink r7
link "GitHub Connect" 960x44 below 1 x258 14/400 --ink r7
link "Project checks 2 projects" 960x44 below 1 x258 14/400 --ink r7
link "Issue intake Needs GitHub" 960x44 below 1 x258 14/400 --ink r7
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open Users from settings
presses "Users Agent ready"
picture 04.png
# page "Users"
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
link "garden" 181x30 below 4 x12 14/400 --ink-soft r7
link "Settings" chosen 181x30 below 256 x12 14/500 --ink on --hover r7
button .icon-action "Fold sidebar" 44x30 below 0 x4 14/500 --ink-soft r7
button .quiet "Your account" 181x30 below 0 x12 14/400 --ink-soft r7
link .icon-action "Back to Settings" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Users" 44x20 right 4 16/600 --ink
h2 "People" 47x20 below 37 x258 14/600 --ink
button .quiet "Team settings" 116x44 right 637 14/500 --ink-soft r7
button .quiet "Invite" 55x44 right 0 14/500 --ink-soft r7
button .page-create "Add person" 105x44 right 0 14/600 --accent r7
span .team-avatar "AN" 36x36 below 18 x258 12/600 --ink-soft on --hover r50
link .person-link "Admin" 256x20 right 12 14/400 --ink
span .teammate-role "Admin" 256x18 right 344 13/400 --muted
h2 "Agents" 47x20 below 48 x258 14/600 --ink
button .icon-action "Add agent" 30x30 right 8 14/500 --ink-soft r7
link "Compute" 56x30 right 818 13/400 --accent
link "CC Claude Code Claude Code computer Ready" 960x56 below 8 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)
