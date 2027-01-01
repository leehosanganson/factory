# See what a ticket used
phone, 412x839

## I open the spring planting ticket
picture 01.png
# dialog "Ticket review"
link .ticket-project "Garden" 74x44 at 16,12 14/400 --ink-soft
span "Ticket" 41x18 right 135 14/400 --muted
button .asset-tag-id "A-41" (Copy A-41) 37x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Draw the spring planting plan" 380x26 below 12 x16 20/600 --ink
button "Updated 17 days ago by you" 204x44 below 0 x12 14/400 --muted r7
span .status-chip "Done" 36x18 below 17 x36 14/400 --ok r999
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
h3 "Tasks" 45x20 below 29 x16 15/600 --ink
div .muted "At the same time" 380x18 below 8 x16 14/400 --muted
span .ticket-face "CC" 24x24 below 10 x16 12/500 --ink-soft on --hover r28
span "Plan the beds" 92x20 right 8 15/400 --ink
span .muted "Claude Code" 87x18 right 8 14/400 --muted
span .muted "800K tokens" 84x18 right 77 14/400 --muted
span .ticket-face "SC" 24x24 below 23 x16 12/500 --ink-soft on --hover r28
span "Check spacing" 101x20 right 8 15/400 --ink
span .muted "Scout" 37x18 right 8 14/400 --muted
span .muted "400K tokens" 84x18 right 117 14/400 --muted
span "Tokens 1.2M" 90x20 below 42 x40 15/500 --ink-soft
textarea "Add a comment" 277x44 below 87 x16 16/400 --ink on --panel r7
button .secondary "Comment" disabled 95x44 right 8 15/500 --muted on --button-off r7
summary "Details" 380x44 below 24 x16 14/400 --muted
colours --button-off=rgb(241,244,248) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73) --panel=rgb(255,255,255)

## I open its tokens
picture 02.png
# dialog "Ticket review"
link .ticket-project "Garden" 74x44 at 16,12 14/400 --ink-soft
span "Ticket" 41x18 right 135 14/400 --muted
button .asset-tag-id "A-41" (Copy A-41) 37x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Draw the spring planting plan" 380x26 below 12 x16 20/600 --ink
button "Updated 17 days ago by you" 204x44 below 0 x12 14/400 --muted r7
span .status-chip "Done" 36x18 below 17 x36 14/400 --ok r999
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
h3 "Tasks" 45x20 below 29 x16 15/600 --ink
div .muted "At the same time" 380x18 below 8 x16 14/400 --muted
span .ticket-face "CC" 24x24 below 10 x16 12/500 --ink-soft on --hover r28
span "Plan the beds" 92x20 right 8 15/400 --ink
span .muted "Claude Code" 87x18 right 8 14/400 --muted
span .muted "800K tokens" 84x18 right 77 14/400 --muted
span .ticket-face "SC" 24x24 below 23 x16 12/500 --ink-soft on --hover r28
span "Check spacing" 101x20 right 8 15/400 --ink
span .muted "Scout" 37x18 right 8 14/400 --muted
span .muted "400K tokens" 84x18 right 117 14/400 --muted
span "Tokens 1.2M" 90x20 below 42 x40 15/500 --accent
div "Claude Code · Opus" 254x20 below 20 x16 15/400 --ink
div "800K" 122x20 right 4 15/400 --ink
span "about $ 4.10 ·" 85x17 over x274 14/400 --muted
span "320K input · 452K cached · 28K output" 380x18 below 2 x16 14/400 --muted
div "Scout · Atlas" 339x20 below 17 x16 15/400 --ink
div "400K" 37x20 right 4 15/400 --ink
span "188K input · 200K cached · 12K output" 380x18 below 0 x16 14/400 --muted
textarea "Add a comment" 277x44 below 83 x16 16/400 --ink on --panel r7
button .secondary "Comment" disabled 95x44 right 8 15/500 --muted on --button-off r7
summary "Details" 380x44 below 24 x16 14/400 --muted
colours --accent=rgb(48,76,174) --button-off=rgb(241,244,248) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73) --panel=rgb(255,255,255)

