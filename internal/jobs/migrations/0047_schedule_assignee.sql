ALTER TABLE factory_schedules ADD COLUMN assignee_kind TEXT NOT NULL DEFAULT 'automatic' CHECK (assignee_kind IN ('automatic','agent','person'));
ALTER TABLE factory_schedules ADD COLUMN assignee_agent TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_schedules ADD COLUMN assignee_owner TEXT NOT NULL DEFAULT '';

ALTER TABLE factory_schedule_runs RENAME TO previous_schedule_runs;
CREATE TABLE factory_schedule_runs (
    schedule_id TEXT NOT NULL REFERENCES factory_schedules(id),
    occurrence_at TEXT NOT NULL,
    schedule_revision INTEGER NOT NULL CHECK (schedule_revision > 0),
    job_id TEXT UNIQUE REFERENCES factory_jobs(id) ON DELETE CASCADE,
    thread_id TEXT UNIQUE REFERENCES factory_threads(id) ON DELETE CASCADE,
    CHECK ((job_id IS NULL) <> (thread_id IS NULL)),
    PRIMARY KEY (schedule_id, occurrence_at)
);
INSERT INTO factory_schedule_runs(schedule_id,occurrence_at,schedule_revision,job_id)
SELECT schedule_id,occurrence_at,schedule_revision,job_id FROM previous_schedule_runs;
DROP TABLE previous_schedule_runs;
