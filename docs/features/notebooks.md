# Notebooks

A notebook is a project in the projects folder that holds written pages, such as a house renovation plan or a diary. A Worker with `projects_folder` set can create notebooks, list their pages, read a page, save a page, and list, read, and restore a page's history. The signed-in operator dashboard has a **Notebooks** screen for creating notebooks, reading and editing pages, viewing a page's history and its old versions, and handing a request to an agent, described below.

## Where notebooks live

A notebook is a first-level folder under the projects folder. Its directory name is a slug made from the title: lowercase letters, numbers, and dashes, with a numeric suffix such as `-2` when the slug is taken. The title is kept in the notebook's metadata file, so it can be shown without reading the pages. A title has 1 to 80 characters and no control characters.

Each page is a Markdown file directly under `pages/` in the notebook. A page name is 1 to 80 characters of lowercase letters, numbers, dots, underscores, and dashes, starting with a letter or number, followed by `.md`. Names that start with `id_`, or that contain `.env`, `.pem`, or `.npmrc`, are refused. A page can be at most 256 KB, and a notebook may hold at most 200 pages.

Templates create starting pages. The built-in templates are `blank`, `house-renovation`, `property-purchase`, `product-research`, and `diary`. An unknown template is refused.

## History and saves

Every notebook is a versioned project, so each change is recorded. A save made by the person is recorded with the person as author, and a change made outside Factory is recorded with the person as author too. Factory's own commits name `Factory <factory@localhost>`.

A save sends the hash of the version the person last read. If the page has changed since then, the save is refused with a conflict and nothing is overwritten. Saving identical content returns the page without recording a change. A save with an empty hash creates a new page, and it is refused when the page already exists.

Saves write to a temporary file in `pages/` first and then replace the page. A temporary file left behind by an interrupted save is ignored by listing and saving, and is removed once it is more than a minute old.

## Page history

Each page has a history, listed newest first by `GET /v1/folder/notebooks/{notebook}/pages/{file}/history`. Each version has an `id`, which is a full 40-character commit id, a `time`, a `who` of `You` for the person's own saves or `Factory` for anything else, and a short `description`. A Keep that merges work into a page appears as one version. The list holds at most 50 versions, and `truncated` is true when more exist. Who made a version is read from the commit's author, so every commit that is not the person's own, including the first commit, shows as `Factory`. Each commit also records its kind in a `Factory-Kind` trailer, and a restore records the version it restored in a `Factory-Restored` trailer.

`GET /v1/folder/notebooks/{notebook}/pages/{file}/history/{version}` reads one old version without changing anything, and returns its `version` and its `content`. A version id that is not 40 lowercase hex characters, or that does not change this page, answers 404 `not_found`.

`POST /v1/folder/notebooks/{notebook}/pages/{file}/history/{version}/restore` saves that version's content as a new save by the person. Its body is `{"base_hash": "<hash of the page the person is looking at>"}`, which is required. The restore uses the same stale check as a save, so when the page changed since, the answer is 409 `page_changed` and nothing is written. Restoring content the page already has makes no change.

## Reaching the Worker

The Controller does not touch the folder itself. Browser requests under `/v1/folder/notebooks` queue a call, and the Worker picks it up from `POST /v1/worker/notebook/sync`. The Worker polls every 2 seconds, or every second while the Controller is hot after a browser call, runs the calls it was handed in order, then posts each call's result separately. A result the Controller refuses is logged and dropped, so the browser request times out and the person reloads the page.

A call is refused with a service-unavailable answer when no Worker has synced in the last 60 seconds. A browser request that waits more than 10 seconds for its answer gets a gateway-timeout answer, and a call the Controller has not handed out after 15 seconds is dropped unrun. The Controller keeps at most 64 pending calls and 8 for any one notebook; a request beyond those limits is refused as busy.

A timed-out save may still have been applied by the Worker before the timeout, so the person should reload the page to see its state. Messages shown to the person use plain words and do not name version-control terms.

## Dashboard screen

**Notebooks** in the page navigation is shown to signed-in operators only. It lists the notebooks with their titles, and **New notebook** takes a title and a starting template, then opens the new notebook. Each notebook lists its pages by title. Files Factory cannot show appear under **Not shown** as skipped, with the plain reason.

A page opens rendered from Markdown. It supports headings, paragraphs, bullet and numbered lists, block quotes, fenced code, emphasis, strong, inline code, and links. A first top-level heading that repeats the page title is not shown twice, and the other headings sit one level below the page title. Block quotes nest up to eight levels; a deeper `>` shows as text. Only absolute `http` and `https` links are clickable and open in a new tab; any other address, including a `javascript:` address, is shown as its text and address. The renderer builds page content as text, so a page cannot inject HTML.

**Edit page** opens the text in a textarea with **Save** and **Cancel**. Save sends the version the person read. If the page changed since, the screen shows "This page changed while you were editing. Your text is kept below. Reload to see the newest version, then Save to replace it with your text." **Reload** sits next to **Cancel**. It loads the newest version under the editor, under the heading "Latest version", and keeps the person's text in the editor, so nothing typed is lost.

