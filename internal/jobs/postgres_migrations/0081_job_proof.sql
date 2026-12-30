CREATE TABLE factory_job_proof (
    job_id TEXT NOT NULL REFERENCES factory_jobs(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    file_key TEXT NOT NULL UNIQUE,
    metadata TEXT NOT NULL,
    content BYTEA,
    PRIMARY KEY (job_id, position)
);
