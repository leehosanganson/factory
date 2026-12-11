CREATE TABLE factory_project_check_presets (
    alias text PRIMARY KEY CHECK (alias <> ''),
    preset text NOT NULL CHECK (preset IN ('automatic', 'website', 'none')),
    updated_at timestamptz NOT NULL
);
