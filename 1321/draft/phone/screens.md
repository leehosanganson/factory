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
button .notice-title "Plan the watering Fern needs the Weather key" (Plan the watering) 219x48 below 20 x54 15/500 --ink r7
button .notice-answer "Open" (Open: Plan the watering) 47x44 right 76 15/500 --accent r7
img .ticket-face "FE" (Fern) 24x24 over x285 y+12 12/500 --ink-soft on --hover r28
span .ticket-face "AN" 24x24 right 4 12/500 --ink-soft on --hover r50
time "time" 28x18 over x309 y-24 14/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open "Plan the watering" from the Inbox
presses "Plan the watering"
picture 02.png
# dialog "Ticket review"
span "garden" 47x18 at 42,25 14/400 --ink-soft
span "Ticket" 41x18 right 142 14/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Plan the watering" 380x26 below 12 x16 20/600 --ink
button "Updated just now by Fern" 178x44 below 0 x12 14/400 --muted on --hover r7
span .status-chip "Needs you" 72x18 below 17 x36 14/400 --warn r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 81x44 right 0 14/400 --ink-soft r7
span .ticket-face "AN" 24x24 right 0 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
div .discussion-byline "Fern" 362x24 below 34 x25 15/500 --ink
span .comment-avatar "FE" 24x24 over x25 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 48 15/500 --muted
div .discussion-text "I need the Weather key to check for rain before watering." 362x50 below 18 x25 18/500 --ink
span .muted "https://weather.example/forecast" 362x20 below 8 x25 15/400 --muted
label "Secret key" 362x68 below 16 x25 14/500 --muted
input "Paste key" 362x44 over x25 y+12 16/400 --ink on --panel r7
button .secondary "Only Fern" 362x44 below 12 x25 16/400 --ink on --button-face r7
button .quiet "Not now" 83x44 below 8 x234 15/500 --ink-soft r7
button "Save" 62x44 right 8 15/600 --panel on --action r7
li .discussion-event "done" 350x28 below 25 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
li .discussion-event "queued" 350x28 below 17 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
summary "Details" 380x44 below 17 x16 14/400 --muted
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## Fern needs the Weather key at "https://weather.example/forecast" to check for rain
same screen

## I paste a sample key with "Only Fern" selected
picture 03.png
# dialog "Ticket review"
span "garden" 47x18 at 42,25 14/400 --ink-soft
span "Ticket" 41x18 right 142 14/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Plan the watering" 380x26 below 12 x16 20/600 --ink
button "Updated just now by Fern" 178x44 below 0 x12 14/400 --muted on --hover r7
span .status-chip "Needs you" 72x18 below 17 x36 14/400 --warn r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 81x44 right 0 14/400 --ink-soft r7
span .ticket-face "AN" 24x24 right 0 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
div .discussion-byline "Fern" 362x24 below 34 x25 15/500 --ink
span .comment-avatar "FE" 24x24 over x25 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 48 15/500 --muted
div .discussion-text "I need the Weather key to check for rain before watering." 362x50 below 18 x25 18/500 --ink
span .muted "https://weather.example/forecast" 362x20 below 8 x25 15/400 --muted
label "Secret key" 362x68 below 16 x25 14/500 --muted
input "••••" 362x44 over x25 y+12 16/400 --ink on --panel r7
button .secondary "Only Fern" 362x44 below 12 x25 16/400 --ink on --button-face r7
button .quiet "Not now" 83x44 below 8 x234 15/500 --ink-soft r7
button "Save" 62x44 right 8 15/600 --panel on --action r7
li .discussion-event "done" 350x28 below 25 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
li .discussion-event "queued" 350x28 below 17 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
summary "Details" 380x44 below 17 x16 14/400 --muted
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255) --warn=rgb(117,72,5)

## I save the Weather key
presses "Save"
picture 04.png
# dialog "Ticket review"
span "garden" 47x18 at 42,25 14/400 --ink-soft
span "Ticket" 41x18 right 142 14/400 --muted
button .asset-tag-id "A-3" (Copy A-3) 31x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Plan the watering" 380x26 below 12 x16 20/600 --ink
button "Updated just now by Fern" 178x44 below 0 x12 14/400 --muted r7
span .status-chip "Working" 54x18 below 17 x36 14/400 --accent r999
button .assignee-trigger "FE Fern" (Assignee: Fern) 81x44 right 0 14/400 --ink-soft r7
span .ticket-face "AN" 24x24 right 0 12/500 --ink-soft on --hover r50
button .icon-action "Add asset" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
div .discussion-byline "Fern" 362x24 below 34 x25 15/500 --ink
span .comment-avatar "FE" 24x24 over x25 12/500 --ink-soft on --hover r28
span .muted "Just now" 64x20 right 48 15/500 --muted
div "Weather •••• DEMO saved" 362x20 below 10 x25 15/400 --ink
li .discussion-event "done" 350x28 below 25 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
li .discussion-event "queued" 350x28 below 17 x46 14/400 --muted
time "time" 58x18 over x334 14/400 --muted
summary "Details" 380x44 below 17 x16 14/400 --muted
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## Fern continues without the secret field
same screen

