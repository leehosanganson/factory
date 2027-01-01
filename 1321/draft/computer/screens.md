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
button .notice-title "Plan the watering Fern needs the Weather key garden" (Plan the watering) 762x55 below 14 x296 14/500 --ink r7
img .ticket-face "FE" (Fern) 24x24 right 12 12/500 --ink-soft on --hover r28
span .ticket-face "AN" 24x24 right 4 12/500 --ink-soft on --hover r50
time "time" 84x18 right 12 13/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open "Plan the watering" from the Inbox
presses "Plan the watering"
picture 02.png
# dialog "Ticket review"
span "garden" 44x18 at 162,95 13/400 --ink-soft
span "Ticket" 38x18 right 774 13/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x30 right 4 13/400 --muted r7
link .icon-action "Open full page" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Close" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Fold ticket column" 30x30 right 4 14/500 --ink-soft r7
h2 "Plan the watering" 660x26 below 16 x36 20/600 --ink
button "Updated just now by Fern" 166x30 below 0 x32 13/400 --muted r7
span .status-chip "Needs you" 66x18 right 562 y-28 13/400 --warn r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 79x30 below 6 x736 13/400 --ink-soft r7
span .ticket-face "AN" 20x20 right 204 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 30x30 over x954 y-30 14/500 --ink-soft r7
button .icon-action "Add success criteria" 30x30 right 0 14/500 --ink-soft r7
button .icon-action "Add ticket fields" 30x30 right 0 14/500 --ink-soft r7
div .discussion-byline "Fern" 634x24 below 53 x49 14/500 --ink
span .comment-avatar "FE" 24x24 over x49 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 46 14/500 --muted
div .discussion-text "I need the Weather key to check for rain before watering." 634x25 below 18 x49 18/500 --ink
span .muted "https://weather.example/forecast" 634x20 below 8 x49 14/400 --muted
label "Secret key" 634x62 below 16 x49 14/500 --muted
input "Paste key" 634x38 over x49 y+12 14/400 --ink on --panel r7
button .secondary "Only Fern" 111x30 below 12 x49 14/400 --ink on --button-face r7
button .quiet "Not now" 83x30 right 372 14/500 --ink-soft r7
button "Save" 60x30 right 8 14/600 --panel on --action r7
li .discussion-event "done" 620x28 below 25 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
li .discussion-event "queued" 620x28 below 17 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
summary "Details" 660x44 below 17 x36 13/400 --muted
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## Fern needs the Weather key at "https://weather.example/forecast" to check for rain
same screen

