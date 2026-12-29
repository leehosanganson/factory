-- What a connected agent may do. The agents that are connected already keep what they can do today.
ALTER TABLE factory_agent_keys ADD COLUMN access_mode TEXT NOT NULL DEFAULT 'write';
-- The ID of the one project the agent works in, or empty for all that its person can open.
ALTER TABLE factory_agent_keys ADD COLUMN project_id TEXT NOT NULL DEFAULT '';