Unsaved text is kept in this browser tab's session storage, keyed by notebook, page, and the version it was typed against. Cancel asks "Discard your unsaved text?" first. Following any link, using Back or Notebooks, or choosing Sign out with unsaved text asks "You have unsaved text on this page. Leave without saving?" and stays on the page if the person declines. If the person leaves anyway, reopening the same page offers **Restore it** or **Discard it** for that text. Closing or reloading the browser tab shows the browser's own prompt.

**History** on a page lists its versions, newest first, each in its own card with its description, its time, and who made it (**You** or **Factory**). The newest entry is marked **Current**, because it is the text the page shows now. A list that is cut short says so. Choosing a version opens it read-only, under an "Old version" notice, and rendered like a page. **Restore this version** asks for confirmation first, then sends the hash of the page as it was when the screen opened. Restoring saves that old text as a new save by the person and returns to the page with a notice. When the page changed since the History was opened, the restore is refused, nothing is written, the screen hides **Restore this version**, and it offers **Reload History** as the one primary action. Leaving History or an old version follows the same unsaved-text rules as the page editor.

On a page, **Edit page**, **History** and **Hand to an agent** are one row of buttons of the same size. **Hand to an agent** shows as pressed while its form is open.

**Hand to an agent** on a page opens a short form, "What should the agent do?". Its help text says that the agent may read the whole notebook, that the request and the notebook text are sent to the AI service, and that the result comes back for review before anything is kept. Sending it admits one job on this notebook through the same request path as other projects, and the screen then shows the job's status with a link to Requests, where the result appears. A retry of the same request, such as after a failed send, reuses one `Idempotency-Key`, so a reply that was lost does not queue a second job; changing the text starts a new key. Text in that form that has not been sent is unsaved text. Keep, Discard and Review of the result are later steps, so the screen does not offer them yet.

## Handing work to an agent

A notebook job is a job whose project is a notebook in the projects folder. The Worker decides this by reading the notebook's own metadata file when the job starts, so nothing in the request can make a project a notebook, and a project that only looks like one is treated as an ordinary project. Before the person's request, the Worker adds a preamble for the agent. It says the agent is a colleague in this person's notebook, that it may read any page, that new material goes in a new page named `pages/<8-character job id>-<short-name>.md`, and that changes to existing text are made in place. It also asks for a source for each fact added, plain language, and work kept to Markdown pages under `pages/`. The short name is at most 60 characters and uses only lowercase letters, digits and dashes, so the page name always fits the page rule. The person's request, the job's recorded request and the commit title are unchanged; only the text the agent receives has the preamble. A follow-up on a notebook job gets the same preamble, with that follow-up's own job id.

Notebook jobs run no project checks. Neither the project's check preset nor operator-configured checks run, and no test command runs. The job's verification evidence records no checks, with the reason "Factory did not run checks because this is a notebook." A notebook job never reports a failed check. Ordinary projects keep their checks.

The result is still one commit on the job's clone, stored in the notebook as `factory/<8-character job id>`. Reviewing, keeping and discarding it are described in [Reviewing agent results](#reviewing-agent-results).

## Reviewing agent results

`GET /v1/folder/notebooks/{notebook}/results/{job}` reviews the result of a succeeded job in that notebook. The job must be a succeeded job whose project is this notebook, and its result must still be saved. Otherwise the answer is 404 `not_found`. The review reads nothing else and changes nothing. It answers `{"kept": bool, "pages": [...], "truncated": bool, "truncated_reason": "..."}`, where `kept` is true once the result has been merged into the notebook. Each page entry has `path`, `title`, `status`, an optional `problem`, and `regions`. A region has 1-based line ranges `before_start`, `before_end`, `after_start` and `after_end`, with the changed text as `before` and `after`. An insertion or deletion has an empty side. At most 200 pages are listed. Regions are given for the listed pages until the total changed text reaches 128 KB, and later regions are left out. Each cap that applies sets `truncated` and is named in `truncated_reason`. A page Factory cannot keep, such as one outside `pages/` or one that is not a regular file, is listed with a `problem`.

