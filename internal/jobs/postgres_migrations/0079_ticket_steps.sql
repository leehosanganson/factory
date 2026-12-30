-- Compact readers and the placement constraint need the turn even after
-- a queued job leaves membership. A new run clears it in the same write.
ALTER TABLE factory_threads ADD COLUMN personal_step boolean NOT NULL DEFAULT false;
ALTER TABLE factory_threads DROP CONSTRAINT factory_threads_check,
    ADD CONSTRAINT factory_threads_backlog_check CHECK (NOT backlog OR
        (started_at IS NULL AND completed_at IS NULL AND (initial_job_id IS NULL OR personal_step)));

CREATE TABLE factory_ticket_steps (
    job_id TEXT PRIMARY KEY REFERENCES factory_jobs(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('build','check')),
    builder TEXT NOT NULL,
    checker TEXT NOT NULL CHECK (checker <> builder OR checker IN ('@skip','@owner')),
    round INTEGER NOT NULL CHECK (round IN (1,2)),
    published BOOLEAN NOT NULL DEFAULT FALSE,
    report TEXT NOT NULL DEFAULT '',
    finished BOOLEAN NOT NULL DEFAULT FALSE,
    -- Keep the step choice after its queued job leaves the ticket.
    withdrawn_thread TEXT UNIQUE REFERENCES factory_threads(id) ON DELETE CASCADE
);

-- Changing the next checker leaves both the current job and its assignee untouched.
CREATE TRIGGER factory_board_ticket_step AFTER UPDATE ON factory_ticket_steps FOR EACH ROW
    WHEN (OLD IS DISTINCT FROM NEW) EXECUTE FUNCTION factory_board_job_detail_changed();
