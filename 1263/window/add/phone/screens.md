# Add a computer to Factory
phone, 412x839

## I open Compute in Settings
picture 01.png
# page "Compute"
link "Inbox" 76x44 at 8,791 15/400 --muted r12
link "Board" 76x44 right 4 15/400 --muted r12
button "New ticket" 76x44 right 4 15/600 --accent r12
link "Assets" 76x44 right 4 15/400 --muted r12
button "More" chosen 76x44 right 4 15/600 --accent on --hover r12
link .icon-action "Back to Settings" 44x44 over x2 y-787 15/500 --ink-soft r7
h1 "Compute" 69x20 right 4 16/600 --ink
button .page-create "Add a computer" 146x44 right 131 15/600 --accent r7
link .agent-row "computer Claude Code Online" 380x64 below 17 x16 15/400 --ink
colours --accent=rgb(48,76,174) --hover=rgb(221,229,242) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Add a computer"
presses "Add a computer"
picture 02.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,440 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "Do this on the computer where agents should work." 380x20 below 16 x16 15/400 --ink
link "Install Factory" 94x19 below 16 x48 15/400 --accent
span "Run this command to connect it" 214x19 below 17 x48 15/400 --ink
code "factory worker join https://factory.test:40937" (Command) 280x40 below 15 x60 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 348x37 below 12 x48 14/400 --muted
code "--no-sandbox" 99x18 over x147 y-8 14/400 --muted
span "Enter this code when it asks" 190x19 below 34 x48 15/400 --ink
code "[one-time code]" (Code) 280x20 below 25 x60 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I read "Waiting for the computer…"
same screen

## 15 minutes pass without a connection
same screen

## the code is too old
picture 03.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,482 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "Do this on the computer where agents should work." 380x20 below 16 x16 15/400 --ink
link "Install Factory" 94x19 below 16 x48 15/400 --accent
span "Run this command to connect it" 214x19 below 17 x48 15/400 --ink
code "factory worker join https://factory.test:40937" (Command) 280x40 below 15 x60 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 348x37 below 12 x48 14/400 --muted
code "--no-sandbox" 99x18 over x147 y-8 14/400 --muted
span "Enter this code when it asks" 190x19 below 34 x48 15/400 --ink
strong "Code too old" 92x20 below 21 x48 15/500 --warn
button .secondary "Get new code" 124x44 right 132 15/500 --ink on --button-face r7
colours --accent=rgb(48,76,174) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --warn=rgb(117,72,5)

## I press "Get new code"
presses "Get new code"
picture 04.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,440 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "Do this on the computer where agents should work." 380x20 below 16 x16 15/400 --ink
link "Install Factory" 94x19 below 16 x48 15/400 --accent
span "Run this command to connect it" 214x19 below 17 x48 15/400 --ink
code "factory worker join https://factory.test:40937" (Command) 280x40 below 15 x60 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 348x37 below 12 x48 14/400 --muted
code "--no-sandbox" 99x18 over x147 y-8 14/400 --muted
span "Enter this code when it asks" 190x19 below 34 x48 15/400 --ink
code "[one-time code]" (Code) 280x20 below 25 x60 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100)

## I press "Copy command"
presses "Copy command"
picture 05.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,440 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "Do this on the computer where agents should work." 380x20 below 16 x16 15/400 --ink
link "Install Factory" 94x19 below 16 x48 15/400 --accent
span "Run this command to connect it" 214x19 below 17 x48 15/400 --ink
code "factory worker join https://factory.test:40937" (Command) 280x40 below 15 x60 15/400 --ink
button .icon-action "Copied" 44x44 right 8 15/500 --ink-soft on --raised-hover r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 348x37 below 12 x48 14/400 --muted
code "--no-sandbox" 99x18 over x147 y-8 14/400 --muted
span "Enter this code when it asks" 190x19 below 34 x48 15/400 --ink
code "[one-time code]" (Code) 280x20 below 25 x60 15/400 --ink
button .icon-action "Copy code" 44x44 right 8 15/500 --ink-soft r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --raised-hover=rgb(235,240,248)