## I follow its project link
presses "Garden"
picture 03.png
# page "Garden"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .project-skip "Skip to content" 127x44 over x16 y-871 15/400 rgb(0,0,238) on --panel
button .picture-button "Change picture" 44x44 below 40 x4 15/600 --panel r12
button .project-name "Garden" 74x44 right 0 16/600 --ink on --hover r7
button .secondary "GitHub issues" 123x44 right 43 15/500 --ink on --button-face r7
button .page-create "Add" (Add to project) 56x44 right 4 15/600 --accent r7
button .icon-action "Project options" 44x44 right 4 15/500 --ink-soft r7
button .stat-closed "Last 4 weeks 18 done 3 days to done 1.5 days waiting, mostly for review" 380x48 below 17 x8 15/400 --muted r7
h2 "Tickets" 56x20 below 22 x16 15/600 --ink
link "Choose a pickup window" 276x48 below 18 x54 15/600 --ink
time "time" 18x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Fix duplicate reservations" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Repair the greenhouse door" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
span .ticket-face "MA" 24x24 right 12 10/500 --ink-soft on --hover r50
link "Order the compost" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
button .quiet "Show all" 77x44 below 13 x40 15/500 --muted r7
h2 "Goals" 380x20 below 24 x16 15/600 --ink
link .project-goal "Open the seed library 6 of 12 done Jan 19" (Open the seed library, 6 of 12 done · Due Tue Jan 19, 2027) 380x83 below 12 x16 15/500 --ink
h2 "Notes" 44x20 below 22 x16 15/600 --ink
link "Welcome" 294x20 below 33 x53 15/500 --ink
time "time" 28x18 right 8 14/400 --muted
h2 "Up next" 380x20 below 112 x16 15/600 --ink
time "time" 72x18 below 27 x16 14/400 --muted
link "Due Choose a pickup window" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Fix duplicate reservations" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Map the garden entrance" 296x48 right 12 15/500 --ink
h2 "Finished tickets" 380x20 below 24 x16 15/600 --ink
link "Add up the year’s harvest" 276x48 below 12 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Plan the January workday" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
img .ticket-face "PA" (Priya) 24x24 right 12 12/500 --ink-soft on --hover r50
link "Clear snow from the path" 277x48 below 13 x54 15/500 --ink
time "time" 17x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
link "Publish the seed list" 276x48 below 13 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Close the garden for winter" 267x48 below 13 x54 15/500 --ink
time "time" 27x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
h2 "Assets" 53x20 below 48 x16 15/600 --ink
button .quiet "Links to notes" 107x44 right 220 15/500 --ink-soft r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I open the project statistics
presses "Last 4 weeks 18 done 3 days to done 1.5 days waiting, mostly"
picture 04.png
# page "Garden"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .project-skip "Skip to content" 127x44 over x16 y-871 15/400 rgb(0,0,238) on --panel
button .picture-button "Change picture" 44x44 below 40 x4 15/600 --panel r12
button .project-name "Garden" 74x44 right 0 16/600 --ink r7
button .secondary "GitHub issues" 123x44 right 43 15/500 --ink on --button-face r7
button .page-create "Add" (Add to project) 56x44 right 4 15/600 --accent r7
button .icon-action "Project options" 44x44 right 4 15/500 --ink-soft r7
button .stat-toggle "Last 4 weeks" 129x44 below 17 x8 15/400 --muted r7
button "18 done" chosen 79x44 below 0 x8 15/600 --accent r7
button "3 days to done" 123x44 right 0 15/400 --muted r7
button "1.5 days waiting" 133x44 right 0 15/400 --muted r7
button "16 of 18 right first time" 179x44 below 0 x8 15/400 --muted r7
button "8 open" 65x44 right 0 15/400 --muted r7
button "1 late" 55x44 right 0 15/400 --muted r7
button "4.5M Tokens" 109x44 below 0 x8 15/400 --muted r7
button "4 weeks" chosen 89x44 below 16 x4 15/600 --accent r7
button "12 weeks" 89x44 right 0 15/500 --ink-soft r7
button "5 Dec 7" (Week of Dec 7: 5 done) 95x176 below 10 x16 15/400 --muted r4
button "7 Dec 14" (Week of Dec 14: 7 done) 95x176 right 0 15/400 --muted r4
button "2 Dec 21" (Week of Dec 21: 2 done) 95x176 right 0 15/400 --muted r4
button "4 This week" (This week: 4 done) 95x176 right 0 15/400 --muted r4
h2 "Waited longest" 109x20 below 28 x16 15/600 --ink
link "Draw the spring planting plan Waited 8 days for review Dec 15 CC" 380x54 below 20 x16 15/500 --ink
link "Write the winter newsletter Waited 3 days for review, 1 day for an answer Dec 16" 380x72 below 1 x16 15/500 --ink
link "Publish the seed list Waited 3 days for review Dec 28 CC" 380x54 below 1 x16 15/500 --ink
link "Ask the school about Saturdays Waited 3 days for an answer Dec 17 PA" 380x54 below 1 x16 15/500 --ink
link "Plan the January workday Waited 1 day for review, 1 day for an answer Dec 30 PA" 380x72 below 1 x16 15/500 --ink
button .quiet "Show all 18" 96x44 below 8 x8 15/500 --ink-soft r7
h2 "Tickets" 56x20 below 47 x16 15/600 --ink
link "Choose a pickup window" 276x48 below 18 x54 15/600 --ink
time "time" 18x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Fix duplicate reservations" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Repair the greenhouse door" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
span .ticket-face "MA" 24x24 right 12 10/500 --ink-soft on --hover r50
link "Order the compost" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
button .quiet "Show all" 77x44 below 13 x40 15/500 --muted r7
h2 "Goals" 380x20 below 24 x16 15/600 --ink
link .project-goal "Open the seed library 6 of 12 done Jan 19" (Open the seed library, 6 of 12 done · Due Tue Jan 19, 2027) 380x83 below 12 x16 15/500 --ink
h2 "Notes" 44x20 below 22 x16 15/600 --ink
link "Welcome" 294x20 below 33 x53 15/500 --ink
time "time" 28x18 right 8 14/400 --muted
h2 "Up next" 380x20 below 112 x16 15/600 --ink
time "time" 72x18 below 27 x16 14/400 --muted
link "Due Choose a pickup window" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Fix duplicate reservations" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Map the garden entrance" 296x48 right 12 15/500 --ink
h2 "Finished tickets" 380x20 below 24 x16 15/600 --ink
link "Add up the year’s harvest" 276x48 below 12 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Plan the January workday" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
img .ticket-face "PA" (Priya) 24x24 right 12 12/500 --ink-soft on --hover r50
link "Clear snow from the path" 277x48 below 13 x54 15/500 --ink
time "time" 17x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
link "Publish the seed list" 276x48 below 13 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Close the garden for winter" 267x48 below 13 x54 15/500 --ink
time "time" 27x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
h2 "Assets" 53x20 below 48 x16 15/600 --ink
button .quiet "Links to notes" 107x44 right 220 15/500 --ink-soft r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I press Tokens
presses "4.5M Tokens"
picture 05.png
# page "Garden"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --accent-tint r12
link .project-skip "Skip to content" 127x44 over x16 y-871 15/400 rgb(0,0,238) on --panel
button .picture-button "Change picture" 44x44 below 40 x4 15/600 --panel r12
button .project-name "Garden" 74x44 right 0 16/600 --ink r7
button .secondary "GitHub issues" 123x44 right 43 15/500 --ink on --button-face r7
button .page-create "Add" (Add to project) 56x44 right 4 15/600 --accent r7
button .icon-action "Project options" 44x44 right 4 15/500 --ink-soft r7
button .stat-toggle "Last 4 weeks" 129x44 below 17 x8 15/400 --muted r7
button "18 done" 75x44 below 0 x8 15/400 --muted r7
button "3 days to done" 123x44 right 0 15/400 --muted r7
button "1.5 days waiting" 133x44 right 0 15/400 --muted r7
button "16 of 18 right first time" 179x44 below 0 x8 15/400 --muted r7
button "8 open" 65x44 right 0 15/400 --muted r7
button "1 late" 55x44 right 0 15/400 --muted r7
button "4.5M Tokens" chosen 115x44 below 0 x8 15/600 --accent on --hover r7
button "4 weeks" chosen 89x44 below 16 x4 15/600 --accent r7
button "12 weeks" 89x44 right 0 15/500 --ink-soft r7
button "600K Dec 7" (Week of Dec 7: 600K tokens) 95x176 below 10 x16 15/400 --muted r4
button "2.9M Dec 14" (Week of Dec 14: 2.9M tokens) 95x176 right 0 15/400 --muted r4
button "480K Dec 21" (Week of Dec 21: 480K tokens) 95x176 right 0 15/400 --muted r4
button "500K This week" (This week: 500K tokens) 95x176 right 0 15/400 --muted r4
h2 "Most tokens" 91x20 below 36 x16 15/600 --ink
link "Write the winter newsletter 1.6M tokens Dec 16 CC" 380x54 below 20 x16 15/500 --ink
link "Draw the spring planting plan 1.2M tokens Dec 15 CC" 380x54 below 1 x16 15/500 --ink
link "Add a variety filter 480K tokens Dec 21 CC" 380x54 below 1 x16 15/500 --ink
link "Compare heater prices 320K tokens Dec 10 CC" 380x54 below 1 x16 15/500 --ink
link "Publish the seed list 320K tokens Dec 28 CC" 380x54 below 1 x16 15/500 --ink
link "Collect growing tips 280K tokens Dec 8 CC" 380x54 below 1 x16 15/500 --ink
link "Add up the year’s harvest 180K tokens Dec 31 CC" 380x54 below 1 x16 15/500 --ink
link "Show the pickup hours 120K tokens Dec 14 CC" 380x54 below 1 x16 15/500 --ink
h2 "Tickets" 56x20 below 47 x16 15/600 --ink
link "Choose a pickup window" 276x48 below 18 x54 15/600 --ink
time "time" 18x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Fix duplicate reservations" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
span .ticket-face "PA" 24x24 right 12 12/500 --ink-soft on --hover r50
link "Repair the greenhouse door" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
span .ticket-face "MA" 24x24 right 12 10/500 --ink-soft on --hover r50
link "Order the compost" 266x48 below 13 x54 15/500 --ink
time "time" 28x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
button .quiet "Show all" 77x44 below 13 x40 15/500 --muted r7
h2 "Goals" 380x20 below 24 x16 15/600 --ink
link .project-goal "Open the seed library 6 of 12 done Jan 19" (Open the seed library, 6 of 12 done · Due Tue Jan 19, 2027) 380x83 below 12 x16 15/500 --ink
h2 "Notes" 44x20 below 22 x16 15/600 --ink
link "Welcome" 294x20 below 33 x53 15/500 --ink
time "time" 28x18 right 8 14/400 --muted
h2 "Up next" 380x20 below 112 x16 15/600 --ink
time "time" 72x18 below 27 x16 14/400 --muted
link "Due Choose a pickup window" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Fix duplicate reservations" 296x48 right 12 15/500 --ink
time "time" 72x18 below 15 x16 14/400 --muted
link "Due Map the garden entrance" 296x48 right 12 15/500 --ink
h2 "Finished tickets" 380x20 below 24 x16 15/600 --ink
link "Add up the year’s harvest" 276x48 below 12 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Plan the January workday" 275x48 below 13 x54 15/500 --ink
time "time" 19x18 right 12 14/400 --muted
img .ticket-face "PA" (Priya) 24x24 right 12 12/500 --ink-soft on --hover r50
link "Clear snow from the path" 277x48 below 13 x54 15/500 --ink
time "time" 17x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
link "Publish the seed list" 276x48 below 13 x54 15/500 --ink
time "time" 18x18 right 12 14/400 --muted
img .ticket-face "CC" (Claude Code) 24x24 right 12 12/500 --ink-soft on --hover r28
link "Close the garden for winter" 267x48 below 13 x54 15/500 --ink
time "time" 27x18 right 12 14/400 --muted
img .ticket-face "MA" (Mira) 24x24 right 12 10/500 --ink-soft on --hover r50
h2 "Assets" 53x20 below 48 x16 15/600 --ink
button .quiet "Links to notes" 107x44 right 220 15/500 --ink-soft r7
colours --accent=rgb(48,76,174) --accent-tint=rgb(234,240,252) --button-face=rgb(237,241,247) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --panel=rgb(255,255,255)

