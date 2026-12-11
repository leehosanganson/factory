CREATE TABLE factory_project_check_presets (
    alias TEXT PRIMARY KEY CHECK (alias <> ''),
    preset TEXT NOT NULL CHECK (preset IN ('automatic', 'website', 'none')),
    updated_at TEXT NOT NULL
);