## I press "Copy code"
presses "Copy code"
picture 06.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,440 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "Do this on the computer where agents should work." 380x20 below 16 x16 15/400 --ink
link "Install Factory" 94x19 below 16 x48 15/400 --accent
span "Run this command to connect it" 214x19 below 17 x48 15/400 --ink
code "factory worker join https://factory.test:40937" (Command) 280x40 below 15 x60 15/400 --ink
button .icon-action "Copy command" 44x44 right 8 15/500 --ink-soft r7
p .join-note "On a Mac, add . Agents can then change everything your account can." 348x37 below 12 x48 14/400 --muted
code "--no-sandbox" 99x18 over x147 y-8 14/400 --muted
span "Enter this code when it asks" 190x19 below 34 x48 15/400 --ink
code "[one-time code]" (Code) 280x20 below 25 x60 15/400 --ink
button .icon-action "Copied" 44x44 right 8 15/500 --ink-soft on --raised-hover r7
span "Waiting for the computer…" 170x18 below 20 x16 14/400 --ink
span .muted "Valid for 15 minutes" 124x18 right 86 14/400 --muted
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --muted=rgb(80,87,100) --raised-hover=rgb(235,240,248)

## I use the new code on "mac-mini"
same screen

## I read "Waiting for mac-mini to start…"
picture 07.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,693 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "joined. Now start it there, with the line that the command printed." 380x40 below 16 x16 15/400 --ink
strong "mac-mini" 69x19 over x16 y-10 15/500 --ink
span "Waiting for mac-mini to start…" 189x18 below 37 x16 14/400 --ink
colours --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73)

## I start Factory on "mac-mini"
same screen

## mac-mini connects with Claude Code ready and Pi needing a login
picture 08.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,575 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "is connected." 380x20 below 16 x16 15/400 --ink
strong "mac-mini" 69x19 over x16 15/500 --ink
strong "Claude Code" 94x20 below 31 x16 15/500 --ink
span "Ready" 274x20 right 12 15/400 --ink
strong "Pi" 13x20 below 28 x16 15/500 --ink
span "Needs a login" 355x20 right 12 15/400 --ink
button .secondary "Done" 61x44 below 30 x223 15/500 --ink on --button-face r7
button "New ticket" 104x44 right 8 15/600 --panel on --action r7
colours --action=rgb(57,86,196) --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --panel=rgb(255,255,255)

## I press "New ticket" in the window
presses "New ticket"
picture 09.png
# dialog "New ticket"
h2 "New ticket" 77x20 at 16,482 15/600 --ink
button .icon-action "Ticket privacy" 44x44 right 211 15/500 --ink-soft r7
button .icon-action "Cancel" 44x44 right 4 15/500 --ink-soft r7
textarea "Ticket title" 380x48 below 8 x16 16/600 --ink
textarea "Description" 380x56 below 12 x16 16/400 --ink r7
button .secondary "Garden" 127x44 below 12 x16 16/400 --ink on --button-face r7
button .assignee-trigger "AA Any agent" (Assignee: Any agent) 245x44 right 8 15/500 --ink on --button-face r7
button .icon-action "Add success criteria" 44x44 below 8 x16 15/500 --ink-soft r7
button .secondary "Due" 52x44 right 8 15/500 --ink on --button-face r7
button .secondary "Priority" 76x44 right 8 15/500 --ink on --button-face r7
button .secondary "Labels" 71x44 right 8 15/500 --ink on --button-face r7
button .secondary "Save draft" 100x44 below 33 x16 15/500 --ink on --button-face r7
button .secondary "Add unassigned" 148x44 right 33 15/600 --ink on --button-face r7
button "Start now" 95x44 right 4 15/600 --panel on color(srgb0.1989410.3001570.684078) r7
colours --button-face=rgb(237,241,247) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73) --panel=rgb(255,255,255)

## I see the new ticket form
same screen

## I try to add a computer on a localhost server
presses "Add a computer"
picture 10.png
# dialog "Add a computer"
h2 "Add a computer" 122x20 at 16,727 16/600 --ink
button .icon-action "Close" 44x44 right 214 y+4 15/500 --ink-soft r7
p "under a name they can reach." 380x40 below 16 x16 15/400 --ink
strong "Other computers can’t reach localhost." 278x19 over x16 y-10 15/500 --ink
link "Share this server" 349x39 over x16 y+10 15/400 --accent
colours --accent=rgb(48,76,174) --ink=rgb(15,25,41) --ink-soft=rgb(55,62,73)

## I learn that other computers cannot reach it
same screen
