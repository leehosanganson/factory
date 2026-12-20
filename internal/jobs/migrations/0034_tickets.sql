-- factory:foreign-keys-off
-- A ticket is a Thread with no Job yet, so initial_job_id becomes nullable. SQLite cannot drop
-- NOT NULL in place, so the table is rebuilt with foreign key enforcement off; the runner checks
-- every foreign key before it commits.
CREATE TABLE factory_threads_rebuilt (
    id TEXT PRIMARY KEY NOT NULL,
    submitter TEXT NOT NULL,
    created_at TEXT NOT NULL,
    initial_job_id TEXT UNIQUE REFERENCES factory_jobs(id) ON DELETE CASCADE,
    completed_at TEXT,
    completed_by TEXT,
    done_cycle INTEGER NOT NULL DEFAULT 0,
    owner TEXT,
    owner_changed_by TEXT,
    owner_changed_at TEXT,
    due_date TEXT,
    task TEXT NOT NULL DEFAULT '',
    repository TEXT NOT NULL DEFAULT '',
    agent TEXT NOT NULL DEFAULT '',
    list_sequence INTEGER
);

INSERT INTO factory_threads_rebuilt(id, submitter, created_at, initial_job_id, completed_at, completed_by, done_cycle, owner, owner_changed_by, owner_changed_at, due_date)
SELECT id, submitter, created_at, initial_job_id, completed_at, completed_by, done_cycle, owner, owner_changed_by, owner_changed_at, due_date FROM factory_threads;

DROP TABLE factory_threads;

ALTER TABLE factory_threads_rebuilt RENAME TO factory_threads;

CREATE TABLE factory_thread_agent_idempotency (
    principal_id TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES factory_threads(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    agent TEXT NOT NULL,
    job_id TEXT,
    PRIMARY KEY (principal_id, thread_id, key)
);

CREATE INDEX factory_thread_agent_idempotency_thread_idx ON factory_thread_agent_idempotency(thread_id);
