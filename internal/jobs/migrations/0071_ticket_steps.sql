CREATE TABLE factory_ticket_steps (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('build','check')),
    builder TEXT NOT NULL,
    checker TEXT NOT NULL CHECK (checker <> builder OR checker IN ('@skip','@owner')),
    round INTEGER NOT NULL CHECK (round IN (1,2)),
    report TEXT NOT NULL DEFAULT '',
    person_thread TEXT REFERENCES factory_threads(id) ON DELETE CASCADE,
    person_started BIGINT,
    UNIQUE (person_thread, person_started)
);