## I open the ticket that used most
presses "Write the winter newsletter 1.6M tokens Dec 16 CC"
picture 06.png
# dialog "Ticket review"
link .ticket-project "Garden" 74x44 at 16,12 14/400 --ink-soft
span "Ticket" 41x18 right 132 14/400 --muted
button .asset-tag-id "A-42" (Copy A-42) 40x44 right 4 14/400 --muted r7
link .icon-action "Open full page" 44x44 right 4 15/500 --ink-soft r7
button .icon-action "Close" 44x44 right 4 15/500 --ink-soft r7
h2 "Write the winter newsletter" 380x26 below 12 x16 20/600 --ink
button "Updated 16 days ago by you" 204x44 below 0 x12 14/400 --muted r7
span .status-chip "Done" 36x18 below 17 x36 14/400 --ok r999
link .assignee-link "CC Claude Code" 117x24 right 0 15/400 rgb(0,0,238)
button .icon-action "Add success criteria" 44x44 right 0 15/500 --ink-soft r7
button .icon-action "Add ticket fields" 44x44 right 0 15/500 --ink-soft r7
span "Tokens 1.6M" 91x20 below 20 x40 15/500 --ink-soft
textarea "Add a comment" 277x44 below 87 x16 16/400 --ink on --panel r7
button .secondary "Comment" disabled 95x44 right 8 15/500 --muted on --button-off r7
summary "Details" 380x44 below 24 x16 14/400 --muted
colours --button-off=rgb(241,244,248) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --ok=rgb(17,95,73) --panel=rgb(255,255,255)
