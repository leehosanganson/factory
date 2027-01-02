# Project access

Who can open a project, what a limit protects, and who may change a project that groups several folders.

## Limits

Every account can open every project until the admin limits one under **Settings → Code**. The admin can always open everything.

| Person | Limited project |
| --- | --- |
| Admin | Opens it and chooses its members |
| Member | Opens it |
| Anyone else | Cannot see its name, tickets, runs, files, pages, goals, schedules, notices or live changes, in the app or the API. They can notice that some project is limited, not which |

A change reaches signed-in people within a few seconds. There is no record of who read what.

After the first limit:

| Project | Starts as |
| --- | --- |
| Known to Factory at that moment | Open |
| Added later, or removed and added again | Admin only |
| Folder that only a stopped Worker can see | Admin only, if the server restarted since. Start every Worker before the first limit |
| Folder made by hand with the name of a deleted one | The deleted folder's members |
| Folder made in Factory | Admin only |

## Requirements

Opening a project again and removing a member always work. To add a limit:

- The server uses PostgreSQL and separate Workers. A server that runs agents itself, such as one on SQLite, cannot limit projects.
- At least one Worker is connected, and each connected Worker uses the Docker sandbox. A stopped Worker counts for 10 minutes.
- For the first limit, a Worker has reported its project folders.

`factory worker` processes that read jobs directly from PostgreSQL are not counted or checked. They never get runs of a limited project, but without the sandbox their agents can read its folder if they can reach it. Keep such folders away from them.

## What an agent can reach

| Agents run | Other projects |
| --- | --- |
| In the Docker sandbox, the default of `factory install` and of a new `make up` stack | Not reachable. The agent gets copies of its own project, its task and earlier runs of the ticket, and only the AI service's network |
| Directly in the Worker: `--sandbox off`, a native Worker, NixOS without a sandbox | All on that Worker, with their `.env` files |
| In the [host sandbox](../features/rest-worker.md#host-sandbox) | Not through files, but the whole network is open. While such a Worker is connected, no project can be limited |
| On Kubernetes | All, with the agent logins, the AI key and the Worker's secret |

Factory gives runs of a limited project only to Workers that report the sandbox. **It cannot check the report**, so run Workers only on machines you trust.

A limit does not hide a project from:

- the admin, and anyone who can read the server's disk, database or backups
- the AI service, which receives the text and files an agent works with
- people with access to the repository on GitHub
- anyone who already read or copied something while it was open to them

## Projects with several folders

A project can group notebooks and code folders; a folder is in at most one. People who can open the **main folder** see the project, and in it only the folders they can open. The folder a project is made with is the main one; a later folder is not until someone chooses it. Without a main folder, only the maker and the admin see the project.

| Action | Who |
| --- | --- |
| Rename, change the picture | Anyone who sees the project |
| Move a folder in or out | Anyone who sees the project, for folders they can open |
| Choose or remove the main folder, delete the project | The maker and the admin |

- A main folder cannot leave while the project has other folders that the person sees.
- Deleting a project keeps its folders.
- A folder that you move out of a project you cannot see leaves that project without a message.
- Connected agents cannot choose or move a main folder (`403`).
- The server needs SQLite or PostgreSQL. A name has at most 80 characters.

The routes belong to the dashboard session; an API token gets `404`. A change sends the `revision` it read, and an older one is refused. Schemas are in the [OpenAPI file](../openapi/rest-api-v1.json).

| Route | Use |
| --- | --- |
| `GET`, `POST /ui/api/v1/project-groups` | List; make one from `name`, `picture` and `folder` |
| `PUT`, `DELETE /ui/api/v1/project-groups/{id}` | Change name, picture or main folder; delete |
| `PUT /ui/api/v1/project-folders/{alias}` | Move a folder |
| `…/canvas` under either address | [Card places on the canvas](../features/rest-server-operations.md#places-on-a-projects-canvas) |
