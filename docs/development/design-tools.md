# Design tools

Commands that draw the screens of Factory. The rules for when you need a design are in [Contributing](../../CONTRIBUTING.md#issues).

## Set up

In `frontend/`, with [pnpm](packages.md):

```sh
pnpm install --frozen-lockfile
pnpm exec playwright install chromium
```

Or set `PLAYWRIGHT_CHROMIUM_EXECUTABLE` to a compatible browser. Films need `ffmpeg` with the `libwebp` and `libwebp_anim` encoders.

## Write a journey down

Records any scenario of [`frontend/journeys`](../../frontend/journeys) from the running app. Run `make build` at the root, then in `frontend/`:

```sh
pnpm run journey "Approve after the fix" --out /tmp/today
```

The words are part of a scenario's name, or its tag. For each window size you get:

| File | Holds |
| --- | --- |
| `screens.md` | Each step, what is pressed, and every part with its name in the code, size, distance, text and colours |
| `journey.png` | All screens in order |
| `film.webp` | The walk with its animations and a dot at each press; waits are cut. An animated picture, because GitHub does not play a linked video |

Compare with an earlier folder:

```sh
pnpm run journey "Approve after the fix" --out /tmp/now --against /tmp/agreed
```

It prints the lines that differ, draws `compare.png` and exits with 1 when something differs. Work that runs by itself can be a moment further in the next run: repeat the command before you call it a difference.

## Design file

[`library/factory-ui.fig`](https://github.com/leehosanganson/factory/tree/mock-ups/library) on the `mock-ups` branch holds the current screens and parts. Work in a copy.

1. Open it in OpenPencil. On **Screens**, duplicate the frame to change: **Ticket page**, **Ticket pop-up**, **Board**, **Inbox**, **Project** or **New ticket**, each at 1440 × 900 and 390 × 844, light and dark. The hidden layer **Window ends** marks the bottom of the first view.
2. Edit the copy beside the original. Take new controls from **Parts** in the same theme.
3. Export only the changed frame. Name new, changed and removed parts in the issue.

Do not draw these known differences as changes: letters a pixel or two wider, no thin ring around some faces, lighter empty checkboxes in dark mode, icons as pictures.

After a change to a shared part, make the file again from a clean checkout of `main`, and replace it on the branch with its two pictures:

```sh
npm install --prefix /tmp/pencil --ignore-scripts @open-pencil/cli@0.19.0
OPENPENCIL_DIR=/tmp/pencil pnpm run library /tmp/factory-ui.fig
```

Add `--screens "Board,Inbox"` for some screens only. `node --test library.test.mjs` checks the part keys, and with `OPENPENCIL_DIR` the saved screens too.

## Pictures of the README

Update the examples in [`frontend/media`](../../frontend/media/), then run `pnpm run media` in `frontend/`. It builds Factory and writes both themes and the share picture to [`docs/media`](../media/). Inspect every result, including the films. Correct the script, not the images.
