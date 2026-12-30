CREATE TABLE factory_job_reviews (
    job_id TEXT NOT NULL REFERENCES factory_jobs(id) ON DELETE CASCADE,
    number BIGINT NOT NULL,
    state TEXT NOT NULL,
    head TEXT NOT NULL,
    reviewer TEXT NOT NULL,
    base TEXT NOT NULL,
    reviewed_at TEXT NOT NULL,
    checked_ms BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (job_id, number)
);

CREATE TABLE factory_review_claims (
    scope TEXT PRIMARY KEY,
    until_ms BIGINT NOT NULL
);