## I visit workspace settings
presses "Close", "More", "Settings"
picture 05.png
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
link "Keys Agent access" 380x66 below 1 x16 15/400 --ink r7
link "Activity Sessions and runs" 380x66 below 1 x16 15/400 --ink r7
link "Notifications Blocked by this browser" 380x66 below 1 x16 15/400 --ink r7
h2 "Projects" 380x20 below 16 x16 15/600 --ink
link "Code 1 project" 380x66 below 12 x16 15/400 --ink r7
link "GitHub Connect" 380x66 below 1 x16 15/400 --ink r7
link "Project checks 2 projects" 380x66 below 1 x16 15/400 --ink r7
link "Issue intake Needs GitHub" 380x66 below 1 x16 15/400 --ink on color(srgb0.05882350.09803920.160784/0.05) r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open the list of keys
presses "Keys Agent access"
picture 06.png
# page "Keys"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Keys" 36x20 right 4 y-12 16/600 --ink
span .page-count "3" 236x20 below 4 x50 15/400 --muted
button .page-create "New key" 90x44 right 20 y-12 15/600 --accent r7
button .quiet "Weather https://weather.example/forecast •••• DEMO Only Fern" 380x87 below 17 x16 15/400 --ink
button .quiet "Soil sensors https://soil.example •••• FAKE Only Sage" 380x87 below 0 x16 15/400 --ink
button .quiet "Seed catalogue https://seeds.example •••• TEST All agents in garden" 380x87 below 0 x16 15/400 --ink
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I open Weather
presses "Weather https://weather.example/forecast •••• DEMO Only Fern"
picture 07.png
# page "Weather"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
button .icon-action "Back to Keys" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 72x20 below 59 x16 15/400 --muted
strong "•••• DEMO" 83x20 right 8 15/500 --ink
div .vault-line "https://weather.example/forecast" 380x48 below 14 x16 15/400 --ink
span .muted "Address" 72x20 over x16 15/400 --muted
div .vault-line "Only Fern" 380x48 below 14 x16 15/400 --ink
span .muted "Access" 72x20 over x16 15/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
button .secondary "Replace" 82x44 below 24 x16 15/500 --ink on --button-face r7
button .danger-text "Turn off" 83x44 right 8 15/600 --bad r7
h2 "Last uses · Today" 380x20 below 32 x16 15/600 --ink
span .ticket-face "FE" 24x24 below 13 x16 12/500 --ink-soft on --hover r28
strong "Fern" 254x20 right 8 15/500 --ink
span "Plan the watering" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x310 y-26 15/400 --muted
time "time" 41x20 right 8 15/400 --muted
span .ticket-face "SA" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Sage" 233x20 right 8 15/500 --ink
span "Check the pond" 348x20 below 6 x48 15/400 --ink
span .error "Refused" 58x20 over x289 y-26 15/400 --bad
time "time" 40x20 right 8 15/400 --muted
span .ticket-face "FE" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Fern" 255x20 right 8 15/500 --ink
span "Water the herbs" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x311 y-26 15/400 --muted
time "time" 40x20 right 8 15/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I see its last four characters, address, access and recent uses
same screen

