# Factory taste

This is Factory's style direction. Follow it for every new screen and feature, and whenever you fix a design flaw. Behaviour decisions (lanes, Undo, approval) live in [the feature docs](../features/rest-web-ui.md).

## The direction now

**Utilitarian and minimalistic: Linear first, with a small touch of Apple.** The Deep colours, light and dark. The owner approved this look on 2026-12-26: "Looks better now. Note the style direction as something on the repo to be followed consistently for new features and overall design when flaws are found along the way".

A screen is right when it is balanced:

1. **One left edge.** The page's title sits in the same bar at the same place on every page, and its content starts on one line. Moving between pages never feels like the app changes size.
2. **Three widths.** A note is 720px wide, a list page is 960px and centred, and only the Board, the Calendar and a project's canvas use the full width. A short list never stretches over the window, so a title stays near its date.
3. **One main action.** It has the same form and place on every page.
4. **Weight goes to the work.** The titles are the strongest thing on the page. Marks, dates, faces and borders are quieter.
5. **Same thing, same look.** A row, a status mark, a face, a date and an empty page look the same everywhere.

[Rules that follow](#rules-that-follow) has the details and sizes. The dated entries under [How we got here](#how-we-got-here) are history: where one of them disagrees with the rules, the rules win.

## New features and flaws

- **Building something new:** use the shared page layout, tokens and controls before you write new CSS. Compare a screenshot of it beside the Board, a list page and a ticket. It should look as if it was always there.
- **Finding a flaw:** fix it to these rules in the shared style, so every page gets the fix, and look at the other pages that use it. When it does not belong in your change, record it as project guidance says and do not copy it.
- **A rule is missing or wrong:** change it here in the same pull request as the code. A change to the direction itself needs the owner's choice from pictures first.
- **Code, docs and comments move together:** when a look or behaviour changes, update this file, the feature docs and the comments that describe it in the same pull request.

## How we got here

### 2026-12-19: Linear-style, indigo accent, compact

What was compared: one picks page with the same content (board, request review sheet, notebook page with an agent change) drawn five ways, each borrowing a well-known product's visual language: A Linear-style (compact, hairline dividers, near-monochrome greys and one accent), B Notion-style (document calm, almost no borders), C Things/Apple-style (soft, large titles, rounded groups), D Vercel/Geist-style (stark black and white, mono metadata), E GitHub Primer-style (bordered boxes, coloured labels, dense). The owner first said "Follow closer to Linear", then compared accent variants of A and two densities.

Picked: **A1 Linear-style with the indigo accent** on all three screens (board, review, notebook), and **compact** density. No extra levers. Rejected: B to E as directions, the other accent variants of A, and the comfortable density.

The owner's reason, in their words: "need to seriously deslop the app. take design inspiration from well known application and copy their style until we find our taste", then "Follow closer to Linear". We borrow the visual language only: never another product's name, logo, artwork or exact screens.

### 2026-12-25: the Deep colours

What was compared: the same real screens (board, request, note, canvas, Inbox, Assets) in light and dark in today's colours and three schemes: Calm (violet greys, indigo), Warm (oat paper, blue-violet) and Deep (blue-tinted sidebar, near-white pages, a richer blue, navy at night). The owner had asked: "I want the color scheme to be elevated, in a sense that it feels polished and will thought out to be productive and smooth to use".

Picked: **Deep**, in the owner's words: "Try with Deep, make sure we still have light and dark mode". It began as a trial and stayed. It replaces the indigo and the greys of 2026-12-19; compact density and everything else stay.

Changed after the pick, by the agents and not by the owner, so that the existing contrast tests pass: muted text in light, secondary ink in dark, and the edge and fill of a disabled button in dark. The picked colour for the left bar was never used, because the picture the owner chose from drew the bar in the sunken colour, so it was left out.

### 2026-12-26: rounder and softer (mostly replaced the same day)

- The owner said: "i want the icons to be a bit more rounded, an apple vibe", then "not just icons, the whole app in general, closer to apple vibe".
- Chosen by the agents to reach that, and not yet confirmed by the owner: the corner sizes, the light shadows, the frosted bars and menus, the raised thumb in switches, and settings as grouped cards. The Deep colours, light and dark, the density and the 44px phone targets stay as they were.
- The drawings are our own. No Apple symbols, fonts or screens are copied or shipped.

### 2026-12-26: utilitarian and minimalistic, Linear first

The owner said: "Looking at the previews, I think I would want it to be back to closer to linear but with a bit of apple vibe only" and "I think the theme is utilitarian and minimalistic".

Use compact rows, aligned facts and one main action. Keep the Deep colours. Use space before lines and lines before boxes. Keep common actions in reach. The Apple influence stops at soft corners, rounded icons and short movement.

The agents chose the measurements below, quiet navigation buttons, plain state marks and a ring for whose turn it is. These choices replace the earlier softer treatment.

### 2026-12-26: balance, approved

After the first pass the owner said: "it feels better but still have areas that are imbalanced". The largest cause was that sparse lists stretched to the same edges as a month grid, and titles started at a different place on each page. One bar, three widths, one form for the main action, full rows on phones and quieter marks fixed that. The owner's answer to the pictures: "Looks better now".

### 2026-12-27: corrected Deep, less blue

The owner said: "Agents and schedules look alright now but the color scheme is a bit off". Blue faces and solid day marks competed with titles and made it hard to tell a paused schedule from one that was on.

What was compared: the Board, a ticket, a note, Users, an agent and Schedules on a computer and a phone, in light and dark. Today's Deep stood beside A (corrected blue), B (neutral greys with steel blue) and C (warm greys with petrol blue).

Picked: **A**, in the owner's words: "Go with a". Keep the cool greys, lift the dark surfaces and give controls clearer edges. Keep faces and day marks neutral so the blue switch stands out.

Two dark mode corrections after the pick keep the existing contrast limits. We lightened secondary ink so its contrast on a card stays at least three points above muted text. We darkened the names of unavailable programs on New agent to keep 3:1 contrast with the names you can pick.

## Rules that follow

- **Four layouts.** Design and check every screen on a phone, an iPad upright, an iPad sideways and a computer, in light and dark. Allow for Safari’s bars, the keyboard and safe areas. Use 44px touch targets and make actions available without hover.

- **Page layout.** Every main page uses `Page` from `frontend/src/page.tsx`: one bar with the title, count and tools, then the content. `--page-max` sets the width: `--page-width` (960px) for lists, `--reading-width` (720px) for a note, `100%` for a board or calendar. Do not set a page's own margins. An empty or failed page rests at one height, `--rest-space`.
- **Flat buttons (direction A).** Use the shared rules in `frontend/src/styles/buttons.css`. **+ New ticket** is a blue row aligned with Inbox, or a plus in the phone bar. A page bar creates with blue words and no box. At most one solid blue button makes the decision in a view or dialog. Download is the main action when it stands alone and an icon beside Approve. Cancel, Send back, menus and pickers have a quiet grey fill without an edge. Quiet actions and icons have no fill until hover. Use red words for danger and solid red only to confirm it.
- **Button states.** Underline the selected segment without a track. Hover changes the fill and press deepens it without moving. A waiting action has a blue tint and an underline. A disabled action has readable muted text and no edge. Keep the blue focus ring and keep outlines on fields. Text needs 4.5:1 contrast in both themes. Where a control needs a visible edge, keep 3:1 contrast.
- **One accent.** A deep blue for the primary button, links, selection, focus and text an agent inserted: `#304cae` text and `#3956c4` fill in light, `#a5bfff` text and `#516dd8` fill in dark. Everything else is a grey with a little of the same blue. Status keeps its meaning colours: amber for needs you, blue for working, violet (`--review`) for ready to review, green for passed or done, red for failed.
- **Greys.** Light: page `#fbfcfe`, sidebar and board lanes `#eff3fa`, card `#fff`, dividers `#dbe1eb`, control borders `#70757c`, ink `#0f1929`, secondary ink `#373e49`, muted `#505764`. Dark: page `#101620`, sidebar `#070b12`, board lanes `#18202b`, card `#222c39`, dividers `#354050`, control borders `#9299a5`, ink `#e9f2ff`, secondary ink `#d6dfec`, muted `#b2bdce`. Dark menus and popovers sit one step up on `#293341` with `#3b434f` lines. Dark mode is first-class, not an inverted afterthought.
- **Colours have one home.** A colour for text, a surface or a line is a token in `frontend/src/styles/base.css` with a light and a dark value; a page's style names the token. Shadows, print and the colours that tell people apart keep their own values. Text keeps at least 4.5:1 on every surface it stands on. The offline page, the installed app's start screen and the browser's own bar repeat the page colour.
- **Hairlines over boxes.** Separate with 1px dividers and space. On a computer a board lane with tickets is one quiet well in `--lane`, which stays visible in dark; an empty lane is only its heading, and groups across the page have no well. On a phone each ticket is its own card. No accent rails (thick coloured left borders), no shadow on every block; cards get at most a 1px shadow, sheets and menus a soft one. Controls are identified by a soft border, a light fill, their label or icon and, on a select, a chevron, not by a heavy outline. Keyboard focus has a 2px blue outline and a soft low-alpha ring. The command menu's search row shows focus as a blue underline instead, because the row fills the top of the menu (chosen by the agents, not by the owner). A selected card gets a 1px blue border on a neutral background. Cards are never tinted: status colour lives in the chip and icon.
- **Compact density.** Desktop list rows 36px, nav rows and buttons 30px, card padding 10 × 12px, 8px gaps. Touch targets stay 44px or more.
- **Type.** Inter, then system UI. Body 14/20px, metadata 13px, card titles 14px at 500. Page titles 15–16px at 600, ticket titles 20px, note titles 28px and note text 16/26px. Phone text 15–16px, inputs 16px.
- **Radius.** Controls 7px, cards 8–9px, menus, sheets and dialogs 12px. Nest corners with room for the gap.
- **Glass.** Only menus may blur what is behind them. Keep them solid for reduced transparency or more contrast.
- **Factory mark.** Two workshop roofs share one arched door. Show it beside the word Factory on entry screens and in the sidebar. Never a letter f: the owner finds it too similar to Facebook. The tab uses the same silhouette.
- **Icons.** Rounded 16px line icons with a 1.5–1.6 stroke. Use a familiar icon with a tooltip and accessible name or use words. Sidebar navigation has both; the phone bar has icons alone. Keep selection ticks, disclosure arrows and identity marks.
- **Status and people.** One plain state mark, no tinted plate or duplicate lane status. Show work on the state arc. Agents and people show initials on neutral grey: rounded squares for agents, circles for people. Project stamps mix 52% project colour with a fixed grey base. A 1px state-colour ring marks the person who must act, including you. Keep the accessible name and at least 3:1 ring contrast.
- **Choices that repeat are marks, not sentences.** In a schedule row, show seven weekday initials. Use bold letters on soft grey squares for run days and lighter letters without a fill for the rest. Give a monthly date the same fill inside a calendar outline. Soften the ink and fill when paused.
- **Small parts follow the same system.** One account menu, a segmented theme switch and designed selects with a checked choice and a phone sheet. Filter and the command menu use the same neutral surface, compact rows and thin dividers. Count active filters in a blue badge. Keep dates native. Use blue checks for choices and switches only for settings that save immediately. Icon tips show the action and its shortcut in a small keycap; keyboard help uses the same keycaps.
- **Feedback.** One short line and one action when empty, no picture. On an empty Schedules page, centre **New schedule** with that line instead of placing it in the bar. Show static placeholder rows after 300 ms and inline errors with a retry action. In navigation, count unread Inbox notices, not loaded tickets. Count badges use tabular figures with at least 4.5:1 contrast. Menus and the single toast fade in over 140 ms. Sheets and the phone drawer slide in over 180 ms. Reduced motion removes these effects.
- **Phone navigation.** One title. Keep Inbox, Board, New ticket, Assets and More, as icons, in a bottom bar above the safe area, out of the way during review and editing. Let the last card scroll fully above the bar. More opens the drawer.
- **Few words.** No helper sentences under controls; status is said once (lane, chip or banner, not all three). On 2026-12-23 the owner said of a mock-up: "the ui design feels like a giant wall of text - use more icons and design to a 9.5/10 ui that expects human to use their brains to interpret the ui". So leave out introductions and instructions, and let icons, faces, position and movement carry the meaning. A control with only an icon keeps its tooltip and accessible name.
- **No chatbot.** No chat window, assistant panel, question box for an agent or "Ask" button (owner, 2026-12-23). See the [product brief](../roadmap/product-brief.md#design-principles).
- **Agent changes in text** show inline like tracked changes: inserted text in blue on a light blue tint with an underline, removed text struck through in muted grey. No coloured Before/After slabs.

Picks page and slop list were generated during the session and are not committed.