`POST .../results/{job}/keep` merges the result into the notebook, with the job's request as the request for the commit subject `Kept Factory's changes: <request>`. A subject longer than 72 characters is cut at the last whole word that fits and ends with `…`. Edits the person made outside Factory are committed first as the person's own save, so the merge stays clean. The merge runs under the notebook's lock, and it is refused without changes in these cases:

- The result changes files outside `pages/`, changes a page Factory cannot read, or changes more than 200 files, the same limit as one notebook's pages. The answer is 422 `result_unsupported`. Discard the result instead.
- The result is already kept. The answer is 409 `result_kept`. If a restore-before has since undone that Keep, the answer is 409 `result_restored`, because Restore no longer applies.
- A page changed both in the notebook and in the result. The answer is 409 `notebook_changes_clash`, with `pages` naming those pages and `base`, `mine` and `theirs` naming the commits that were compared. Nothing is kept.
- Keeping would leave the notebook with more than 200 pages. The answer is 409 `notebook_full`.

`POST .../results/{job}/discard` deletes the saved result. It is refused with 409 `result_kept` once the result has been kept, because the kept version now belongs to the notebook's history. Once a restore-before has undone the Keep, it is refused with 409 `result_restored`. To undo a kept result, use restore-before. Discard does not apply to a kept result.

`POST .../results/{job}/restore-before` puts the pages a kept result changed back to their state before the Keep, as a new save by the person. It is refused with 409 `result_not_kept` when the result is not kept. When a page has changed since the Keep, nothing is restored and the answer is 409 `notebook_pages_changed`, with `pages` naming those pages. Open History on each page to choose a version. The restore is made through the same history as any other save, so it appears in History.

Each refusal answers `{"error": {"code": "...", "message": "..."}}`, and `notebook_changes_clash` and `notebook_pages_changed` also carry the fields named above. The Keep and restore-before checks ignore leftover save files and other entries under `pages/`, as saves do, so they do not block the action. The messages use plain words. The dashboard does not offer these actions yet.

The job's request view labels the job's project as **Notebook: <name>** and never shows code-project wording for it. A notebook job's review headline is "Review the changes before you keep them. Factory does not run checks on notebooks." The view hides the project's result line, so it shows no **Apply to project** or **Undo** and no branch name, and it shows no "no tests or checks ran" note, no pull-request note, and no "Ask Factory to check this work" action. The request view still lists **What changed** for the job's changed files. An operator's dashboard recognises a notebook job while it runs, by matching the job's project against the names of the operator's notebooks. A submitter cannot list the operator's notebooks, so a submitter's dashboard recognises a notebook job from the checks limitation the Worker records once the job has finished.

## Combining clashing results

When a Keep is refused with 409 `notebook_changes_clash`, the result can be combined with an agent. `POST .../results/{job}/combine` requires one `Idempotency-Key` header. Without it the answer is 400 `invalid_request`, and reusing the key for a different result answers 409 `idempotency_conflict`. A retry with the same key and result returns the job it already admitted, and does not run the checks again while that record is held in the Controller's memory. That replay still works after a later Keep of the combined result. After a restart the in-memory record is gone, so a retry runs the checks again, and the refusals and the limit below apply before the job store returns the job it already admitted. A retry can therefore be refused after a restart. The store still admits the job at most once.

The route first checks that the result is still pending, usable, and clashing with the notebook's current pages. When Keep would now apply cleanly, the answer is 409 `notebook_no_clash` with the message "These changes no longer clash. Keep them instead." A kept, restored or missing result gets the same refusals as Keep, and a notebook that would be full after the combined result is kept answers 409 `notebook_full`. Each original result can have at most two combine runs. A third request answers 409 `combine_limit`, and the count covers combine jobs admitted for that result in this notebook, whatever their outcome: a run that failed or was cancelled still counts. Requests are admitted one at a time, so two concurrent requests cannot both pass the limit.

On success the route admits one job and answers 202 with the job in the same shape as other job admissions. The job snapshot's `request` carries a `combine` object with the `result`, `original` and `request` text, and the public job admission refuses that field. The combine job is a standalone job, not a follow-up in the original job's thread, because a job's thread is not recorded in the store. It runs in the same notebook with the original result's agent and carries the original request. The Worker writes three versions of each clashing page into `.factory-combine/` in the job's workspace: `<page>.before.md` with the text both sides started from, `<page>.yours.md` with the notebook's current text, and `<page>.factory.md` with the earlier result's text. It also writes `request.md`. The agent then writes one combined page in place at `pages/<page>.md`. The Worker removes `.factory-combine/` before the result is committed, so those files are never kept. The Worker only prepares these files for a claim that the Controller built from the combine job's own admitted record, never from request text. Notebook jobs still run no project checks.

When the combined result is kept, its merge commit carries a `Factory-Supersedes: <original 8-character short id>` trailer, and the original result is then done. Its Keep, Discard and restore-before answer 409 `result_kept` with the message "A combined version of this result is already kept, so this result is done." Its review reports `kept: true`.

A combine of a combined result is a second generation. Its merge commit records both the combined result it replaced and the root original, so each of them answers 409 `result_kept`. Restoring a kept combined result releases the results its merge replaced, and records that in the restore commit. A released result answers 409 `result_released` to Keep, restore-before and combine, with the message "A combined version of this result was restored, so its changes are not in the notebook. Discard this result to remove it." Discard still works on a released result, which only removes its saved copy and does not change the notebook.

## Current limits

- Listing pages skips entries that are symlinks, folders, names outside the page-name rule, files over 256 KB, or files that are not text, and reports each one with a plain reason. When a notebook has more than 200 valid pages, the first 200 in name order are listed and the list is marked truncated.
- Every Worker that serves a notebook must use the same projects folder, because the notebook is one folder on disk.
- A notebook title is not checked against the aliases of GitHub or Git link projects in the same folder.
