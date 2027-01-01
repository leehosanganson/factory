# Give an agent a key it cannot see
phone, 412x839

## "Plan the watering" needs me
picture 01.png
# page "Inbox"
link "Inbox" chosen 76x44 at 8,791 15/400 --accent on --accent-tint r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" 76x44 right 4 15/600 --muted r12
h1 "Inbox" 41x20 over x16 y-787 16/600 --ink
link .inbox-week "This week" 88x44 right 203 14/500 --accent r7
link .icon-action "Notification settings" 44x44 right 4 15/500 --ink-soft r7
h2 "Needs you" 380x20 below 17 x16 15/600 --ink
button .notice-title "Plan the watering Can I check the forecast before watering?" (Plan the watering) 219x61 below 20 x54 15/500 --ink r7
button .notice-answer "Open" (Open: Plan the watering) 47x44 right 76 15/500 --accent r7
img .ticket-face "CC" (Claude Code) 24x24 over x285 y+12 12/500 --ink-soft on --hover r28
span .ticket-face "AN" 24x24 right 4 12/500 --ink-soft on --hover r50
time "time" 28x18 over x309 y-30 14/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open "Plan the watering" from the Inbox
presses "Plan the watering"
picture 02.png
# dialog "Ticket review"
span "garden" 47x18 at 42,25 14/400 --ink-soft
span "Ticket" 41x18 right 90 14/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x44 right 4 14/400 --muted r7
button .icon-action "More actions" 44x44 right 8 15/500 --ink-soft r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Plan the watering" 380x26 below 12 x16 20/600 --ink
button "Updated just now by Claude Code" 237x44 below 0 x12 14/400 --muted on --hover r7
span .status-chip "Needs you" 72x18 below 17 x36 14/400 --warn r999
button .assignee-trigger "CC Claude Code" (Assignee: Claude Code) 140x44 right 0 14/400 --ink-soft r7
span .ticket-face "AN" 24x24 right 0 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 below 0 x8 15/500 --ink-soft r7
link .assignee-link "CC Claude Code" 126x24 below 34 x25 15/500 --ink
time "time" 58x18 right 8 14/400 --muted
p "Can I check the forecast before watering?" 362x25 below 11 x25 18/500 --ink
p .muted "No project files changed. Checks skipped." 330x20 below 24 x41 15/400 --muted
textarea "" 310x44 below 52 x25 16/400 --ink on --panel r7
button .answer-button "Answer" disabled 44x44 right 8 15/600 --muted on --button-off r7
li .discussion-event "done" 350x28 below 25 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
li .discussion-event "queued" 350x28 below 17 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
summary "Details" 380x44 below 17 x16 14/400 --muted
colours --button-off=rgb(241,244,248) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## the agent asks "Can I check the forecast before watering?"
same screen

## I visit workspace settings
presses "Close", "More", "Settings"
picture 03.png
# page "Settings"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
h1 "Settings" 62x20 over x16 y-787 16/600 --ink
span .ticket-face "AN" 32x32 below 40 x16 15/600 --ink-soft on --hover r50
strong "Admin" 48x20 right 16 y-9 15/600 --ink
span "Admin" 48x18 below 0 x64 14/400 --muted
link "Account" 59x20 right 224 y-10 15/500 --accent
h2 "Workspace" 380x20 below 34 x16 15/600 --ink
link "Users Agent ready" 380x66 below 12 x16 15/400 --ink r7
link "Compute 1 online" 380x66 below 1 x16 15/400 --ink r7
link "Activity Sessions and runs" 380x66 below 1 x16 15/400 --ink r7
link "Notifications Blocked by this browser" 380x66 below 1 x16 15/400 --ink r7
h2 "Projects" 380x20 below 16 x16 15/600 --ink
link "Code 1 project" 380x66 below 12 x16 15/400 --ink r7
link "GitHub Connect" 380x66 below 1 x16 15/400 --ink r7
link "Project checks 2 projects" 380x66 below 1 x16 15/400 --ink r7
link "Issue intake Needs GitHub" 380x66 below 1 x16 15/400 --ink r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open Users from settings
presses "Users Agent ready"
picture 04.png
# page "Users"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Users" 44x20 right 4 16/600 --ink
h2 "People" 47x20 below 41 x16 14/600 --ink
button .quiet "Team settings" 119x44 right 44 15/500 --ink-soft r7
button .quiet "Invite" 56x44 right 0 15/500 --ink-soft r7
button .page-create "Add person" 114x44 right 0 15/600 --accent r7
span .team-avatar "AN" 36x36 below 22 x16 12/600 --ink-soft on --hover r50
link .person-link "Admin" 284x20 right 8 y-15 15/400 --ink
span .teammate-role "Admin" 284x18 below 6 x60 14/400 --muted
h2 "Agents" 47x20 below 49 x16 14/600 --ink
button .icon-action "Add agent" 44x44 right 8 15/500 --ink-soft r7
link "Compute" 59x44 right 222 14/400 --accent
link "CC Claude Code Ready" 380x64 below 8 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)