## I paste a sample key with "Only Fern" selected
picture 03.png
# dialog "Ticket review"
span "garden" 44x18 at 162,95 13/400 --ink-soft
span "Ticket" 38x18 right 774 13/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x30 right 4 13/400 --muted r7
link .icon-action "Open full page" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Close" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Fold ticket column" 30x30 right 4 14/500 --ink-soft r7
h2 "Plan the watering" 660x26 below 16 x36 20/600 --ink
button "Updated just now by Fern" 166x30 below 0 x32 13/400 --muted r7
span .status-chip "Needs you" 66x18 right 562 y-28 13/400 --warn r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 79x30 below 6 x736 13/400 --ink-soft r7
span .ticket-face "AN" 20x20 right 204 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 30x30 over x954 y-30 14/500 --ink-soft r7
button .icon-action "Add success criteria" 30x30 right 0 14/500 --ink-soft r7
button .icon-action "Add ticket fields" 30x30 right 0 14/500 --ink-soft r7
div .discussion-byline "Fern" 634x24 below 53 x49 14/500 --ink
span .comment-avatar "FE" 24x24 over x49 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 46 14/500 --muted
div .discussion-text "I need the Weather key to check for rain before watering." 634x25 below 18 x49 18/500 --ink
span .muted "https://weather.example/forecast" 634x20 below 8 x49 14/400 --muted
label "Secret key" 634x62 below 16 x49 14/500 --muted
input "••••" 634x38 over x49 y+12 14/400 --ink on --panel r7
button .secondary "Only Fern" 111x30 below 12 x49 14/400 --ink on --button-face r7
button .quiet "Not now" 83x30 right 372 14/500 --ink-soft r7
button "Save" 60x30 right 8 14/600 --panel on --action r7
li .discussion-event "done" 620x28 below 25 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
li .discussion-event "queued" 620x28 below 17 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
summary "Details" 660x44 below 17 x36 13/400 --muted
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## I save the Weather key
presses "Save"
picture 04.png
# dialog "Ticket review"
span "garden" 44x18 at 162,95 13/400 --ink-soft
span "Ticket" 38x18 right 774 13/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x30 right 4 13/400 --muted r7
link .icon-action "Open full page" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Close" 30x30 right 4 14/500 --ink-soft r7
button .icon-action "Fold ticket column" 30x30 right 4 14/500 --ink-soft r7
h2 "Plan the watering" 660x26 below 16 x36 20/600 --ink
button "Updated just now by Fern" 166x30 below 0 x32 13/400 --muted r7
span .status-chip "Working" 50x18 right 562 y-28 13/400 --accent r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 79x30 below 6 x736 13/400 --ink-soft r7
span .ticket-face "AN" 20x20 right 204 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 30x30 over x954 y-30 14/500 --ink-soft r7
button .icon-action "Add success criteria" 30x30 right 0 14/500 --ink-soft r7
button .icon-action "Add ticket fields" 30x30 right 0 14/500 --ink-soft r7
div .discussion-byline "Fern" 634x24 below 53 x49 14/500 --ink
span .comment-avatar "FE" 24x24 over x49 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 46 14/500 --muted
div "Weather •••• DEMO saved" 634x20 below 10 x49 14/400 --ink
li .discussion-event "done" 620x28 below 25 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
li .discussion-event "queued" 620x28 below 17 x76 13/400 --muted
time "time" 55x18 over x637 13/400 --muted
summary "Details" 660x44 below 17 x36 13/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## Fern continues without the secret field
same screen

## I visit workspace settings
presses "Close", "Settings"
picture 05.png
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
link "Keys Agent access" 960x44 below 1 x258 14/400 --ink r7
link "Activity Sessions and runs" 960x44 below 1 x258 14/400 --ink r7
link "Notifications Blocked by this browser" 960x44 below 1 x258 14/400 --ink r7
h2 "Projects" 960x20 below 16 x258 14/600 --ink
link "Code 1 project" 960x44 below 12 x258 14/400 --ink r7
link "GitHub Connect" 960x44 below 1 x258 14/400 --ink r7
link "Project checks 2 projects" 960x44 below 1 x258 14/400 --ink r7
link "Issue intake Needs GitHub" 960x44 below 1 x258 14/400 --ink r7
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open the list of keys
presses "Keys Agent access"
picture 06.png
# page "Keys"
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
h1 "Keys" 36x20 right 4 16/600 --ink
span .page-count "3" 8x20 right 12 14/400 --muted
button .page-create "New key" 85x30 right 859 14/600 --accent r7
button .quiet "Weather https://weather.example/forecast •••• DEMO Only Fern" 960x63 below 20 x258 14/400 --ink
button .quiet "Soil sensors https://soil.example •••• FAKE Only Sage" 960x63 below 0 x258 14/400 --ink
button .quiet "Seed catalogue https://seeds.example •••• TEST All agents in garden" 960x63 below 0 x258 14/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open Weather
presses "Weather https://weather.example/forecast •••• DEMO Only Fern"
picture 07.png
# page "Weather"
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
button .icon-action "Back to Keys" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 100x20 below 49 x258 14/400 --muted
strong "•••• DEMO" 77x20 right 8 14/500 --ink
div .vault-line "https://weather.example/forecast" 960x36 below 8 x258 14/400 --ink
span .muted "Address" 100x20 over x258 14/400 --muted
div .vault-line "Only Fern" 960x36 below 8 x258 14/400 --ink
span .muted "Access" 100x20 over x258 14/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
button .secondary "Replace" 81x30 below 18 x258 14/500 --ink on --button-face r7
button .danger-text "Turn off" 81x30 right 8 14/600 --bad r7
h2 "Last uses · Today" 960x20 below 32 x258 14/600 --ink
span .ticket-face "FE" 24x24 below 14 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Plan the watering" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "SA" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Sage" 84x20 right 8 14/500 --ink
span "Check the pond" 704x20 right 8 14/400 --ink
span .error "Refused" 72x20 right 8 14/400 --bad
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "FE" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Water the herbs" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
colours --accent=rgb(48,76,174) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I see its last four characters, address, access and recent uses
same screen

