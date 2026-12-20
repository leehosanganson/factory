# Factory taste

This file records the visual choices the owner made from side-by-side mock-ups. Read it before any UI work. It describes what was picked, not general advice. Behaviour decisions (lanes, Undo, approval) live in [the feature docs](../features/rest-web-ui.md).

## 2026-12-19: Linear-style, indigo accent, compact

What was compared: one picks page with the same content (board, request review sheet, notebook page with an agent change) drawn five ways, each borrowing a well-known product's visual language: A Linear-style (compact, hairline dividers, near-monochrome greys and one accent), B Notion-style (document calm, almost no borders), C Things/Apple-style (soft, large titles, rounded groups), D Vercel/Geist-style (stark black and white, mono metadata), E GitHub Primer-style (bordered boxes, coloured labels, dense). The owner first said "Follow closer to Linear", then compared accent variants of A and two densities.

Picked: **A1 Linear-style with the indigo accent** on all three screens (board, review, notebook), and **compact** density. No extra levers. Rejected: B to E as directions, the other accent variants of A, and the comfortable density.

The owner's reason, in their words: "need to seriously deslop the app. take design inspiration from well known application and copy their style until we find our taste", then "Follow closer to Linear". We borrow the visual language only: never another product's name, logo, artwork or exact screens.

## Rules that follow

- **One accent.** Indigo, `#4b52c4` in light and `#9aa0ff` text / `#5a61d6` fill in dark, for the primary button, links, selection, focus, agent avatars and text an agent inserted. Everything else is near-monochrome grey. Status keeps its meaning colours: amber for needs you, indigo for ready and working, green for passed or done, red for failed.
- **Greys.** Light: page `#fcfcfd`, sidebar `#f4f4f6`, card `#fff`, hairlines `#e3e3e8`, ink `#1b1b1f`, secondary ink `#3a3b42`, muted `#5d5e66`. Dark: page `#0e0f11`, sidebar `#0a0a0c`, card `#16171a`, hairlines `#24252a`, ink `#ededf0`, muted `#9b9ca4`. Dark mode is first-class, not an inverted afterthought.
- **Hairlines over boxes.** Separate with 1px dividers and space. No accent rails (thick coloured left borders), no shadow on every block; cards get at most a 1px shadow, sheets and menus a soft one.
- **Compact density.** Desktop list rows 36px, nav rows 32px, buttons 30px, card padding 10 × 12px, 8px gaps. Phone targets stay 44px or more.
- **Type.** One sans family (Inter, then system UI). Body and titles 14px, weight 500 for titles and buttons, 600 only for a page heading in a document. Phone page title 17px. Notebook text 15px, its title 30px. No text below 14px, including chips and times. Mono only for code and diffs.
- **Radius.** 6px for cards, buttons and inputs; 12px for sheets and the New button. Not one soft radius on everything.
- **Icons.** 16px line icons, 1.6 stroke, one weight everywhere.
- **Few words.** No helper sentences under controls; status is said once (lane, chip or banner, not all three).
- **Agent changes in text** show inline like tracked changes: inserted text in indigo on a light indigo tint with an underline, removed text struck through in muted grey. No coloured Before/After slabs.

Picks page and slop list were generated during the session and are not committed.
