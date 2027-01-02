# Old folder notebooks

Factory serves notes only from PostgreSQL and its [file store](../reference/server-storage.md#files). Servers using SQLite or memory storage keep tickets and code projects, and answer `503` ("Notes need PostgreSQL.") on notebook routes.

## Moving an older folder notebook

If a Worker still has a notebook folder from an earlier release, **Settings** > **Code** > **Projects folder** marks it unsupported and names Factory revision `b4cd906`. Factory never edits, deletes, or runs code agents in a notebook folder.

To bring those notes into PostgreSQL:

1. Back up each notebook folder on the Worker (including `.git` and `sources/`) and your PostgreSQL database.
2. Run Factory revision `b4cd906` with PostgreSQL and a working [file store](../reference/server-storage.md#files) until every folder notebook has moved into PostgreSQL.
3. Verify the notes and pictures in Factory, then upgrade back to the current release.
4. Keep the old folder as an offline archive or remove it once you no longer need it. Factory reads only its marker file, to refuse it, and never runs or changes it.