## I paste a replacement key
presses "Replace"
picture 08.png
# page "Weather"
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
button .icon-action "Back to Keys" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 100x20 below 49 x258 14/400 --muted
strong "•••• DEMO" 77x20 right 8 14/500 --ink
div .vault-line "https://weather.example/forecast" 960x36 below 8 x258 14/400 --ink
span .muted "Address" 100x20 over x258 14/400 --muted
div .vault-line "Only Fern" 960x36 below 8 x258 14/400 --ink
span .muted "Access" 100x20 over x258 14/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
label "New secret key" 960x62 below 14 x258 14/500 --muted
input "••••" 960x38 over x258 y+12 14/400 --ink on --panel r7
button .secondary "Cancel" 73x30 below 12 x1077 14/500 --ink on --button-face r7
button "Save" 60x30 right 8 14/600 --panel on --action r7
h2 "Last uses · Today" 960x20 below 32 x258 14/600 --ink
span .ticket-face "FE" 24x24 below 14 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Plan the watering" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "SA" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Sage" 84x20 right 8 14/500 --ink
span "Check the pond" 704x20 right 8 14/400 --ink
span .error "Refused" 72x20 right 8 14/400 --bad
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "FE" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Water the herbs" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
colours --accent=rgb(48,76,174) --action=rgb(57,86,196) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I save the replacement
presses "Save"
picture 09.png
# page "Weather"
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
button .icon-action "Back to Keys" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 100x20 below 49 x258 14/400 --muted
strong "•••• TEST" 72x20 right 8 14/500 --ink
div .vault-line "https://weather.example/forecast" 960x36 below 8 x258 14/400 --ink
span .muted "Address" 100x20 over x258 14/400 --muted
div .vault-line "Only Fern" 960x36 below 8 x258 14/400 --ink
span .muted "Access" 100x20 over x258 14/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
button .secondary "Replace" 81x30 below 18 x258 14/500 --ink on --button-face r7
button .danger-text "Turn off" 81x30 right 8 14/600 --bad r7
h2 "Last uses · Today" 960x20 below 32 x258 14/600 --ink
span .ticket-face "FE" 24x24 below 14 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Plan the watering" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "SA" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Sage" 84x20 right 8 14/500 --ink
span "Check the pond" 704x20 right 8 14/400 --ink
span .error "Refused" 72x20 right 8 14/400 --bad
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "FE" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Water the herbs" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
colours --accent=rgb(48,76,174) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## only its new ending is visible
same screen

## I turn off the Weather key
presses "Turn off"
picture 10.png
# page "Weather"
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
button .icon-action "Back to Keys" 30x30 right 25 y-667 14/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 100x20 below 49 x258 14/400 --muted
strong "•••• TEST" 72x20 right 8 14/500 --ink
span .muted "Off" 20x20 right 8 14/400 --muted
div .vault-line "https://weather.example/forecast" 960x36 below 8 x258 14/400 --ink
span .muted "Address" 100x20 over x258 14/400 --muted
div .vault-line "Only Fern" 960x36 below 8 x258 14/400 --ink
span .muted "Access" 100x20 over x258 14/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
h2 "Last uses · Today" 960x20 below 38 x258 14/600 --ink
span .ticket-face "FE" 24x24 below 14 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Plan the watering" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "SA" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Sage" 84x20 right 8 14/500 --ink
span "Check the pond" 704x20 right 8 14/400 --ink
span .error "Refused" 72x20 right 8 14/400 --bad
time "time" 44x20 right 8 14/400 --muted
span .ticket-face "FE" 24x24 below 22 x258 12/500 --ink-soft on --hover r28
strong "Fern" 84x20 right 8 14/500 --ink
span "Water the herbs" 704x20 right 8 14/400 --ink
span .muted "Used" 72x20 right 8 14/400 --muted
time "time" 44x20 right 8 14/400 --muted
colours --accent=rgb(48,76,174) --bad=rgb(148,46,66) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## Weather is off
same screen
