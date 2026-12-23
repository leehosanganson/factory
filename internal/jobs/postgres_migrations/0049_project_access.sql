-- No rows means no project was ever limited, so every project is open. Once there are rows, a project
-- without one is closed.
CREATE TABLE factory_project_access (
    alias text PRIMARY KEY CHECK (alias <> ''),
    limited boolean NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    changed_by text NOT NULL CHECK (changed_by <> ''),
    changed_at timestamptz NOT NULL
);

CREATE TABLE factory_project_members (
    alias text NOT NULL REFERENCES factory_project_access(alias) ON DELETE CASCADE,
    person_id text NOT NULL CHECK (person_id <> ''),
    PRIMARY KEY (alias, person_id)
);
