ALTER TABLE factory_thread_entries ADD COLUMN skipped_replies TEXT NOT NULL DEFAULT '[]';

CREATE TABLE factory_agent_replies (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    trigger_entry_id TEXT NOT NULL REFERENCES factory_thread_entries(id) ON DELETE CASCADE,
    agent TEXT NOT NULL,
    requested_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(trigger_entry_id, agent)
);
CREATE INDEX factory_agent_replies_thread ON factory_agent_replies(thread_id, created_at);
CREATE INDEX factory_agent_replies_person ON factory_agent_replies(requested_by, created_at);
