CREATE TABLE factory_request_templates (
    id TEXT PRIMARY KEY,
    project TEXT NOT NULL CHECK (project <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    task TEXT NOT NULL CHECK (task <> ''),
    agent TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX factory_request_templates_project ON factory_request_templates(project, created_at, id);
