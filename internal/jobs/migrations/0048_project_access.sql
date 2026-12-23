-- No rows means no project was ever limited, so every project is open. Once there are rows, a project
-- without one is closed.
CREATE TABLE factory_project_access (
    alias TEXT PRIMARY KEY CHECK (alias <> ''),
    limited INTEGER NOT NULL CHECK (limited IN (0,1)),
    revision INTEGER NOT NULL CHECK (revision > 0),
    changed_by TEXT NOT NULL CHECK (changed_by <> ''),
    changed_at TEXT NOT NULL
);

CREATE TABLE factory_project_members (
    alias TEXT NOT NULL REFERENCES factory_project_access(alias) ON DELETE CASCADE,
    person_id TEXT NOT NULL CHECK (person_id <> ''),
    PRIMARY KEY (alias, person_id)
);
