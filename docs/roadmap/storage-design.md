# Storage design: nothing important lives only on a Worker

Step 2 is implemented for job downloads, and [step 3](#order-of-work) has its tables and store. For step 4, any updated Worker can fetch a reading copy of notes already kept in the database, with their pictures. This does not move notebook work off its Worker. The other steps describe the proposed design. On 2026-12-25 the owner asked for "a better solution for file persistency in general", with "a storage account like garage or s3 bucket as a dependency" for assets, and "for code then maybe we need to rely on github". The owner approved the file store design; [Choices for the owner](#choices-for-the-owner) lists them.

The whole picture, with the ways to deploy Factory, is in [The architecture we want](architecture.md).

## The problem

A Worker is the program that runs agents, and it can be on another computer than the server. Today that computer also holds the only copy of most files. This is what the code did on 2026-12-25:

| What | Where it is now | If that Worker is off | If its disk is lost |
| --- | --- | --- | --- |
| Notes, their history and their pictures | A Git repository on one Worker | Nobody can open a note | Lost |
| Files uploaded to a notebook | The same folder, but not in Git | Not reachable | Lost |
| Code of a project without a code host | A Git repository on one Worker | No work on it | Lost |
| Finished code on GitHub or GitLab | A branch and pull request, pushed after a successful run | Safe | Safe |
| Unfinished work on a ticket, and the agent's session | A folder on the Worker that ran it | The ticket waits | Lost |
| Results to download | The server's disk, at most 8 MB each, the newest 200 | Safe until it is one of the older ones | Safe until it is one of the older ones |
| Tickets, comments, schedules, goals | The database | Safe | Safe |

Four more things follow:

- Only one Worker may serve notes and projects, so a second computer cannot help.
- A separate Worker never removes the folders of old tickets, so its disk fills up.
- One heartbeat that fails ends a run, so a restart of the server stops working agents. The interrupted run stays "running" until an operator settles it.
- With the server in Kubernetes and the Worker on a computer at home, every note disappears from view when that computer sleeps.

## The rule

**A Worker can disappear at any moment, and nobody loses a note, a file or finished work.** What can be lost is the work of a run that was still going.

Everything that matters has one home of three:

| Home | Holds | Why there |
| --- | --- | --- |
| **Database** | The text of notes and every saved version, and the list of all assets: type, project, name, who may see it | Small, changes often, needs search, permissions and live editing |
| **File store** (S3 storage, or a folder on the server) | Pictures, uploads, results to download, unfinished work of a ticket | Large, never changes after it is written |
| **Code host** (GitHub and GitLab today) | Code, and the review of its lines | The code already lives there, and Factory does not replace it |

A Worker keeps copies only to work faster. The server hands out files and takes them back.

There is one exception: projects with code but without a code host. See [Code](#code).

## Runs that survive a restart

- A Worker keeps working when a heartbeat fails, and tries again until its claim on the run has ended. The claim lasts long enough for a normal restart or update of the server.
- When a run ends while the server is away, the Worker keeps the result and sends it when the server is back. A result that comes after the claim has ended is stored for people to see, but never replaces newer work.
- A run whose Worker is gone closes by itself after its claim has ended, and says that it was interrupted. The ticket can then go on without an operator. It is never repeated by itself, because it may already have opened a pull request.

## File store

- **Two kinds behind one small interface** (write, read, delete): `folder` for a folder on the server, and `s3` for any S3-compatible service, such as Garage or AWS. The same set of tests runs against both. `folder` is the default, so an install on one computer needs no extra service.
- **A file never changes.** Each upload gets a new random key. The database row holds its name, size, media type and SHA-256 checksum. A new version of a file is a new object, so this design does not need versions in S3, which Garage does not offer.
- **The database decides, never the bucket.** An upload first writes a row marked "pending", then the bytes, then marks the row "ready". Deleting marks the row with the time. A daily job removes only the bytes of rows that have been pending or deleted for seven days, and only then the rows. It never works from a list of the bucket. So a restored older database, or a second Factory on the same bucket, cannot make it remove files it does not know.
- **A file that a kept version of a note uses is never removed.**
- **Backup order:** copy the database first and the files after it, within seven days. Each file that the copy of the database names is then in the copy of the files.
- **Only the server talks to the file store.** Browsers and Workers go through the server, which checks who may see the asset. The bucket stays private, and a Worker outside the cluster needs no key for it.
- **Settings:** the kind, and for S3 the address, region, bucket, prefix, and two file paths for the access key and its secret, as for the other secrets. A missing or impossible setting stops the start. When the store does not answer, the server starts with a warning for admins: notes and tickets work, and pictures and files say that they cannot be loaded.
- **Limits** stay as they are at first: 10 MB for a picture and 20 MB for an upload. Larger files need a way to stream them from a Worker, which can come later.

## Notes

- A note is one row with an ID that stays the same when it is renamed or moved. Each save adds a version with its text, time, author and, for an agent, the run it came from. Restoring adds a new version and removes nothing.
- Live editing already keeps its session in the database. A checkpoint saves a version of the note instead of asking a Worker. The session journal and the version are written separately.
- Notes open, save and search without any Worker. PostgreSQL only at first, because a separate Worker already needs it.
- **You still own plain files.** Notes stay Markdown, and the type of a note stays in its own text. "Download all" gives a folder of `.md` files with their pictures at any time.
- **Agents still work with files.** At the start of a run the Worker gets the notes that the agent may read as Markdown files, each with its version. The rule of today stays: an agent on a code ticket gets a notebook only when everyone who can open that ticket can open the notebook too.
- **What an agent changed comes back as proposals,** one per note: new text, a new note, a new name, or "remove this note". People keep or drop each one or all, and "keep all" is one transaction. When somebody changed the note since the agent got it, the two changes are combined; where both touched the same lines, people see both and choose. A note that was not in the agent's copy is not a deletion.
- Templates, links between notes, reminders, Word and CSV export, and the list of authors keep working as today.
- One server process still owns each open page, so this design does not make two copies of the server possible.

## Code

- **The code host is the only home of code.** As today, a run that succeeded pushes its own branch and opens a pull request.
- **Unfinished work goes to the file store, not to the code host.** At the end of every run, also one that failed or was stopped, the Worker saves the ticket's changed and new files together with the commit they started from. It does so before it publishes, so a push that fails loses nothing. Files that Factory never publishes, such as `.env`, are left out, and the ticket says which. Any Worker can then continue the ticket. Pushing unfinished work to GitHub looks simpler, but a public repository would show it to everyone, and a push can start that repository's automation with code nobody has looked at.
- The first version does not save the agent's session. It can hold private text, and for some agents it lies beside the sign-in, which Factory never copies. On another Worker the agent starts from the ticket's thread and the saved files.
- Saving during a run, every few minutes, comes later: the Docker sandbox hands work out only at the end.
- Once work is saved, a Worker removes the folder of a closed ticket, and its disk no longer fills up.
- **Projects with code but without a code host** stay on their Worker as today, and the project says "Only on this computer". New ones need a repository on a code host. Documents, plans and other results that are not code need none: they become files in the file store.

## Order of work

1. **Runs that survive a restart.** Needs nothing else, and helps every server that is updated.
2. **File store: done for job downloads.** [Configure a folder or S3](../features/rest-server-config.md#job-downloads).
3. **Notes in the database,** with their versions, pictures and uploads, permissions, and the way agents get and return them. This is the large step, in several pull requests, and one notebook at a time switches over. A notebook moves only when it has no result that waits for review. Before the final copy, the server must stop new writes and job claims and wait for outstanding writes and claimed jobs to finish. It must flush or recover every accepted edit that has not reached the folder, including pending text on other servers. Refusing a delayed save is not enough. It must also reserve notebook names before asking a Worker to create a folder, so a name conflict cannot leave an unwanted folder behind. The server copies pages, versions, pictures and uploads, compares the count and checksum of each, and only then switches. The old folder is not touched. Done so far: `internal/jobs/notes.go` with migration `0060_notes.sql` keeps notes, their versions, and the metadata of pictures and uploads in PostgreSQL. The contents of pictures and uploads are not in the database. `internal/api/notebook_database.go` asks for each call whether the database or a Worker keeps the notebook. It can list, read, save and restore the notes of a notebook in the database, and show their history. Connected agents can list notebooks and pages and read current page text within their existing permissions. They can create pages, but cannot read history, suggest edits or restore versions there. Search includes notes from both locations. Database notes also show links and reminders. Users can edit live, and a finished job can return a new note. The Controller stores pictures and uploaded documents in the file store and checks their size and checksum on read. Pictures, source files and **Download all** work without a Worker. Daily cleanup removes abandoned and deleted files after seven days, except pictures used by a kept version. Agent runs that need a notebook folder are not available there. No user command, setting or route creates or moves such a notebook. PostgreSQL servers already check the location of existing Worker notebooks for page requests and job admission.
4. **Link existing:** a note that is visible in a second project is one row and not a copy. The screen shows who gains access before anyone confirms, and stopping it takes the note away at once.
5. **Unfinished work** in the file store, and cleaning up on Workers. Until then, a ticket goes on only on the computer that has its files.
6. **Remove the old way** of keeping notes. This waits until a server with SQLite can keep notes in its database too; until then such a server keeps the folder.

Until step 3 is done, a trial server must not hold notes that matter, unless its Worker is always on and its folder is copied.

## What was not chosen

| Option | Why not |
| --- | --- |
| Notes as objects in S3 | Every save would need the database and S3 to agree. Live editing, search and permissions need the database anyway. |
| Notes in a Git repository on the server | Closest to today, but search, permissions and links between projects stay outside it, and every save needs Git. |
| A network folder shared by server and Workers | Git and file locks are fragile on network folders, and a Worker at home would need access to the storage. |
| S3 for everyone | One kind less to test, but everyone with one computer would have to run one more service. Getting started is already among Factory's weakest points in the [council](../competitive-review.md). |
| Bundling MinIO | Its open-source version is no longer maintained. Garage covers what this design needs. |

## Choices for the owner

1. **Do notes move from files on a disk into the database?** Recommended: yes. They stay Markdown and can be downloaded at any time, but you can no longer open the live folder in another editor.
2. **Must everybody run S3 storage?** Recommended: no. A folder by default, and S3 for Kubernetes and for anyone who has it. The homelab uses its Garage.
3. **Do new code projects need a code host?** Recommended: yes. It is the simplest way to never lose code, but a person without such an account can then only start projects with notes, files and tickets.

## Open points

- Garage in the homelab keeps a single copy on network storage. This design protects against losing a Worker, not against losing the storage itself. That needs a second copy, and the owner has put backups aside for now.
- The backup and restore commands must include the file store when it is a folder, and say clearly when it is S3 and not included.
- How many versions of a note to keep is open. Keeping all is the starting point.
