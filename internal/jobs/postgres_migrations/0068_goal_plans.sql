-- Keep the planning marker even when the goal is deleted or the ticket detached.
ALTER TABLE factory_threads ADD COLUMN plan_goal TEXT;
CREATE INDEX factory_plans ON factory_threads(plan_goal) WHERE plan_goal IS NOT NULL;

CREATE TABLE factory_goal_accept_keys (
    actor TEXT NOT NULL,
    key TEXT NOT NULL,
    goal_id TEXT NOT NULL REFERENCES factory_goals(id) ON DELETE CASCADE,
    proposals TEXT[] NOT NULL,
    PRIMARY KEY (actor, key)
);

CREATE TABLE factory_goal_proposals (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES factory_goals(id) ON DELETE CASCADE,
    plan_id TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    agent TEXT NOT NULL,
    agent_name TEXT NOT NULL,
    suggested TEXT NOT NULL,
    suggested_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    dismissed_by TEXT,
    dismissed_at TIMESTAMPTZ,
    accepted_thread TEXT
);
CREATE INDEX factory_goal_proposals_goal ON factory_goal_proposals(goal_id,created_at);
