# Notebooks move to PostgreSQL

A server with PostgreSQL and a working [file store](../reference/server-storage.md#files) moves every notebook that still lives in a Worker's folder into the database. It starts by itself, about a minute after the server starts, and moves one notebook at a time. The name, the people who can open it, the history and the comments stay. There is no way back.

With SQLite or memory storage nothing moves.

## Before you update the server

1. Back up each notebook's folder on the Worker, with `.git` and `sources/`, and [the database](../README.md#operate).
2. [Update the Worker](worker-upgrade.md). Keep the folder on one compute only.
3. Keep or discard waiting results. Save or remove files that Git does not hold.

## See that it is done

The server log has one line for each notebook that moved, and one for each new reason why a notebook waits:

```text
notebook: "garden" moved from its folder into the database: 12 notes, 80 versions, 9 files, 0 older versions skipped
notebook: "diary" stays in its folder for now: "Review the waiting changes first."
```

An admin or an operator token can also ask the [HTTP API](../openapi/rest-api-v1.json). Replace `{name}` with the folder name.

| Request | Answer |
| --- | --- |
| `GET /v1/folder/notebooks/{name}/move` | `state`: `folder`, `checking`, `copying`, `database`, or `unknown` while the database does not answer. `message` says why it waits; `reviews`, `changed` and `unreadable` name what to look at |
| `GET /v1/folder/notebooks/{name}/move-check` | Reads the whole folder and changes nothing: `blockers`, `skipped` older versions, and `other` files that stay behind |

## If a notebook waits

It works as before until it moves. Factory tries again after a minute, then after longer pauses of up to an hour. It tries sooner after you keep or discard a result, or restart the Worker.

| It waits for | What to do |
| --- | --- |
| Somebody who writes, an upload, or work of an agent | Nothing. An open page where nobody writes does not hold it up |
| Waiting results or changed files | Keep or discard the results. Save or remove the files |
| The compute is away, or more than one compute has the folder | Start the Worker, or take the folder away from the others |
| The file store | [Set it up](../reference/server-storage.md#files) or repair it |
| A folder that Factory cannot use, or a name that another project has | Follow the reason in the message |

A copy that stops halfway is thrown away, and the notebook stays in its folder. People can read during a copy, but a save waits.

## What stays in the folder

Factory never changes or deletes the old folder, and no longer reads it. It is not in **Settings** > **Code** > **Projects folder** any more, and nothing that changes there reaches Factory. These stay only there:

- older versions that Factory could not read (`skipped`) and files that are not notes, pictures or sources (`other`)
- old Git version links, counts of changed lines, and the review of old results

If the log says `Check the folder for later changes`, compare recent notes with the folder and bring over by hand what is missing. Keep the folder until you have checked the notes, then put it away.
