ALTER TABLE factory_schedules ADD COLUMN assignee_kind TEXT NOT NULL DEFAULT 'automatic' CHECK (assignee_kind IN ('automatic','agent','person'));
ALTER TABLE factory_schedules ADD COLUMN assignee_agent TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_schedules ADD COLUMN assignee_owner TEXT NOT NULL DEFAULT '';

ALTER TABLE factory_schedule_runs ALTER COLUMN job_id DROP NOT NULL;
ALTER TABLE factory_schedule_runs ADD COLUMN thread_id TEXT UNIQUE REFERENCES factory_threads(id) ON DELETE CASCADE;
ALTER TABLE factory_schedule_runs ADD CHECK ((job_id IS NULL) <> (thread_id IS NULL));
