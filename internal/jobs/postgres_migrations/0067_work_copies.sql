CREATE TABLE factory_work_copies (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    base_commit TEXT NOT NULL,
    original_commit TEXT NOT NULL,
    left_out INTEGER NOT NULL,
    too_large BOOLEAN NOT NULL
);
