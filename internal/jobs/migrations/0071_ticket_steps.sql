CREATE TABLE factory_ticket_steps (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('build','check')),
    builder TEXT NOT NULL,
    checker TEXT NOT NULL CHECK (checker <> builder OR checker IN ('@skip','@owner')),
    round INTEGER NOT NULL CHECK (round IN (1,2)),
    report TEXT NOT NULL DEFAULT '',
    finished BOOLEAN NOT NULL DEFAULT FALSE,
    -- Keep the step choice after its queued job leaves the ticket.
    withdrawn_thread TEXT UNIQUE REFERENCES factory_threads(id) ON DELETE CASCADE
);
