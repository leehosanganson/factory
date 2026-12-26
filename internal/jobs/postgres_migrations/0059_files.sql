CREATE TABLE factory_files (
    object_key TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL CHECK (kind = 'job_download'),
    job_id TEXT NOT NULL REFERENCES factory_jobs(id),
    name TEXT NOT NULL,
    media_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    sha256 TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending','ready','deleted')),
    created_us BIGINT NOT NULL,
    changed_us BIGINT NOT NULL
);
CREATE UNIQUE INDEX factory_files_ready ON factory_files(job_id, kind) WHERE state = 'ready';
CREATE INDEX factory_files_cleanup ON factory_files(changed_us) WHERE state <> 'ready';
