-- A project groups folders: notebooks and code projects, each named by its alias. A folder without a row stands
-- alone. Who may see a project is decided by who may open its main folder, so nothing about access is stored here.
CREATE TABLE factory_project_groups (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    -- revision changes with the name only. If moving a folder changed it, it would tell of folders a person cannot open.
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    -- created_by is empty once its maker may no longer manage the project. Then only the admin does.
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    changed_by TEXT NOT NULL CHECK (changed_by <> ''),
    changed_at TEXT NOT NULL
);

CREATE TABLE factory_project_group_folders (
    alias TEXT PRIMARY KEY CHECK (alias <> ''),
    group_id TEXT NOT NULL REFERENCES factory_project_groups(id) ON DELETE CASCADE,
    main INTEGER NOT NULL DEFAULT 0 CHECK (main IN (0,1)),
    added_by TEXT NOT NULL CHECK (added_by <> ''),
    added_at TEXT NOT NULL
);

CREATE INDEX factory_project_group_folders_group ON factory_project_group_folders(group_id);
CREATE UNIQUE INDEX factory_project_group_one_main ON factory_project_group_folders(group_id) WHERE main=1;