## I paste a replacement key
presses "Replace"
picture 08.png
# page "Weather"
button .icon-action "Back to Keys" 44x44 at 2,4 15/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 72x20 below 59 x16 15/400 --muted
strong "•••• DEMO" 83x20 right 8 15/500 --ink
div .vault-line "https://weather.example/forecast" 380x48 below 14 x16 15/400 --ink
span .muted "Address" 72x20 over x16 15/400 --muted
div .vault-line "Only Fern" 380x48 below 14 x16 15/400 --ink
span .muted "Access" 72x20 over x16 15/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
label "New secret key" 380x68 below 20 x16 14/500 --muted
input "••••" 380x44 over x16 y+12 16/400 --ink on --panel r7
button .secondary "Cancel" 75x44 below 12 x251 15/500 --ink on --button-face r7
button "Save" 62x44 right 8 15/600 --panel on --action r7
h2 "Last uses · Today" 380x20 below 32 x16 15/600 --ink
span .ticket-face "FE" 24x24 below 13 x16 12/500 --ink-soft on --hover r28
strong "Fern" 254x20 right 8 15/500 --ink
span "Plan the watering" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x310 y-26 15/400 --muted
time "time" 41x20 right 8 15/400 --muted
span .ticket-face "SA" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Sage" 233x20 right 8 15/500 --ink
span "Check the pond" 348x20 below 6 x48 15/400 --ink
span .error "Refused" 58x20 over x289 y-26 15/400 --bad
time "time" 40x20 right 8 15/400 --muted
span .ticket-face "FE" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Fern" 255x20 right 8 15/500 --ink
span "Water the herbs" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x311 y-26 15/400 --muted
time "time" 40x20 right 8 15/400 --muted
colours --action=rgb(57,86,196) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I save the replacement
presses "Save"
picture 09.png
# page "Weather"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
button .icon-action "Back to Keys" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 72x20 below 59 x16 15/400 --muted
strong "•••• TEST" 78x20 right 8 15/500 --ink
div .vault-line "https://weather.example/forecast" 380x48 below 14 x16 15/400 --ink
span .muted "Address" 72x20 over x16 15/400 --muted
div .vault-line "Only Fern" 380x48 below 14 x16 15/400 --ink
span .muted "Access" 72x20 over x16 15/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
button .secondary "Replace" 82x44 below 24 x16 15/500 --ink on --button-face r7
button .danger-text "Turn off" 83x44 right 8 15/600 --bad r7
h2 "Last uses · Today" 380x20 below 32 x16 15/600 --ink
span .ticket-face "FE" 24x24 below 13 x16 12/500 --ink-soft on --hover r28
strong "Fern" 254x20 right 8 15/500 --ink
span "Plan the watering" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x310 y-26 15/400 --muted
time "time" 41x20 right 8 15/400 --muted
span .ticket-face "SA" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Sage" 233x20 right 8 15/500 --ink
span "Check the pond" 348x20 below 6 x48 15/400 --ink
span .error "Refused" 58x20 over x289 y-26 15/400 --bad
time "time" 40x20 right 8 15/400 --muted
span .ticket-face "FE" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Fern" 255x20 right 8 15/500 --ink
span "Water the herbs" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x311 y-26 15/400 --muted
time "time" 40x20 right 8 15/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --bad=rgb(148,46,66) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## only its new ending is visible
same screen

## I turn off the Weather key
presses "Turn off"
picture 10.png
# page "Weather"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
button .icon-action "Back to Keys" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Weather" 64x20 right 4 16/600 --ink
span .muted "Key" 72x20 below 59 x16 15/400 --muted
strong "•••• TEST" 78x20 right 8 15/500 --ink
span .muted "Off" 22x20 right 8 15/400 --muted
div .vault-line "https://weather.example/forecast" 380x48 below 14 x16 15/400 --ink
span .muted "Address" 72x20 over x16 15/400 --muted
div .vault-line "Only Fern" 380x48 below 14 x16 15/400 --ink
span .muted "Access" 72x20 over x16 15/400 --muted
span .ticket-face "FE" 24x24 right 8 12/500 --ink-soft on --hover r28
h2 "Last uses · Today" 380x20 below 44 x16 15/600 --ink
span .ticket-face "FE" 24x24 below 13 x16 12/500 --ink-soft on --hover r28
strong "Fern" 254x20 right 8 15/500 --ink
span "Plan the watering" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x310 y-26 15/400 --muted
time "time" 41x20 right 8 15/400 --muted
span .ticket-face "SA" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Sage" 233x20 right 8 15/500 --ink
span "Check the pond" 348x20 below 6 x48 15/400 --ink
span .error "Refused" 58x20 over x289 y-26 15/400 --bad
time "time" 40x20 right 8 15/400 --muted
span .ticket-face "FE" 24x24 below 43 x16 12/500 --ink-soft on --hover r28
strong "Fern" 255x20 right 8 15/500 --ink
span "Water the herbs" 348x20 below 6 x48 15/400 --ink
span .muted "Used" 37x20 over x311 y-26 15/400 --muted
time "time" 40x20 right 8 15/400 --muted
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --bad=rgb(148,46,66) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## Weather is off
same screen
