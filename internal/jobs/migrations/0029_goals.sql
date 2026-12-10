CREATE TABLE factory_goals (
    id TEXT PRIMARY KEY,
    project TEXT NOT NULL CHECK (project <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    description TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    closed_at TEXT
);
CREATE INDEX factory_goals_project ON factory_goals(project, created_at, id);

CREATE TABLE factory_goal_threads (
    thread_id TEXT PRIMARY KEY REFERENCES factory_threads(id) ON DELETE CASCADE,
    goal_id TEXT NOT NULL REFERENCES factory_goals(id) ON DELETE CASCADE,
    attached_by TEXT NOT NULL CHECK (attached_by <> ''),
    attached_at TEXT NOT NULL
);
CREATE INDEX factory_goal_threads_goal ON factory_goal_threads(goal_id, thread_id);
