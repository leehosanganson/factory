-- A ticket is a Thread with no Job yet: it has no initial Job until an agent is assigned.
ALTER TABLE factory_threads ALTER COLUMN initial_job_id DROP NOT NULL;
ALTER TABLE factory_threads ADD COLUMN task text NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN repository text NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN agent text NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN list_sequence bigint;

CREATE TABLE factory_thread_agent_idempotency (
    principal_id text NOT NULL,
    thread_id text NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    key text NOT NULL,
    agent text NOT NULL,
    job_id text,
    PRIMARY KEY (principal_id, thread_id, key)
);

CREATE INDEX factory_thread_agent_idempotency_thread_idx ON factory_thread_agent_idempotency(thread_id);
