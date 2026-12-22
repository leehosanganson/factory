# Factory taste

This file records the visual choices the owner made from side-by-side mock-ups. Read it before any UI work. It describes what was picked, not general advice. Behaviour decisions (lanes, Undo, approval) live in [the feature docs](../features/rest-web-ui.md).

## 2026-12-19: Linear-style, indigo accent, compact

What was compared: one picks page with the same content (board, request review sheet, notebook page with an agent change) drawn five ways, each borrowing a well-known product's visual language: A Linear-style (compact, hairline dividers, near-monochrome greys and one accent), B Notion-style (document calm, almost no borders), C Things/Apple-style (soft, large titles, rounded groups), D Vercel/Geist-style (stark black and white, mono metadata), E GitHub Primer-style (bordered boxes, coloured labels, dense). The owner first said "Follow closer to Linear", then compared accent variants of A and two densities.

Picked: **A1 Linear-style with the indigo accent** on all three screens (board, review, notebook), and **compact** density. No extra levers. Rejected: B to E as directions, the other accent variants of A, and the comfortable density.

The owner's reason, in their words: "need to seriously deslop the app. take design inspiration from well known application and copy their style until we find our taste", then "Follow closer to Linear". We borrow the visual language only: never another product's name, logo, artwork or exact screens.

## Rules that follow

- **One accent.** Indigo, `#4b52c4` in light and `#9aa0ff` text / `#5a61d6` fill in dark, for the primary button, links, selection, focus, agent avatars and text an agent inserted. Everything else is near-monochrome grey. Status keeps its meaning colours: amber for needs you, indigo for ready and working, green for passed or done, red for failed.
- **Greys.** Light: page `#fcfcfd`, sidebar `#f4f4f6`, card `#fff`, dividers `#e3e3e8`, control borders `#c7c8cf`, ink `#1b1b1f`, secondary ink `#3a3b42`, muted `#55565e`. Dark: page `#0e0f11`, sidebar `#0a0a0c`, card `#16171a`, dividers `#24252a`, control borders `#404147`, ink `#ededf0`, muted `#a5a6ae`. Dark mode is first-class, not an inverted afterthought.
- **Hairlines over boxes.** Separate with 1px dividers and space. No accent rails (thick coloured left borders), no shadow on every block; cards get at most a 1px shadow, sheets and menus a soft one. Controls are identified by a soft border, a light fill, their label or icon and, on a select, a chevron, not by a heavy outline. Keyboard focus has a 2px indigo outline and a soft low-alpha ring. A selected card gets a 1px indigo border on a neutral background. Cards are never tinted: status colour lives in the chip and icon.
- **Compact density.** Desktop list rows 36px, nav rows 32px, buttons 30px, card padding 10 × 12px, 8px gaps. Phone targets stay 44px or more.
- **Type.** One sans family (Inter, then system UI). Body 14px. Card titles, buttons and nav at weight 500. Page titles 18px and sheet or dialog titles 16px, both weight 600. Field labels 14px, weight 500, muted. Notebook text 15px, its title 28px and headings weight 600. Phone form fields 16px so iOS does not zoom. No text below 14px, including chips and times. Mono only for code and diffs.
- **Radius.** 6px for cards, buttons and inputs; 12px for sheets and the New button. Not one soft radius on everything.
- **Icons.** 16px line icons, 1.6 stroke, one weight everywhere. On 2026-12-21 the owner said: "icons with words either means the icon is not clear enough or the words is unneccessary". How the app applies it, chosen by the agents and not yet confirmed by the owner: a control shows a clear icon alone (with a tooltip and an accessible name) or words alone, never both. Buttons, menus and navigation are words. Chevrons, the tick on a chosen option, the search glyph in its field, faces beside names, and status chips and headings stay.
- **Status and people.** A request has eight states, including Todo. Each card shows at most one status chip, and the board hides a chip that repeats its lane. Agents have rounded-square avatars; people have circles.
- **Small parts follow the same system.** One account menu, a segmented theme switch and designed selects with a checked choice and a phone sheet. Filter and the command menu use the same neutral surface, compact rows and thin dividers. Count active filters in an indigo badge. Keep dates native. Use indigo checks for choices and switches only for settings that save immediately. Icon tips show the action and its shortcut in a small keycap; keyboard help uses the same keycaps.
- **Feedback.** One quiet empty state with a useful next step, static placeholder rows after 300 ms, and inline errors with a retry action. In navigation, count unread Inbox notices, not loaded requests. Count badges use tabular figures with at least 4.5:1 contrast. Menus and the single toast fade in over 140 ms. Sheets and the phone drawer slide in over 180 ms. Reduced motion removes these effects and button press motion.
- **Phone navigation.** One title. Keep Requests, Inbox, Notebooks, New and More in a bottom bar above the safe area, out of the way during review and editing. Let the last card scroll fully above the bar. More opens the drawer.
- **Few words.** No helper sentences under controls; status is said once (lane, chip or banner, not all three).
- **Agent changes in text** show inline like tracked changes: inserted text in indigo on a light indigo tint with an underline, removed text struck through in muted grey. No coloured Before/After slabs.

Picks page and slop list were generated during the session and are not committed.
