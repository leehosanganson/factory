-- An agent key lets a person's own agent, such as Claude, act for them. Only the SHA-256 of the key is stored.
CREATE TABLE factory_agent_keys(
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    key_hash TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    username TEXT NOT NULL,
    credential TEXT NOT NULL,
    created_at_ms BIGINT NOT NULL,
    last_used_at_ms BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX factory_agent_keys_principal ON factory_agent_keys(principal_id);
CREATE INDEX factory_agent_keys_username ON factory_agent_keys(username);
-- via names the agent that filed a ticket or wrote a comment for the person. Empty means the person did it.
ALTER TABLE factory_threads ADD COLUMN via TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_thread_entries ADD COLUMN via TEXT NOT NULL DEFAULT '';
