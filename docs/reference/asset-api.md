# Asset API

Permissions and limits for the assets of a ticket and the places on a project's canvas. The [OpenAPI file](../openapi/rest-api-v1.json) has the fields.

## Assets of a ticket

| Request | Result |
| --- | --- |
| `GET /v1/threads/{id}` | Has the list as `assets`: first `changed` by the ticket, then `mentioned` in it. |
| `PUT /v1/threads/{id}/assets/{asset_id}` | Links an asset. No body. |
| `DELETE /v1/threads/{id}/assets/{asset_id}` | 204. Removes the link and keeps the asset. An asset mentioned in the text stays listed. |

The ticket's creator, its owner or an operator can change the links. The caller must also be able to open the asset. A malformed ID or the ticket's own ID gets 400. Everything else that cannot be found or opened gets 404.

| Limit | Value |
| --- | --- |
| Linked assets | 100 for each ticket |
| IDs read from the text of a ticket | 200 |
| Notebook pages linked from a run | Those in its first 50 changed files |

If a note or ticket from a run cannot be linked, Factory tries again for up to two minutes and then gives up. The note or ticket itself stays.

## Places on a canvas

| Project | Route, with `GET`, `PUT` and `DELETE` |
| --- | --- |
| One folder | `/ui/api/v1/project-folders/{alias}/canvas` |
| Several folders | `/ui/api/v1/project-groups/{id}/canvas` |

These routes work only in a web session. An API token gets 404. Everyone who may open the project shares one set of places and can change it. If two people move one card, the last one wins. A request holds at most 2,000 places and a folder keeps at most 5,000. `DELETE` forgets the places and deletes no asset.

Places are in the database, so a database backup contains them.

## Events

[Calendar](../features/calendar.md) owns `GET /v1/calendar` and `/v1/events`.
