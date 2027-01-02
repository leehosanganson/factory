# Factory taste

How Factory looks. Follow it for every new screen and feature, and whenever you fix a design flaw. How to work (one job per view, words, process, announcements) is in the [UI design skill](../../.agents/skills/ui-design/SKILL.md). Behaviour (lanes, Undo, approval) is in [Shared screen behavior](../development/web-app.md#shared-screen-behavior), [Ticket board](../features/board.md) and [Review a ticket](../features/review.md). Where this file and the code disagree, `frontend/src/styles/base.css` and `frontend/src/styles/buttons.css` are right: fix this file in the same pull request. A change to the direction itself needs the owner's choice from pictures first.

**Utilitarian and minimalistic: Linear first, with a small touch of Apple.** The Deep colours, light and dark. A screen is balanced when:

1. **One left edge.** The title sits in the same bar at the same place on every page, and the content starts on one line.
2. **Three widths.** A note, a list page, and the full width for the Board, the Calendar and a project's canvas. Values are below.
3. **One main action**, in the same form and place on every page.
4. **Weight goes to the work.** Titles are the strongest thing; marks, dates, faces and borders are quieter.
5. **Same thing, same look.** A row, a status mark, a face, a date and an empty page look the same everywhere.

## Working rules

- **New feature:** use `Page`, the tokens and the shared controls before you write CSS. It should look as if it was always there beside the Board, a list page and a ticket.
- **Flaw:** fix it in the shared style so every page gets the fix. Record what does not belong in your change; do not copy it.
- **Sample people and agents:** use a role name (Builder, Designer, Product, Tester, Writer) or a plain bot name, never a human first name, in samples, docs or pictures.
- **Four layouts:** check a phone, an iPad upright, an iPad sideways and a desktop, in light and dark. Allow for Safari's bars and the keyboard. Touch targets are 44px; no action needs hover.

## Values

Checked against `frontend/src/styles/base.css` by `node frontend/import-rules.mjs` (part of `make frontend-check`). Everything else in this file names a token; the value is in base.css.

| Token | Light | Dark |
| --- | --- | --- |
| `--paper` (page) | `#fbfcfe` | `#101620` |
| `--sunk` (sidebar) | `#eff3fa` | `#070b12` |
| `--lane` (board lane) | `#eff3fa` | `#18202b` |
| `--panel` (card) | `#fff` | `#222c39` |
| `--raised` (menu, dialog) | `#fff` | `#293341` |
| `--line` (divider) | `#dbe1eb` | `#354050` |
| `--raised-line` | `#d0d7e2` | `#3b434f` |
| `--control-line` (field edge) | `#70757c` | `#9299a5` |
| `--ink` | `#0f1929` | `#e9f2ff` |
| `--ink-soft` | `#373e49` | `#d6dfec` |
| `--muted` | `#505764` | `#b2bdce` |
| `--accent` (text) | `#304cae` | `#a5bfff` |
| `--action` (fill) | `#3956c4` | `#516dd8` |
| `--review` | `#5841bd` | `#bba6ff` |

| Token | Value |
| --- | --- |
| `--reading-width` (a note) | `720px` |
| `--page-width` (a list page) | `960px` |
| `--row-height` (desktop) | `36px` |
| `--button-height` (desktop; 44px on a phone) | `30px` |
| `--radius` (controls) | `7px` |
| `--radius-md` (cards) | `9px` |
| `--radius-lg` (menus, sheets, dialogs) | `12px` |

Type is Inter; the page title is `--type-title`, a ticket `--type-ticket`, a note `--type-note` and its text `--type-read`.

## Rules

- **Page.** Every main page uses `Page` from `frontend/src/page.tsx`: one bar with title, count and tools, then the content. Set only `--page-max` (`--page-width`, `--reading-width` or `100%`); no page has its own margins. A short list never stretches over the window.
- **Buttons.** One flat family in `frontend/src/styles/buttons.css`. `+ New ticket` is a blue row aligned with Inbox, or a plus in the phone bar. A page bar creates with blue words and no box. At most one solid blue button, the decision, per view or dialog. A ticket on the Board carries no decision button, as a card or as a row. Open the ticket to make the decision. The words of the **Needs you** lane are amber while it holds a card. Only a new ticket that could not be saved keeps **Retry** and **Discard**, because there is no ticket to open. That is where the solid blue button belongs. Download is that button when it stands alone, and an icon beside other actions. Cancel, Send back, menus and pickers are grey (`--button-face`) without an edge. Quiet actions and icons have no fill until hover. Danger is red words; solid red only confirms it. Send back is words, not an icon.
- **Board cards.** Title first, at most two lines. Then the reason or question, if any. While an agent works, show its latest step here on one muted line. One row below: project mark and name on the left; failed check, due day and one face on the right. The day has no calendar and no weekday; only an overdue one has an icon. Line up the faces at the right edge. When the only detail is the face, put it beside the title. Show the whole project name or only its mark, never a cut one. The one other mark is a small icon for a result that is ready to download or saved on the server. No age, no second face and no mark for a passed check: they are in the ticket. A lane is at least 264px wide; when the lanes do not fit, they scroll sideways.
- **Ticket.** Two columns when the ticket itself has 860px, in the pop-up and on the full page. The wide left one holds the title, the description, the comment or answer box, the discussion and Details. The quiet right one, 332px with its inner space, holds the status, assignee, dates, priority, labels and goal, then **Success criteria**, **Changed** and **Mentioned**. It has no ground, box or line of its own, stays in place while the discussion moves, and scrolls by itself when it is taller than the window. Its words all start on one line, with marks, faces and check boxes left of it. The decision stays on the left with the result it is about. With less room it is one column: title, facts, description, Success criteria, Changed, Mentioned, comment box, discussion. Both are the same elements in the same order for the keyboard and a screen reader, so words and focus stay when a tablet turns: description, facts, lists, comment box, discussion. In one column the facts therefore stand above the description but come after it for the keyboard.
- **Folding.** A small icon at the right of the sidebar’s top line, level with the logo and the search, folds the sidebar to a 52px strip. There it takes the place of the logo, at the same height. The top line stays in sight while the rest scrolls. The key `[` does the same. Keep the Inbox count and project marks, and give each icon a name on focus and hover. The button at the far right of a two-column ticket folds the right column. Centre the folded discussion at no more than 736px in the pop-up or 1080px on the full page. The full page grows to 1440px with the side open. Limit prose there to 100ch; let code, tables and pictures take the available width. Put the facts on a quiet line below the title and let them wrap between items. The ticket’s button opens again in the same place. Leave the phone and the upright tablet rail alone.
- **Ticket threads.** Lead with the description, then the comment or answer box. For the assets, use plain rows, not another card: type, title, ID where it fits (in the narrow column the tip shows it instead, and the name wraps on focus) and the face of whoever changed or mentioned it. Stack the two lists. Use the Board’s folding headings with a count and trailing chevron. Start open with the five newest in each and omit empty headings. Put the filter and order above the messages, newest first. Give each message a `1px` `--line` edge, `--radius-md` corners and space on the page surface. Put the name and time above the text. A thin line on the left joins the faces and event dots, from the first mark to the last. Keep each run’s files, checks and actions in that same block. Events are plain lines. Only an open question and its answer field get amber.
- **Success criteria.** Plain rows with a checkbox, the words and a small face for whoever checked the line. Use muted text for checked lines, never a line through them. Keep one count beside the heading. In one column it moves to the ticket bar when the list is out of sight; in two columns the list stays on the right. When the column is folded, the count by the decision opens it at the list. While lines are open, show that same count beside the decision, with the checklist icon in place of the heading. Keep the Board cards as they are.
- **One accent.** Blue (`--accent`, `--action`) for the primary button, links, selection, focus, working, and text an agent inserted. Everything else is grey with a little of the same blue. Status keeps its colour: amber `--warn` needs you, blue working, violet `--review` ready to review, green `--ok` passed or done, red `--bad` failed.
- **Colours have one home.** A colour for text, a surface or a line is a token in base.css with a light and a dark value; a page's style names the token. Shadows, print and colours that tell people apart keep their own values. Text is 4.5:1 on every surface it stands on, and an edge a control needs is 3:1. Dark mode is first-class.
- **Named spaces.** Use the steps from `--space-1` to `--space-12` for every gap, padding and margin. A size between two steps takes the larger one (6 becomes 8, 10 becomes 12), so that text stays apart. The page header uses `--space-1`, so its height stays the same. Keep a typed number only for a fine line of 1 or 2 pixels, or where it places something exactly, such as a touch area that is larger than its row.
- **Hairlines over boxes.** Separate with 1px `--divider`s and space. On a desktop a lane with tickets is one quiet well in `--lane`; an empty lane is only its heading. On a phone each ticket is its own card. A card has at most `--shadow-card`; sheets and menus have `--shadow`. A selected card gets a 1px `--accent` border on a neutral background. Cards are never tinted: status colour lives in the chip and icon.
- **Glass.** Only menus may blur what is behind them, and not when the person asks for less transparency or more contrast.
- **Factory mark.** Two workshop roofs share one arched door, beside the word Factory on entry screens and in the sidebar.
- **Icons.** Rounded 16px line icons, 1.5 to 1.6 stroke. A familiar icon with a tooltip and accessible name, or words, never both; the sidebar has both, the phone bar icons alone. A tooltip is one quiet line, 28px high: `--meta` words in `--ink` on `--panel` with a `--line-strong` edge, and the key in `--muted`. There are two exceptions. A name wider than 260px, such as a long project name, wraps and makes the tooltip higher. The tooltip of a link to an asset has two lines, with the full name on the second, and keeps the raised surface of a small card. It opens below its control, and beside the strip of a folded sidebar, so that it covers no other icon. Selection ticks, disclosure arrows and identity marks stay.
- **Status and people.** One plain state mark from `frontend/src/ticket-status.ts`, no tinted plate, no repeated lane status. Work shows on the state arc. Agents and people show initials on neutral grey: rounded squares for agents, circles for people. Project stamps mix 52% project colour with `--stamp-base`. A 1px state-colour ring marks whoever must act, including you, at 3:1 contrast.
- **Repeats are marks.** A schedule row shows seven weekday initials: bold on soft grey squares for run days, plain for the rest, softer when paused.
- **Small parts.** Filter and the command menu share one neutral surface; active filters are a blue count badge. Blue checks for choices; switches only for settings that save at once.
- **Feedback.** An empty page has one short line and one action, no picture; on an empty Schedules page `New schedule` is centred with that line. Errors are inline with a retry. Inbox counts unread notices, not loaded tickets.
- **Saving.** Show everyday changes at once and send them in order. If saving fails, undo only that change or keep the person’s words in place with a reason, **Try again** and **Discard**. Wait for confirmation before showing an agent as working, an approval, a merge, sign-in, a key, an invitation or a permanent deletion as done.
- **Motion.** Quiet and quick, 100 to 250 ms, and only to show where something came from or went.
  - A press shows in the next frame, before the server answers. A movement never holds up an action, and a new one starts from where the last one is.
  - What a hand holds stays exactly under it. Let go, it goes on with the speed of the hand and settles without a bounce; a flick counts. Escape or a lost pointer brings it back.
  - A menu grows from its button, a ticket from its card, and a phone sheet from the edge. They leave the same way. Neighbours slide to make room and to close a gap. A page changes with a short fade.
  - Nothing repeats except the mark of real work. Nothing new pushes a card away from under the pointer.
  - Only `transform` and `opacity` move, through `frontend/src/motion.ts`. Its lengths and easing are `--menu`, `--rise`, `--open` and `--ease`. A layer says in CSS where it goes; `motion.ts` explains how. With reduced motion nothing travels, and a drag still follows the pointer.
- **Phone navigation.** A bottom bar of icons above the safe area: Inbox, Board, New ticket, Assets, More (the drawer). It stays out of the way of review and editing.
- **Agent changes in text** are inline like tracked changes: inserted text blue on a light blue tint with an underline, removed text struck through and muted.

## States

Cells name the tokens in base.css. `-` means the part has no such state. The main button's hover and press darken its fill (buttons.css).

| Part | Rest | Hover | Pressed | Focus | Waiting | Disabled |
| --- | --- | --- | --- | --- | --- | --- |
| Main button | fill `--action`, ink `--on-action` | darker `--action` | darker still | `--focus` outline, `--focus-soft` ring | `--accent-tint`, `--accent` underline | `--button-off`, `--muted` |
| Secondary button | `--button-face` | `--button-over` | `--button-down` | as main | as main | as main |
| Quiet or icon button | no fill | `--hover` | `--button-down` | as main | as main | as main |
| Segment | no fill, `--ink-soft` | `--hover` | `--button-down` | as main | - | as main |
| Field | `--panel`, edge `--control-line` | edge `--control-hover` | - | as main | - | `--hover`, `--muted` |
| Select | as secondary, with a chevron | as secondary | as secondary | as main | - | as main |
| Menu row | no fill on `--raised` | `--hover` | - | `--hover` | - | `--muted` |
| List row | edge `--divider` | edge `--control-hover` | - | as main | - | - |
| Board card | `--panel`, `--shadow-card`, no decision button | edge `--control-hover`, tools in place | opens ticket | `--accent` edge, tools in place | - | - |

The chosen segment is `--accent` text with a 2px underline and no track; it and a page bar's blue words use a lighter pressed fill, so the text stays 4.5:1 in dark. The command menu's search row shows focus as a blue underline, not as a ring. A chosen menu row is `--accent-tint`; a selected card or row has an `--accent` edge.

## Never

- Never a letter f for the mark: it looks like Facebook.
- Never another product's name, logo, artwork or exact screens; we borrow only the visual language.
  Exception: sign-in services show their logo beside their name on buttons and in Account.
- Never a chat window, assistant panel, question box or `Ask` button for an agent: the owner calls it an anti-pattern for how AI joins the app.
- Never an icon beside words in a control: the icon is unclear or the words are unnecessary. The exceptions, such as the sidebar, chevrons, ticks and faces, are listed in `frontend/e2e/icon-or-words.spec.ts`.
- Never a coloured left rail or a tinted card: status lives in the chip and icon.
- Never a status colour for decoration, and never colour alone: add the icon and a label or `aria-label`.
- Never a page's own margins or left edge: `Page` sets them.
- Never a colour value in a page's style: use a token.
- Never an action that needs hover: touch has none.
- Never `aria-live`, `role="status"` or `role="alert"` in a screen: use `announce()` (`make frontend-check` fails).
- Never a gradient for decoration, blur outside menus, or a second icon library or emoji icons.
- Never the word "summon": say Assign.

## Left out on purpose

- Chat or an "ask the agent" feature of any kind ([product brief](../roadmap/product-brief.md#design-principles)).
- Code review inside Factory, line by line or file by file; the host reviews the lines.
- Channels and message threads; a conversation lives on a note or a ticket.
- Folders people make; assets have a fixed type ([notes](../features/notes.md)).
- Helper sentences under controls, introductions and instructions.
- A model picker when making an agent: it starts on the harness default ([agents](../features/agents.md#an-agents-model)).
- Settings that do not help the main job, such as an accent colour picker.
- Treating the phone as a small desktop.

## How we got here

Where an entry disagrees with the rules above, the rules win.

- **2026-12-19:** Linear-style, compact. The owner: "need to seriously deslop the app. take design inspiration from well known application and copy their style until we find our taste", then "Follow closer to Linear".
- **2026-12-25:** the Deep colours, replacing the indigo. The owner asked for "elevated, in a sense that it feels polished and will thought out to be productive and smooth to use", and picked with "Try with Deep, make sure we still have light and dark mode".
- **2026-12-26:** rounder and softer: "i want the icons to be a bit more rounded, an apple vibe", then "not just icons, the whole app in general, closer to apple vibe". Replaced the same day.
- **2026-12-26:** "Looking at the previews, I think I would want it to be back to closer to linear but with a bit of apple vibe only" and "I think the theme is utilitarian and minimalistic". Apple stays at soft corners, rounded icons and short movement.
- **2026-12-26:** balance. "it feels better but still have areas that are imbalanced". Approved: "Looks better now. Note the style direction as something on the repo to be followed consistently for new features and overall design when flaws are found along the way".
- **2026-12-27:** corrected Deep, less blue. "Agents and schedules look alright now but the color scheme is a bit off"; picked with "Go with a".
- **2026-12-28:** flat buttons. "The buttons feel pretty awful actually"; direction A of two picked with "Button does with A".
- **2026-12-28:** quiet cards. The owner: "Feels like the board layout can use a better design - the button are overly imbalanced." Decisions moved inside the ticket.
- **2026-12-28:** roomy cards. The owner: "The tickets feel so crowded at the moment." Fewer things on a card, and lanes that keep their width.
- **2026-12-29:** a ticket in two columns, so what counts as finished stays in sight while people talk. The discussion is on the left and what the ticket is about on the right.
