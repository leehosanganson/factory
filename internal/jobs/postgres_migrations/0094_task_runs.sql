ALTER TABLE factory_threads ADD COLUMN tasks_started_by TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_threads ADD COLUMN tasks_stopped BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE factory_threads ADD COLUMN tasks_wait TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_ticket_tasks ADD COLUMN agent TEXT NOT NULL DEFAULT '' CHECK (agent='' OR person='');
ALTER TABLE factory_ticket_tasks ADD COLUMN assignee_kind TEXT GENERATED ALWAYS AS
    (CASE WHEN agent<>'' THEN 'agent' WHEN person<>'' THEN 'person' ELSE 'none' END) STORED;
ALTER TABLE factory_ticket_tasks ADD COLUMN notified BIGINT NOT NULL DEFAULT 0;
CREATE TABLE factory_ticket_task_runs (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    task_id TEXT NOT NULL REFERENCES factory_ticket_tasks(id),
    revision BIGINT NOT NULL,
    UNIQUE(task_id, revision)
);
