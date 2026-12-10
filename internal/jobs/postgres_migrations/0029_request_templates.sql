CREATE TABLE factory_request_templates (
    id text PRIMARY KEY,
    project text NOT NULL CHECK (project <> ''),
    name text NOT NULL CHECK (name <> ''),
    task text NOT NULL CHECK (task <> ''),
    agent text NOT NULL DEFAULT '',
    created_by text NOT NULL CHECK (created_by <> ''),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX factory_request_templates_project ON factory_request_templates(project, created_at, id);
