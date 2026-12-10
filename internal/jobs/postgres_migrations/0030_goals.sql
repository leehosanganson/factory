CREATE TABLE factory_goals (
    id text PRIMARY KEY,
    project text NOT NULL CHECK (project <> ''),
    name text NOT NULL CHECK (name <> ''),
    description text NOT NULL DEFAULT '',
    created_by text NOT NULL CHECK (created_by <> ''),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    closed_at timestamptz
);
CREATE INDEX factory_goals_project ON factory_goals(project, created_at, id);

CREATE TABLE factory_goal_threads (
    thread_id text PRIMARY KEY REFERENCES factory_threads(id) ON DELETE CASCADE,
    goal_id text NOT NULL REFERENCES factory_goals(id) ON DELETE CASCADE,
    attached_by text NOT NULL CHECK (attached_by <> ''),
    attached_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX factory_goal_threads_goal ON factory_goal_threads(goal_id, thread_id);
